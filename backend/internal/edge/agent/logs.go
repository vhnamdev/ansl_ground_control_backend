package agent

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/ansl/ground-control/backend/internal/urp"
)

// publishLog sends one stream message on the robot's own vlog.* subject.
func (a *Agent) publishLog(suffix string, msg proto.Message) {
	if b, err := proto.Marshal(msg); err == nil {
		_ = a.nc.Publish(urp.Subject(a.cfg.RobotID, suffix), b)
	}
}

// validStreamID keeps a server-chosen id a single NATS subject token.
func validStreamID(id string) bool {
	return id != "" && len(id) <= 64 && !strings.ContainsAny(id, ".*> \t\r\n")
}

func logError(err error) (armed, unsupported bool) {
	return errors.Is(err, adapter.ErrLogArmed), errors.Is(err, adapter.ErrLogUnsupported)
}

func (a *Agent) onVehicleLogList(msg *nats.Msg) {
	var req urpv1.VehicleLogListRequest
	if proto.Unmarshal(msg.Data, &req) != nil || !validStreamID(req.GetRequestId()) {
		return
	}
	suffix := urp.SuffixVehicleLogListStream(req.GetRequestId())
	go func() {
		final := &urpv1.VehicleLogListResponse{RequestId: req.GetRequestId(), Done: true}
		provider, ok := a.adapter.(adapter.VehicleLogs)
		if !ok {
			final.Error, final.Unsupported = adapter.ErrLogUnsupported.Error(), true
			a.publishLog(suffix, final)
			return
		}
		start := time.Now()
		var first time.Duration
		sent, numLogs := 0, 0
		_, err := provider.ListVehicleLogs(context.Background(), func(e adapter.VehicleLog, total int) {
			if sent == 0 {
				first = time.Since(start)
			}
			sent++
			numLogs = total
			a.publishLog(suffix, &urpv1.VehicleLogListResponse{RequestId: req.GetRequestId(), NumLogs: uint32(total), Entry: &urpv1.VehicleLogEntry{LogId: e.ID, SizeBytes: e.SizeBytes, TimeUnixNs: e.Time.UnixNano()}})
		})
		final.NumLogs = uint32(numLogs)
		if err != nil {
			final.Error = err.Error()
			final.Armed, final.Unsupported = logError(err)
		}
		a.log.Info("vehicle log list", "first_entry_ms", first.Milliseconds(), "entries", sent, "num_logs", numLogs, "total_ms", time.Since(start).Milliseconds(), "err", err)
		a.publishLog(suffix, final)
	}()
}

func (a *Agent) onVehicleLogDownload(msg *nats.Msg) {
	var req urpv1.VehicleLogDownloadRequest
	if proto.Unmarshal(msg.Data, &req) != nil || !validStreamID(req.GetDownloadId()) || req.GetLog() == nil {
		return
	}
	suffix := urp.SuffixVehicleLogDataStream(req.GetDownloadId())
	a.logMu.Lock()
	if a.logDownloadID != "" {
		a.logMu.Unlock()
		a.publishLog(suffix, &urpv1.VehicleLogDownloadChunk{DownloadId: req.GetDownloadId(), Error: adapter.ErrLogBusy.Error()})
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.logDownloadID, a.logCancel = req.GetDownloadId(), cancel
	a.logMu.Unlock()
	go func() {
		defer func() {
			cancel()
			a.logMu.Lock()
			a.logDownloadID, a.logCancel = "", nil
			a.logMu.Unlock()
		}()
		entry := req.GetLog()
		provider, ok := a.adapter.(adapter.VehicleLogs)
		if !ok {
			a.publishLog(suffix, &urpv1.VehicleLogDownloadChunk{DownloadId: req.GetDownloadId(), TotalBytes: entry.GetSizeBytes(), Error: adapter.ErrLogUnsupported.Error(), Unsupported: true})
			return
		}
		start := time.Now()
		var received uint64
		err := provider.DownloadVehicleLog(ctx, adapter.VehicleLog{ID: entry.GetLogId(), SizeBytes: entry.GetSizeBytes(), Time: time.Unix(0, entry.GetTimeUnixNs())}, func(offset uint64, data []byte) error {
			received += uint64(len(data))
			a.publishLog(suffix, &urpv1.VehicleLogDownloadChunk{DownloadId: req.GetDownloadId(), Offset: offset, Data: data, TotalBytes: entry.GetSizeBytes(), ReceivedBytes: min(received, entry.GetSizeBytes())})
			return ctx.Err()
		})
		final := &urpv1.VehicleLogDownloadChunk{DownloadId: req.GetDownloadId(), TotalBytes: entry.GetSizeBytes(), ReceivedBytes: min(received, entry.GetSizeBytes()), Complete: err == nil}
		if err != nil {
			final.Error = err.Error()
			final.Armed, final.Unsupported = logError(err)
		}
		a.log.Info("vehicle log download", "log_id", entry.GetLogId(), "bytes", received, "ms", time.Since(start).Milliseconds(), "err", err)
		a.publishLog(suffix, final)
	}()
}

func (a *Agent) onVehicleLogCancel(msg *nats.Msg) {
	var req urpv1.VehicleLogDownloadCancel
	if proto.Unmarshal(msg.Data, &req) != nil {
		return
	}
	a.logMu.Lock()
	defer a.logMu.Unlock()
	if req.GetDownloadId() == a.logDownloadID && a.logCancel != nil {
		a.logCancel()
	}
}
