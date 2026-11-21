// Package mission is the mission service: drafts, validation, immutable
// published versions, upload to robots with checksum ACK, and tracking of the
// robot-reported run state of each upload.
package mission

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/protobuf/proto"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/gen/orgcs/api/v1/apiv1connect"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/app"
	"github.com/ansl/ground-control/backend/internal/fleetview"
	"github.com/ansl/ground-control/backend/internal/platform/auditlog"
	"github.com/ansl/ground-control/backend/internal/platform/database"
	"github.com/ansl/ground-control/backend/internal/platform/natsx"
	"github.com/ansl/ground-control/backend/internal/urp"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

const (
	schema      = "mission"
	serviceName = "mission"
)

// Module registers the mission service.
var Module = app.Module{Name: serviceName, Register: Register}

// Service is the mission service.
type Service struct {
	log           *slog.Logger
	store         *store
	fleet         fleetview.Reader
	nc            *nats.Conn
	audit         auditlog.Logger
	uploadTimeout time.Duration
}

// Register implements app.Module.
func Register(ctx context.Context, d *app.Deps) error {
	pool, err := database.Connect(ctx, d.Log, d.Cfg.Database.URLFor(serviceName))
	if err != nil {
		return err
	}
	sub, _ := fs.Sub(migrationsFS, "migrations")
	if err := database.Migrate(ctx, d.Log, pool, schema, sub); err != nil {
		return err
	}
	d.Server.AddReadinessCheck("mission-db", database.ReadinessCheck(pool))
	kv, err := natsx.FleetBucket(ctx, d.JS)
	if err != nil {
		return err
	}
	view, err := fleetview.Watch(ctx, d.Log, kv)
	if err != nil {
		return err
	}
	s := &Service{
		log:           d.Log.With("component", serviceName),
		store:         &store{db: pool},
		fleet:         view,
		nc:            d.NC,
		audit:         auditlog.NewPublisher(d.JS, serviceName, d.Log),
		uploadTimeout: d.Cfg.Mission.UploadTimeout,
	}
	if err := s.consumeRobotEvents(ctx, d.JS); err != nil {
		return err
	}
	d.Server.Handle(apiv1connect.NewMissionServiceHandler(&handler{svc: s}, d.HandlerOptions()))
	return nil
}

// buildMission turns a validated plan into the immutable robot-facing form.
func buildMission(missionID string, plan *apiv1.MissionPlan) *urpv1.Mission {
	m := &urpv1.Mission{
		MissionId:   missionID,
		Name:        plan.GetName(),
		VehicleType: plan.GetVehicleType(),
		Items:       plan.GetItems(),
		Geofence:    plan.GetGeofence(),
		Defaults:    plan.GetDefaults(),
	}
	m.Checksum = urp.MissionChecksum(m)
	return m
}

// upload sends a version to a robot and waits for its ACK.
func (s *Service) upload(ctx context.Context, v *apiv1.MissionVersion, robotID, operator, requestID string) (*apiv1.MissionUpload, error) {
	u := &apiv1.MissionUpload{
		UploadId: uuid.NewString(), MissionId: v.GetMissionId(), Version: v.GetVersion(), RobotId: robotID,
		Checksum: v.GetMission().GetChecksum(), Status: apiv1.UploadStatus_UPLOAD_STATUS_PENDING, RequestedBy: operator,
	}
	if err := s.store.createUpload(ctx, u, requestID, 2*s.uploadTimeout); err != nil {
		if errors.Is(err, errDuplicateRequest) {
			prev, lerr := s.store.uploadByRequest(ctx, operator, requestID)
			if lerr != nil || prev == nil {
				return nil, err
			}
			return s.replay(ctx, prev, v.GetMissionId(), v.GetVersion(), robotID)
		}
		return nil, err
	}
	req := &urpv1.MissionUploadRequest{
		UploadId: u.GetUploadId(), Mission: v.GetMission(), OperatorId: operator,
		ExpiresAtUnixNs: time.Now().Add(s.uploadTimeout).UnixNano(),
	}
	data, err := proto.Marshal(req)
	if err != nil {
		return nil, err
	}
	rctx, cancel := context.WithTimeout(ctx, s.uploadTimeout)
	defer cancel()
	reply, err := s.nc.RequestWithContext(rctx, urp.Subject(robotID, urp.SuffixMissionUpload), data)
	status, reason := apiv1.UploadStatus_UPLOAD_STATUS_REJECTED, ""
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, nats.ErrTimeout), errors.Is(err, nats.ErrNoResponders):
		status, reason = apiv1.UploadStatus_UPLOAD_STATUS_TIMEOUT, "robot did not acknowledge: "+err.Error()
	case err != nil:
		status, reason = apiv1.UploadStatus_UPLOAD_STATUS_TIMEOUT, err.Error()
	default:
		var ack urpv1.MissionUploadAck
		switch {
		case proto.Unmarshal(reply.Data, &ack) != nil:
			reason = "malformed acknowledgement"
		case ack.GetUploadId() != u.GetUploadId():
			reason = "acknowledgement for a different upload"
		case !ack.GetAccepted():
			reason = "robot rejected: " + ack.GetReason()
		case ack.GetChecksum() != u.GetChecksum():
			reason = "checksum mismatch: robot stored " + ack.GetChecksum()
		default:
			status = apiv1.UploadStatus_UPLOAD_STATUS_ACKNOWLEDGED
		}
	}
	return s.store.setUploadStatus(context.WithoutCancel(ctx), u.GetUploadId(), status, reason)
}

var runStateByCode = map[string]apiv1.UploadStatus{
	"mission.started":   apiv1.UploadStatus_UPLOAD_STATUS_ACTIVE,
	"mission.resumed":   apiv1.UploadStatus_UPLOAD_STATUS_ACTIVE,
	"mission.completed": apiv1.UploadStatus_UPLOAD_STATUS_COMPLETED,
	"mission.aborted":   apiv1.UploadStatus_UPLOAD_STATUS_ABORTED,
	"mission.failed":    apiv1.UploadStatus_UPLOAD_STATUS_FAILED,
}

// consumeRobotEvents follows mission.* events durably so run state survives
// service restarts. Processing is idempotent (processed_events table).
func (s *Service) consumeRobotEvents(ctx context.Context, js jetstream.JetStream) error {
	name, idle := natsx.Durable("mission-service")
	cons, err := js.CreateOrUpdateConsumer(ctx, natsx.StreamRobotEvents, jetstream.ConsumerConfig{
		Durable:           name,
		InactiveThreshold: idle,
		Description:       "mission service: upload run-state tracking",
		FilterSubject:     "robot.*.event",
		AckPolicy:         jetstream.AckExplicitPolicy,
		DeliverPolicy:     jetstream.DeliverNewPolicy,
		MaxDeliver:        10,
		AckWait:           30 * time.Second,
	})
	if err != nil {
		return err
	}
	cc, err := cons.Consume(func(msg jetstream.Msg) { s.handleEvent(ctx, msg) })
	if err != nil {
		return err
	}
	go func() { <-ctx.Done(); cc.Stop() }()
	return nil
}

func (s *Service) handleEvent(ctx context.Context, msg jetstream.Msg) {
	robotID, err := urp.RobotIDFromSubject(msg.Subject())
	var ev urpv1.RobotEvent
	if err != nil || proto.Unmarshal(msg.Data(), &ev) != nil || urp.ValidateEvent(&ev, robotID) != nil {
		_ = msg.Term() // poison message: never redeliver
		return
	}
	status, ok := runStateByCode[ev.GetCode()]
	uploadID := ev.GetAttributes()["upload_id"]
	if !ok || !strings.HasPrefix(ev.GetCode(), "mission.") || uploadID == "" {
		_ = msg.Ack()
		return
	}
	if _, err := uuid.Parse(uploadID); err != nil {
		_ = msg.Ack()
		return
	}
	fresh, err := s.store.markEventProcessed(ctx, ev.GetEventId())
	if err != nil {
		_ = msg.Nak()
		return
	}
	if fresh {
		cur, err := s.store.getUpload(ctx, uploadID)
		switch {
		case errors.Is(err, errNotFound):
		case err != nil:
			_ = msg.Nak()
			return
		case cur.GetRobotId() != robotID:
			s.log.Warn("robot reported state for another robot's upload; ignored", "robot_id", robotID, "upload_id", uploadID)
		default:
			if _, err := s.store.setUploadStatus(ctx, uploadID, status, ev.GetMessage()); err != nil {
				s.log.Error("update upload run state failed", "upload_id", uploadID, "err", err)
			} else {
				s.log.Info("mission run state", "robot_id", robotID, "upload_id", uploadID, "status", status.String())
			}
		}
	}
	_ = msg.Ack()
}
