// Package control is the control service: exclusive operator leases and the
// command lifecycle. It is the server-side half of the control safety
// contract; the edge agent is the other half and has the final say.
package control

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"log/slog"
	"time"

	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/gen/orgcs/api/v1/apiv1connect"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/app"
	"github.com/ansl/ground-control/backend/internal/fleetview"
	"github.com/ansl/ground-control/backend/internal/platform/auditlog"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
	"github.com/ansl/ground-control/backend/internal/platform/config"
	"github.com/ansl/ground-control/backend/internal/platform/database"
	"github.com/ansl/ground-control/backend/internal/platform/keycloak"
	"github.com/ansl/ground-control/backend/internal/platform/metrics"
	"github.com/ansl/ground-control/backend/internal/platform/natsx"
	"github.com/ansl/ground-control/backend/internal/platform/pubsub"
	"github.com/ansl/ground-control/backend/internal/urp"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

const (
	schema      = "control"
	serviceName = "control"
	// Leases are re-broadcast so an edge that reconnects (or missed the
	// grant) converges within this interval.
	leaseRebroadcast = 2 * time.Second
)

// Module registers the control service.
var Module = app.Module{Name: serviceName, Register: Register}

type controlEvent struct {
	robotID string
	resp    *apiv1.WatchControlResponse
}

// leaseTransferer is the store call TransferLease needs; tests replace it
// where no database is available.
type leaseTransferer interface {
	liveByID(ctx context.Context, leaseID string) (*leaseRow, error)
	transfer(ctx context.Context, leaseID, fromOp, toOp, toName string, ttl time.Duration) (old, next *leaseRow, err error)
}

// roleLookup resolves an account's role (Keycloak in production, the dev user
// table with ORGCS_AUTH_MODE=dev). It lets TransferLease apply the same
// control.lease role check to the target that AcquireLease applies to a caller.
type roleLookup interface {
	RoleOf(ctx context.Context, subject string) (string, error)
}

type devRoles struct{}

func (devRoles) RoleOf(_ context.Context, subject string) (string, error) {
	for _, u := range auth.DevUsers {
		if u.Subject == subject && len(u.Roles) > 0 {
			return u.Roles[0], nil
		}
	}
	return "", keycloak.ErrNotFound
}

// Service is the control service.
type Service struct {
	log          *slog.Logger
	cfg          config.ControlConfig
	store        *store
	roles        roleLookup
	xfer         leaseTransferer // nil = store; tests inject a fake
	fleet        fleetview.Reader
	nc           *nats.Conn
	audit        auditlog.Logger
	hub          *pubsub.Hub[controlEvent]
	manualStates manualStateCache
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
	d.Server.AddReadinessCheck("control-db", database.ReadinessCheck(pool))
	kv, err := natsx.FleetBucket(ctx, d.JS)
	if err != nil {
		return err
	}
	view, err := fleetview.Watch(ctx, d.Log, kv)
	if err != nil {
		return err
	}
	var roles roleLookup = devRoles{}
	if d.Cfg.Auth.Mode != config.AuthModeDev {
		kc := d.Cfg.Keycloak
		roles = keycloak.NewAdmin(kc.AdminURL, kc.Realm, kc.ClientID, kc.ClientSecret, nil)
	}
	s := &Service{
		roles: roles,
		log:   d.Log.With("component", serviceName),
		cfg:   d.Cfg.Control,
		store: &store{db: pool},
		fleet: view,
		nc:    d.NC,
		audit: auditlog.NewPublisher(d.JS, serviceName, d.Log),
		hub:   pubsub.New[controlEvent](),
	}
	if _, err := d.NC.Subscribe(urp.Wildcard(urp.SuffixAck), s.onAck); err != nil {
		return err
	}
	if _, err := d.NC.Subscribe(urp.Wildcard(urp.SuffixState), s.onManualState); err != nil {
		return err
	}
	go s.sweepLoop(ctx)
	go s.rebroadcastLoop(ctx)
	d.Server.Handle(apiv1connect.NewControlServiceHandler(&handler{svc: s}, d.HandlerOptions()))
	return nil
}

// publishLease sends a lease grant/renew/revoke to the edge.
func (s *Service) publishLease(l *leaseRow, action urpv1.LeaseAction) {
	if s.nc == nil {
		return
	}
	ttl := time.Until(l.ExpiresAt)
	if action == urpv1.LeaseAction_LEASE_ACTION_REVOKE || ttl < 0 {
		ttl = 0
	}
	msg := &urpv1.ControlLease{
		LeaseId: l.LeaseID, RobotId: l.RobotID, OperatorId: l.OperatorID,
		IssuedAtUnixNs: time.Now().UnixNano(), ExpiresAtUnixNs: l.ExpiresAt.UnixNano(),
		TtlMs: uint32(ttl.Milliseconds()), Action: action,
	}
	data, _ := proto.Marshal(msg)
	if err := s.nc.Publish(urp.Subject(l.RobotID, urp.SuffixLease), data); err != nil {
		s.log.Error("publish lease failed", "robot_id", l.RobotID, "err", err)
	}
}

func (s *Service) emitLease(robotID string, l *leaseRow, reason string) {
	ch := &apiv1.LeaseChange{RobotId: robotID, Reason: reason}
	if l != nil && reason != "released" && reason != "revoked" && reason != "expired" {
		ch.Lease = l.toAPI(s.renewEvery())
	}
	s.hub.Publish(controlEvent{robotID: robotID, resp: &apiv1.WatchControlResponse{Event: &apiv1.WatchControlResponse_Lease{Lease: ch}}})
}

func (s *Service) emitCommand(c *apiv1.CommandRecord) {
	s.hub.Publish(controlEvent{robotID: c.GetRobotId(), resp: &apiv1.WatchControlResponse{Event: &apiv1.WatchControlResponse_Command{Command: c}}})
}

func (s *Service) renewEvery() time.Duration { return s.cfg.DefaultLeaseTTL / 3 }

func (s *Service) sweepLoop(ctx context.Context) {
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			dead, err := s.store.sweepExpired(ctx, "")
			if err != nil {
				if ctx.Err() == nil {
					s.log.Error("lease sweep failed", "err", err)
				}
				continue
			}
			for _, l := range dead {
				s.onLeaseExpired(ctx, l)
			}
			s.revokeLostAccess(ctx)
		}
	}
}

// revokeLostAccess ends leases whose holder may no longer drive the robot
// (share revoked, account deleted, robot transferred).
func (s *Service) revokeLostAccess(ctx context.Context) {
	live, err := s.store.live(ctx)
	if err != nil {
		return
	}
	for _, l := range live {
		r, ok := s.fleet.Get(l.RobotID)
		if !ok || fleetview.SubjectMayDrive(r, l.OperatorID) {
			continue
		}
		rev, err := s.store.revoke(ctx, l.RobotID, "service:"+serviceName)
		if err != nil {
			continue // already gone
		}
		s.log.Info("lease revoked: driver lost access", "robot_id", rev.RobotID, "operator", rev.OperatorID)
		s.publishLease(rev, urpv1.LeaseAction_LEASE_ACTION_REVOKE)
		s.emitLease(rev.RobotID, nil, "driver lost access")
		s.audit.Record(ctx, auditlog.Entry{Actor: "service:" + serviceName, Action: "control.lease.revoke", RobotID: rev.RobotID,
			Resource: "lease/" + rev.LeaseID, Reason: "driver lost access", Details: map[string]any{"holder": rev.OperatorID}})
	}
}

func (s *Service) onLeaseExpired(ctx context.Context, l *leaseRow) {
	s.log.Info("lease expired", "robot_id", l.RobotID, "lease_id", l.LeaseID, "operator", l.OperatorID)
	s.publishLease(l, urpv1.LeaseAction_LEASE_ACTION_REVOKE)
	s.emitLease(l.RobotID, nil, "expired")
	s.audit.Record(ctx, auditlog.Entry{Actor: "service:" + serviceName, Action: "control.lease.expire", RobotID: l.RobotID,
		Resource: "lease/" + l.LeaseID, Details: map[string]any{"operator_id": l.OperatorID}})
}

func (s *Service) rebroadcastLoop(ctx context.Context) {
	t := time.NewTicker(leaseRebroadcast)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			live, err := s.store.live(ctx)
			if err != nil {
				continue
			}
			metrics.LeasesActive.Set(float64(len(live)))
			for _, l := range live {
				s.publishLease(l, urpv1.LeaseAction_LEASE_ACTION_RENEW)
			}
		}
	}
}

// onAck surfaces edge rejections of fire-and-forget setpoints.
func (s *Service) onAck(msg *nats.Msg) {
	robotID, err := urp.RobotIDFromSubject(msg.Subject)
	if err != nil {
		return
	}
	var ack urpv1.CommandAck
	if err := proto.Unmarshal(msg.Data, &ack); err != nil || urp.CheckHeader(ack.GetHeader(), robotID) != nil {
		return
	}
	metrics.Commands.WithLabelValues(urpv1.CommandKind_COMMAND_KIND_VELOCITY_SETPOINT.String(), "edge_"+ack.GetReason().String()).Inc()
	s.hub.Publish(controlEvent{robotID: robotID, resp: &apiv1.WatchControlResponse{Event: &apiv1.WatchControlResponse_SetpointRejected{SetpointRejected: &ack}}})
}

// sendCommand publishes env as a request and waits for the edge ACK.
func (s *Service) sendCommand(ctx context.Context, env *urpv1.CommandEnvelope, timeout time.Duration) (*urpv1.CommandAck, error) {
	data, err := proto.Marshal(env)
	if err != nil {
		return nil, err
	}
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	reply, err := s.nc.RequestWithContext(rctx, urp.Subject(env.GetRobotId(), urp.SuffixCommand), data)
	if err != nil {
		return nil, err
	}
	var ack urpv1.CommandAck
	if err := proto.Unmarshal(reply.Data, &ack); err != nil {
		return nil, err
	}
	if ack.GetCommandId() != env.GetCommandId() {
		return nil, errors.New("ack for a different command")
	}
	return &ack, nil
}

// publishSetpoint sends a velocity setpoint on Core NATS (fire-and-forget).
// Setpoints are never sent through JetStream and never retried (ADR-007).
func (s *Service) publishSetpoint(env *urpv1.CommandEnvelope) error {
	data, err := proto.Marshal(env)
	if err != nil {
		return err
	}
	if !s.nc.IsConnected() {
		return errors.New("nats disconnected")
	}
	return s.nc.Publish(urp.Subject(env.GetRobotId(), urp.SuffixSetpoint), data)
}
