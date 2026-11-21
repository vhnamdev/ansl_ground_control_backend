// Package audit is the audit/alert worker: it persists audit records and
// robot events from JetStream (at-least-once, idempotent), evaluates alert
// rules on live state and connectivity, and serves AuditService and
// AlertService.
package audit

import (
	"context"
	"embed"
	"io/fs"
	"log/slog"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/protobuf/proto"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/gen/orgcs/api/v1/apiv1connect"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/app"
	"github.com/ansl/ground-control/backend/internal/fleetview"
	"github.com/ansl/ground-control/backend/internal/platform/database"
	"github.com/ansl/ground-control/backend/internal/platform/metrics"
	"github.com/ansl/ground-control/backend/internal/platform/natsx"
	"github.com/ansl/ground-control/backend/internal/platform/pubsub"
	"github.com/ansl/ground-control/backend/internal/urp"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

const (
	schema      = "audit"
	serviceName = "audit"
)

// Module registers the audit/alert worker.
var Module = app.Module{Name: serviceName, Register: Register}

// Service is the audit/alert worker.
type Service struct {
	log   *slog.Logger
	store *store
	fleet fleetview.Reader
	hub   *pubsub.Hub[*apiv1.Alert]

	mu      sync.Mutex
	open    map[string]map[string]*apiv1.Alert // robot -> code -> open alert
	tracker *ruleTracker
	// state frames are evaluated at most this often per robot
	lastEval map[string]time.Time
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
	d.Server.AddReadinessCheck("audit-db", database.ReadinessCheck(pool))
	kv, err := natsx.FleetBucket(ctx, d.JS)
	if err != nil {
		return err
	}
	view, err := fleetview.Watch(ctx, d.Log, kv)
	if err != nil {
		return err
	}
	s := &Service{
		log: d.Log.With("component", serviceName), store: &store{db: pool}, fleet: view,
		hub: pubsub.New[*apiv1.Alert](), open: map[string]map[string]*apiv1.Alert{},
		tracker: newRuleTracker(), lastEval: map[string]time.Time{},
	}
	open, err := s.store.openAlerts(ctx)
	if err != nil {
		return err
	}
	for _, a := range open {
		s.setOpen(a)
	}
	if err := s.consume(ctx, d.JS, natsx.StreamAudit, "audit-worker-entries", "audit.>", s.handleEntry); err != nil {
		return err
	}
	if err := s.consume(ctx, d.JS, natsx.StreamRobotEvents, "audit-worker-events", "robot.*.event", s.handleEvent); err != nil {
		return err
	}
	if _, err := d.NC.Subscribe(urp.Wildcard(urp.SuffixState), s.onState); err != nil {
		return err
	}
	go s.connectivityLoop(ctx)
	go s.retentionLoop(ctx, d.Cfg.Audit.RetentionDays)

	h := &handler{svc: s}
	d.Server.Handle(apiv1connect.NewAuditServiceHandler(h, d.HandlerOptions()))
	d.Server.Handle(apiv1connect.NewAlertServiceHandler(h, d.HandlerOptions()))
	return nil
}

func (s *Service) consume(ctx context.Context, js jetstream.JetStream, stream, durable, filter string, fn func(context.Context, jetstream.Msg) error) error {
	name, idle := natsx.Durable(durable)
	deliver := jetstream.DeliverAllPolicy
	if natsx.Scoped() {
		deliver = jetstream.DeliverNewPolicy // a test process: not the stack's history
	}
	cons, err := js.CreateOrUpdateConsumer(ctx, stream, jetstream.ConsumerConfig{
		Durable: name, InactiveThreshold: idle, FilterSubject: filter, AckPolicy: jetstream.AckExplicitPolicy,
		DeliverPolicy: deliver, MaxDeliver: 20, AckWait: 30 * time.Second,
	})
	if err != nil {
		return err
	}
	cc, err := cons.Consume(func(msg jetstream.Msg) {
		if err := fn(ctx, msg); err != nil {
			s.log.Error("persist failed; will retry", "stream", stream, "subject", msg.Subject(), "err", err)
			_ = msg.NakWithDelay(2 * time.Second)
			return
		}
		_ = msg.Ack()
	})
	if err != nil {
		return err
	}
	go func() { <-ctx.Done(); cc.Stop() }()
	return nil
}

func (s *Service) handleEntry(ctx context.Context, msg jetstream.Msg) error {
	var e apiv1.AuditEntry
	if err := proto.Unmarshal(msg.Data(), &e); err != nil || e.GetEntryId() == "" {
		_ = msg.Term()
		return nil
	}
	if err := s.store.insertEntry(ctx, &e); err != nil {
		return err
	}
	metrics.NATSMessages.WithLabelValues(serviceName, "audit_entry", "accepted").Inc()
	return nil
}

func (s *Service) handleEvent(ctx context.Context, msg jetstream.Msg) error {
	robotID, err := urp.RobotIDFromSubject(msg.Subject())
	var ev urpv1.RobotEvent
	if err != nil || proto.Unmarshal(msg.Data(), &ev) != nil || urp.ValidateEvent(&ev, robotID) != nil {
		metrics.NATSMessages.WithLabelValues(serviceName, "event", "rejected").Inc()
		_ = msg.Term()
		return nil
	}
	fresh, err := s.store.insertEvent(ctx, robotID, &ev, msg.Data())
	if err != nil {
		return err
	}
	metrics.NATSMessages.WithLabelValues(serviceName, "event", "accepted").Inc()
	if fresh && ev.GetSeverity() >= urpv1.Severity_SEVERITY_ERROR {
		s.raise(ctx, &apiv1.Alert{RobotId: robotID, Code: "event." + ev.GetCode(), Severity: ev.GetSeverity(),
			Message: ev.GetMessage(), Source: "robot.event"})
	}
	return nil
}

func (s *Service) setOpen(a *apiv1.Alert) {
	m, ok := s.open[a.GetRobotId()]
	if !ok {
		m = map[string]*apiv1.Alert{}
		s.open[a.GetRobotId()] = m
	}
	m[a.GetCode()] = a
}

func (s *Service) isOpen(robotID, code string) bool {
	_, ok := s.open[robotID][code]
	return ok
}

func (s *Service) raise(ctx context.Context, a *apiv1.Alert) {
	out, err := s.store.raiseAlert(ctx, a)
	if err != nil {
		s.log.Error("raise alert failed", "robot_id", a.GetRobotId(), "code", a.GetCode(), "err", err)
		return
	}
	if out == nil { // already open
		return
	}
	s.mu.Lock()
	s.setOpen(out)
	s.mu.Unlock()
	s.log.Info("alert raised", "robot_id", out.GetRobotId(), "code", out.GetCode(), "severity", out.GetSeverity().String())
	s.hub.Publish(out)
}

func (s *Service) clear(ctx context.Context, robotID, code string) {
	out, err := s.store.clearAlert(ctx, robotID, code)
	if err != nil {
		s.log.Error("clear alert failed", "robot_id", robotID, "code", code, "err", err)
		return
	}
	s.mu.Lock()
	delete(s.open[robotID], code)
	s.mu.Unlock()
	if out != nil {
		s.hub.Publish(out)
	}
}

func (s *Service) onState(msg *nats.Msg) {
	robotID, err := urp.RobotIDFromSubject(msg.Subject)
	if err != nil {
		return
	}
	if _, ok := s.fleet.Get(robotID); !ok {
		return
	}
	now := time.Now()
	s.mu.Lock()
	if now.Sub(s.lastEval[robotID]) < 200*time.Millisecond {
		s.mu.Unlock()
		return
	}
	s.lastEval[robotID] = now
	s.mu.Unlock()

	var st urpv1.RobotState
	if proto.Unmarshal(msg.Data, &st) != nil || urp.ValidateState(&st, robotID) != nil {
		return
	}
	s.mu.Lock()
	decisions := s.tracker.evaluate(robotID, &st, now, func(code string) bool { return s.isOpen(robotID, code) })
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, d := range decisions {
		if d.raise {
			s.raise(ctx, &apiv1.Alert{RobotId: robotID, Code: d.code, Severity: d.severity, Message: d.message, Source: "telemetry.state"})
		} else {
			s.clear(ctx, robotID, d.code)
		}
	}
}

// connectivityLoop maps fleet connectivity onto link.* alerts.
func (s *Service) connectivityLoop(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			for _, r := range s.fleet.List() {
				id := r.GetRobotId()
				want, sev, msg := connectivityAlert(r.GetConnectivity())
				if !r.GetEnabled() {
					want = "" // quarantined robots are expected to be offline
				}
				for _, code := range []string{"link.stale", "link.offline"} {
					s.mu.Lock()
					open := s.isOpen(id, code)
					s.mu.Unlock()
					if code == want && !open {
						s.raise(ctx, &apiv1.Alert{RobotId: id, Code: code, Severity: sev, Message: msg, Source: "fleet.heartbeat"})
					} else if code != want && open {
						s.clear(ctx, id, code)
					}
				}
			}
		}
	}
}

func (s *Service) retentionLoop(ctx context.Context, days int) {
	t := time.NewTicker(6 * time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := s.store.purge(ctx, days); err != nil {
				s.log.Error("audit retention failed", "err", err)
			}
		}
	}
}
