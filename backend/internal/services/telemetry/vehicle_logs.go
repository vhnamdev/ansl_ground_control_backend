package telemetry

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/fleetview"
	"github.com/ansl/ground-control/backend/internal/platform/apierr"
	"github.com/ansl/ground-control/backend/internal/platform/auditlog"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
	"github.com/ansl/ground-control/backend/internal/urp"
)

const (
	vehicleLogRequestTimeout = 130 * time.Second // edge caps the list at 120 s
	vehicleLogURLTTL         = 10 * time.Minute
	maxVehicleLogSize        = 4 << 30
)

type vehicleLogJob struct {
	mu                         sync.RWMutex
	robotID, id, key, filename string
	state                      apiv1.VehicleLogDownloadState
	received, total            uint64
	err                        string
	changed                    chan struct{}
}

func (j *vehicleLogJob) snapshot() *apiv1.WatchVehicleLogDownloadResponse {
	j.mu.RLock()
	defer j.mu.RUnlock()
	return &apiv1.WatchVehicleLogDownloadResponse{DownloadId: j.id, State: j.state, ReceivedBytes: j.received, TotalBytes: j.total, Error: j.err}
}
func (j *vehicleLogJob) update(fn func(*vehicleLogJob)) {
	j.mu.Lock()
	fn(j)
	old := j.changed
	j.changed = make(chan struct{})
	close(old)
	j.mu.Unlock()
}

func (h *handler) authorizeLog(ctx context.Context, robotID string) (*auth.Principal, error) {
	p, err := auth.Require(ctx, auth.PermRobotView)
	if err != nil {
		return nil, err
	}
	if _, err := fleetview.Authorize(h.svc.fleet, p, robotID, fleetview.LevelView); err != nil {
		return nil, apierr.NotFound("robot %q not found", robotID)
	}
	return p, nil
}

// ListVehicleLogs streams each LOG_ENTRY as the robot publishes it on
// robot.<id>.vlog.list.<request_id> and ends on the robot's done message.
func (h *handler) ListVehicleLogs(ctx context.Context, req *connect.Request[apiv1.ListVehicleLogsRequest], stream *connect.ServerStream[apiv1.ListVehicleLogsResponse]) error {
	id := req.Msg.GetRobotId()
	if _, err := h.authorizeLog(ctx, id); err != nil {
		return err
	}
	if h.svc.nc == nil {
		return apierr.Unavailable("robot transport unavailable")
	}
	h.svc.mu.RLock()
	latest := h.svc.latest[id]
	h.svc.mu.RUnlock()
	if latest == nil || h.svc.classify(latest.receivedAt, h.svc.nowFunc()) == apiv1.Freshness_FRESHNESS_OFFLINE {
		return apierr.Unavailable("vehicle is offline")
	}
	requestID := uuid.NewString()
	// Subscribe before asking so no early entry is missed.
	sub, err := h.svc.nc.SubscribeSync(urp.Subject(id, urp.SuffixVehicleLogListStream(requestID)))
	if err != nil {
		return apierr.Internal(ctx, h.svc.log, "subscribe vehicle log list", err)
	}
	defer sub.Unsubscribe()
	b, _ := proto.Marshal(&urpv1.VehicleLogListRequest{RequestId: requestID})
	if err := h.svc.nc.Publish(urp.Subject(id, urp.SuffixVehicleLogList), b); err != nil {
		return apierr.Internal(ctx, h.svc.log, "list vehicle logs", err)
	}
	ctx, cancel := context.WithTimeout(ctx, vehicleLogRequestTimeout)
	defer cancel()
	for {
		msg, err := sub.NextMsgWithContext(ctx)
		if err != nil {
			if ctx.Err() == context.DeadlineExceeded {
				return apierr.Unavailable("vehicle did not finish listing logs in time")
			}
			return nil // client went away
		}
		// Shares can be revoked while this stream is open.
		if _, err := h.authorizeLog(ctx, id); err != nil {
			return err
		}
		var out urpv1.VehicleLogListResponse
		if err := proto.Unmarshal(msg.Data, &out); err != nil || out.GetRequestId() != requestID {
			continue
		}
		if e := out.GetEntry(); e != nil {
			v := &apiv1.VehicleLog{LogId: e.GetLogId(), SizeBytes: e.GetSizeBytes()}
			if e.GetTimeUnixNs() > 0 {
				v.Time = timestamppb.New(time.Unix(0, e.GetTimeUnixNs()))
			}
			if err := stream.Send(&apiv1.ListVehicleLogsResponse{Log: v, NumLogs: out.GetNumLogs()}); err != nil {
				return err
			}
		}
		if !out.GetDone() {
			continue
		}
		switch {
		case out.GetArmed():
			return apierr.FailedPrecondition("vehicle is armed; disarm it before accessing logs")
		case out.GetUnsupported():
			return connect.NewError(connect.CodeUnimplemented, errors.New(out.GetError()))
		case out.GetError() != "":
			return apierr.Unavailable("%s", out.GetError())
		}
		return stream.Send(&apiv1.ListVehicleLogsResponse{NumLogs: out.GetNumLogs(), Done: true})
	}
}

func (h *handler) StartVehicleLogDownload(ctx context.Context, req *connect.Request[apiv1.StartVehicleLogDownloadRequest]) (*connect.Response[apiv1.StartVehicleLogDownloadResponse], error) {
	id, entry := req.Msg.GetRobotId(), req.Msg.GetLog()
	p, err := h.authorizeLog(ctx, id)
	if err != nil {
		return nil, err
	}
	if h.svc.objects == nil {
		return nil, apierr.Unavailable("object storage is not configured")
	}
	if entry == nil {
		return nil, apierr.InvalidArgument("log is required")
	}
	if entry.GetSizeBytes() == 0 || entry.GetSizeBytes() > maxVehicleLogSize {
		return nil, apierr.FailedPrecondition("vehicle log size must be in (0, 4 GiB]")
	}
	h.svc.mu.RLock()
	latest := h.svc.latest[id]
	h.svc.mu.RUnlock()
	if latest == nil || h.svc.classify(latest.receivedAt, h.svc.nowFunc()) == apiv1.Freshness_FRESHNESS_OFFLINE {
		return nil, apierr.FailedPrecondition("vehicle is offline")
	}
	if latest.state.GetMode().GetArmed() {
		return nil, apierr.FailedPrecondition("vehicle is armed; disarm it before downloading logs")
	}

	downloadID := uuid.NewString()
	stamp := time.Now().UTC()
	if entry.GetTime() != nil && entry.GetTime().IsValid() {
		stamp = entry.GetTime().AsTime().UTC()
	}
	job := &vehicleLogJob{robotID: id, id: downloadID, state: apiv1.VehicleLogDownloadState_VEHICLE_LOG_DOWNLOAD_STATE_DOWNLOADING, total: entry.GetSizeBytes(), changed: make(chan struct{}), filename: fmt.Sprintf("%s-log-%d-%s.ulg", id, entry.GetLogId(), stamp.Format("20060102T150405Z"))}
	job.key = fmt.Sprintf("vehicle-logs/%s/%s.ulg", id, downloadID)
	h.svc.logMu.Lock()
	if active := h.svc.activeLogs[id]; active != "" {
		h.svc.logMu.Unlock()
		return nil, apierr.FailedPrecondition("another log download is already running for this vehicle")
	}
	h.svc.logJobs[downloadID], h.svc.activeLogs[id] = job, downloadID
	h.svc.logMu.Unlock()
	h.svc.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "telemetry.vehicle_log.download.start", RobotID: id, Resource: "vehicle-log/" + downloadID, Details: map[string]any{"log_id": entry.GetLogId(), "size_bytes": entry.GetSizeBytes()}})
	go h.svc.runVehicleLogDownload(job, entry)
	return connect.NewResponse(&apiv1.StartVehicleLogDownloadResponse{DownloadId: downloadID}), nil
}

func (s *Service) runVehicleLogDownload(job *vehicleLogJob, entry *apiv1.VehicleLog) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	defer func() { s.logMu.Lock(); delete(s.activeLogs, job.robotID); s.logMu.Unlock() }()
	f, err := os.CreateTemp("", "orgcs-vehicle-log-*.ulg")
	if err != nil {
		job.update(func(j *vehicleLogJob) {
			j.state, j.err = apiv1.VehicleLogDownloadState_VEHICLE_LOG_DOWNLOAD_STATE_FAILED, err.Error()
		})
		return
	}
	name := f.Name()
	defer os.Remove(name)
	defer f.Close()
	if err := f.Truncate(int64(entry.GetSizeBytes())); err != nil {
		job.update(func(j *vehicleLogJob) {
			j.state, j.err = apiv1.VehicleLogDownloadState_VEHICLE_LOG_DOWNLOAD_STATE_FAILED, err.Error()
		})
		return
	}

	// Subscribe before publishing the request so the first chunk is not lost.
	sub, err := s.nc.SubscribeSync(urp.Subject(job.robotID, urp.SuffixVehicleLogDataStream(job.id)))
	if err != nil {
		job.update(func(j *vehicleLogJob) {
			j.state, j.err = apiv1.VehicleLogDownloadState_VEHICLE_LOG_DOWNLOAD_STATE_FAILED, err.Error()
		})
		return
	}
	defer sub.Unsubscribe()
	wire := &urpv1.VehicleLogDownloadRequest{DownloadId: job.id, Log: &urpv1.VehicleLogEntry{LogId: entry.GetLogId(), SizeBytes: entry.GetSizeBytes()}}
	if entry.GetTime() != nil {
		wire.Log.TimeUnixNs = entry.GetTime().AsTime().UnixNano()
	}
	b, _ := proto.Marshal(wire)
	if err := s.nc.Publish(urp.Subject(job.robotID, urp.SuffixVehicleLogDownload), b); err != nil {
		job.update(func(j *vehicleLogJob) {
			j.state, j.err = apiv1.VehicleLogDownloadState_VEHICLE_LOG_DOWNLOAD_STATE_FAILED, err.Error()
		})
		return
	}

	for {
		msg, err := sub.NextMsgWithContext(ctx)
		if err != nil {
			job.update(func(j *vehicleLogJob) {
				j.state, j.err = apiv1.VehicleLogDownloadState_VEHICLE_LOG_DOWNLOAD_STATE_FAILED, "vehicle log transfer interrupted"
			})
			return
		}
		var chunk urpv1.VehicleLogDownloadChunk
		if proto.Unmarshal(msg.Data, &chunk) != nil || chunk.GetDownloadId() != job.id {
			continue
		}
		if len(chunk.GetData()) > 0 {
			if chunk.GetOffset()+uint64(len(chunk.GetData())) > entry.GetSizeBytes() {
				job.update(func(j *vehicleLogJob) {
					j.state, j.err = apiv1.VehicleLogDownloadState_VEHICLE_LOG_DOWNLOAD_STATE_FAILED, "edge sent an invalid log range"
				})
				return
			}
			if _, err := f.WriteAt(chunk.GetData(), int64(chunk.GetOffset())); err != nil {
				job.update(func(j *vehicleLogJob) {
					j.state, j.err = apiv1.VehicleLogDownloadState_VEHICLE_LOG_DOWNLOAD_STATE_FAILED, err.Error()
				})
				return
			}
			job.update(func(j *vehicleLogJob) { j.received = chunk.GetReceivedBytes() })
		}
		if chunk.GetError() != "" {
			job.update(func(j *vehicleLogJob) {
				j.state, j.err = apiv1.VehicleLogDownloadState_VEHICLE_LOG_DOWNLOAD_STATE_FAILED, chunk.GetError()
			})
			return
		}
		if chunk.GetComplete() {
			break
		}
	}
	if err := f.Sync(); err != nil {
		job.update(func(j *vehicleLogJob) {
			j.state, j.err = apiv1.VehicleLogDownloadState_VEHICLE_LOG_DOWNLOAD_STATE_FAILED, err.Error()
		})
		return
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		job.update(func(j *vehicleLogJob) {
			j.state, j.err = apiv1.VehicleLogDownloadState_VEHICLE_LOG_DOWNLOAD_STATE_FAILED, err.Error()
		})
		return
	}
	if err := s.objects.Put(ctx, s.bucket, job.key, io.LimitReader(f, int64(entry.GetSizeBytes())), int64(entry.GetSizeBytes()), "application/vnd.px4.ulog", map[string]string{"robot-id": job.robotID, "filename": job.filename}); err != nil {
		job.update(func(j *vehicleLogJob) {
			j.state, j.err = apiv1.VehicleLogDownloadState_VEHICLE_LOG_DOWNLOAD_STATE_FAILED, err.Error()
		})
		return
	}
	job.update(func(j *vehicleLogJob) {
		j.state, j.received = apiv1.VehicleLogDownloadState_VEHICLE_LOG_DOWNLOAD_STATE_COMPLETE, j.total
	})
}

func (h *handler) WatchVehicleLogDownload(ctx context.Context, req *connect.Request[apiv1.WatchVehicleLogDownloadRequest], stream *connect.ServerStream[apiv1.WatchVehicleLogDownloadResponse]) error {
	if _, err := h.authorizeLog(ctx, req.Msg.GetRobotId()); err != nil {
		return err
	}
	h.svc.logMu.Lock()
	job := h.svc.logJobs[req.Msg.GetDownloadId()]
	h.svc.logMu.Unlock()
	if job == nil || job.robotID != req.Msg.GetRobotId() {
		return apierr.NotFound("log download not found")
	}
	for {
		// Shares can be revoked while this stream is open.
		if _, err := h.authorizeLog(ctx, req.Msg.GetRobotId()); err != nil {
			return err
		}
		snap := job.snapshot()
		if err := stream.Send(snap); err != nil {
			return err
		}
		if snap.GetState() != apiv1.VehicleLogDownloadState_VEHICLE_LOG_DOWNLOAD_STATE_DOWNLOADING {
			return nil
		}
		job.mu.RLock()
		changed := job.changed
		job.mu.RUnlock()
		select {
		case <-ctx.Done():
			return nil
		case <-changed:
		}
	}
}

func (h *handler) GetVehicleLogUrl(ctx context.Context, req *connect.Request[apiv1.GetVehicleLogUrlRequest]) (*connect.Response[apiv1.GetVehicleLogUrlResponse], error) {
	if _, err := h.authorizeLog(ctx, req.Msg.GetRobotId()); err != nil {
		return nil, err
	}
	h.svc.logMu.Lock()
	job := h.svc.logJobs[req.Msg.GetDownloadId()]
	h.svc.logMu.Unlock()
	if job == nil || job.robotID != req.Msg.GetRobotId() {
		return nil, apierr.NotFound("log download not found")
	}
	snap := job.snapshot()
	if snap.GetState() != apiv1.VehicleLogDownloadState_VEHICLE_LOG_DOWNLOAD_STATE_COMPLETE {
		return nil, apierr.FailedPrecondition("log download is not complete")
	}
	u, err := h.svc.objects.PresignDownload(ctx, h.svc.bucket, job.key, job.filename, vehicleLogURLTTL)
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "presign vehicle log", err)
	}
	expires := time.Now().Add(vehicleLogURLTTL)
	return connect.NewResponse(&apiv1.GetVehicleLogUrlResponse{Url: u.String(), Filename: filepath.Base(job.filename), ExpiresAt: timestamppb.New(expires)}), nil
}
