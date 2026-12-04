// Package telemetry is the telemetry service: it ingests robot state and
// health from Core NATS, validates them, keeps the latest value per robot,
// derives freshness on the server clock, fans out to browser streams and
// writes a down-sampled history.
package telemetry

import (
	"context"
	"embed"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/gen/orgcs/api/v1/apiv1connect"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/app"
	"github.com/ansl/ground-control/backend/internal/fleetview"
	"github.com/ansl/ground-control/backend/internal/platform/auditlog"
	"github.com/ansl/ground-control/backend/internal/platform/database"
	"github.com/ansl/ground-control/backend/internal/platform/metrics"
	"github.com/ansl/ground-control/backend/internal/platform/natsx"
	"github.com/ansl/ground-control/backend/internal/platform/objstore"
	"github.com/ansl/ground-control/backend/internal/urp"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

const (
	schema      = "telemetry"
	serviceName = "telemetry"
)

// Module registers the telemetry service.
var Module = app.Module{Name: serviceName, Register: Register}

type latest struct {
	state      *urpv1.RobotState
	receivedAt time.Time
	freshness  apiv1.Freshness
}

// Service is the telemetry service.
type Service struct {
	log          *slog.Logger
	fleet        fleetview.Reader
	history      *history
	staleAfter   time.Duration
	offlineAfter time.Duration

	mu          sync.RWMutex
	latest      map[string]*latest
	health      map[string]*apiv1.HealthSnapshot
	lidar       map[string]*apiv1.WatchLidarResponse
	seq         *urp.SequenceTracker
	subs        map[*subscriber]struct{}
	subsMu      sync.RWMutex
	lidarSubs   map[*lidarSubscriber]struct{}
	lidarSubsMu sync.RWMutex
	mapGrid     map[string]*apiv1.WatchLocalMapResponse // latest full grid
	mapPose     map[string]*urpv1.Pose2D                // latest pose from any frame
	mapSubs     map[*localMapSubscriber]struct{}
	mapSubsMu   sync.RWMutex
	nowFunc     func() time.Time
	nc          *nats.Conn
	objects     *objstore.Store
	bucket      string
	audit       auditlog.Logger
	logMu       sync.Mutex
	logJobs     map[string]*vehicleLogJob
	activeLogs  map[string]string
	coordURL    string // NLU/map-merge coordinator; empty = MergeLocalMaps unavailable
	coordHTTP   *http.Client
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
	d.Server.AddReadinessCheck("telemetry-db", database.ReadinessCheck(pool))

	kv, err := natsx.FleetBucket(ctx, d.JS)
	if err != nil {
		return err
	}
	view, err := fleetview.Watch(ctx, d.Log, kv)
	if err != nil {
		return err
	}
	log := d.Log.With("component", serviceName)
	s := newService(log, view, d.Cfg.Telemetry.StaleAfter, d.Cfg.Telemetry.OfflineAfter)
	s.nc, s.objects, s.bucket = d.NC, d.Store, d.Cfg.ObjectStore.Bucket
	s.audit = auditlog.NewPublisher(d.JS, serviceName, log)
	s.coordURL, s.coordHTTP = strings.TrimRight(d.Cfg.Coordinator.URL, "/"), &http.Client{Timeout: d.Cfg.Coordinator.Timeout}
	s.history = &history{
		fleet: view,
		log:   log, db: pool, interval: d.Cfg.Telemetry.HistoryInterval, retention: d.Cfg.Telemetry.RetentionDays,
		lastWritten: map[string]time.Time{},
	}
	if err := s.history.maintainPartitions(ctx, time.Now()); err != nil {
		return err
	}
	go s.history.run(ctx)

	if _, err := d.NC.Subscribe(urp.Wildcard(urp.SuffixState), s.onState); err != nil {
		return err
	}
	if _, err := d.NC.Subscribe(urp.Wildcard(urp.SuffixHealth), s.onHealth); err != nil {
		return err
	}
	if _, err := d.NC.Subscribe(urp.Wildcard(urp.SuffixLidar2D), s.onLidar); err != nil {
		return err
	}
	if _, err := d.NC.Subscribe(urp.Wildcard(urp.SuffixLocalMap), s.onLocalMap); err != nil {
		return err
	}
	go s.freshnessLoop(ctx)

	d.Server.Handle(apiv1connect.NewTelemetryServiceHandler(&handler{svc: s}, d.HandlerOptions()))
	return nil
}

func newService(log *slog.Logger, fleet fleetview.Reader, stale, offline time.Duration) *Service {
	return &Service{
		log:          log,
		fleet:        fleet,
		staleAfter:   stale,
		offlineAfter: offline,
		latest:       map[string]*latest{},
		health:       map[string]*apiv1.HealthSnapshot{},
		lidar:        map[string]*apiv1.WatchLidarResponse{},
		seq:          urp.NewSequenceTracker(),
		subs:         map[*subscriber]struct{}{},
		lidarSubs:    map[*lidarSubscriber]struct{}{},
		mapGrid:      map[string]*apiv1.WatchLocalMapResponse{},
		mapPose:      map[string]*urpv1.Pose2D{},
		mapSubs:      map[*localMapSubscriber]struct{}{},
		nowFunc:      time.Now,
		audit:        auditlog.Nop{},
		logJobs:      map[string]*vehicleLogJob{},
		activeLogs:   map[string]string{},
		coordHTTP:    http.DefaultClient,
	}
}

func (s *Service) classify(receivedAt, now time.Time) apiv1.Freshness {
	age := now.Sub(receivedAt)
	switch {
	case receivedAt.IsZero() || age >= s.offlineAfter:
		return apiv1.Freshness_FRESHNESS_OFFLINE
	case age >= s.staleAfter:
		return apiv1.Freshness_FRESHNESS_STALE
	default:
		return apiv1.Freshness_FRESHNESS_FRESH
	}
}

func (s *Service) onState(msg *nats.Msg) {
	robotID, err := urp.RobotIDFromSubject(msg.Subject)
	if err != nil {
		metrics.NATSMessages.WithLabelValues(serviceName, "state", "rejected").Inc()
		return
	}
	var st urpv1.RobotState
	if err := proto.Unmarshal(msg.Data, &st); err != nil {
		metrics.NATSMessages.WithLabelValues(serviceName, "state", "rejected").Inc()
		return
	}
	s.ingestState(robotID, &st)
}

// ingestState validates and stores one state frame. Exported to tests via
// the same package.
func (s *Service) ingestState(robotID string, st *urpv1.RobotState) bool {
	if _, ok := s.fleet.Get(robotID); !ok {
		metrics.NATSMessages.WithLabelValues(serviceName, "state", "unregistered").Inc()
		return false
	}
	if err := urp.ValidateState(st, robotID); err != nil {
		metrics.NATSMessages.WithLabelValues(serviceName, "state", "rejected").Inc()
		s.log.Debug("state rejected", "robot_id", robotID, "err", err)
		return false
	}
	now := s.nowFunc()
	h := st.GetHeader()
	h.ReceiveTimeUnixNs = now.UnixNano()

	s.mu.Lock()
	if !s.seq.Accept(robotID, h.GetSessionId(), h.GetSequence()) {
		s.mu.Unlock()
		metrics.NATSMessages.WithLabelValues(serviceName, "state", "dropped").Inc()
		return false
	}
	prev := s.latest[robotID]
	s.latest[robotID] = &latest{state: st, receivedAt: now, freshness: apiv1.Freshness_FRESHNESS_FRESH}
	s.mu.Unlock()
	metrics.NATSMessages.WithLabelValues(serviceName, "state", "accepted").Inc()

	if prev == nil || prev.freshness != apiv1.Freshness_FRESHNESS_FRESH {
		s.broadcastFreshness(robotID, apiv1.Freshness_FRESHNESS_FRESH, now)
	}
	snap := &apiv1.StateSnapshot{RobotId: robotID, State: st, ReceivedAt: timestamppb.New(now), Freshness: apiv1.Freshness_FRESHNESS_FRESH}
	s.subsMu.RLock()
	for sub := range s.subs {
		sub.offerState(snap)
	}
	s.subsMu.RUnlock()
	if s.history != nil {
		s.history.offer(robotID, st, now)
	}
	return true
}

func (s *Service) onHealth(msg *nats.Msg) {
	robotID, err := urp.RobotIDFromSubject(msg.Subject)
	if err != nil {
		return
	}
	var h urpv1.HealthReport
	if err := proto.Unmarshal(msg.Data, &h); err != nil || urp.ValidateHealth(&h, robotID) != nil {
		metrics.NATSMessages.WithLabelValues(serviceName, "health", "rejected").Inc()
		return
	}
	if _, ok := s.fleet.Get(robotID); !ok {
		return
	}
	now := s.nowFunc()
	h.Header.ReceiveTimeUnixNs = now.UnixNano()
	snap := &apiv1.HealthSnapshot{RobotId: robotID, Health: &h, ReceivedAt: timestamppb.New(now)}
	s.mu.Lock()
	s.health[robotID] = snap
	s.mu.Unlock()
	s.subsMu.RLock()
	for sub := range s.subs {
		sub.offerHealth(snap)
	}
	s.subsMu.RUnlock()
}

func (s *Service) freshnessLoop(ctx context.Context) {
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.evaluateFreshness(s.nowFunc())
		}
	}
}

func (s *Service) evaluateFreshness(now time.Time) {
	type change struct {
		id   string
		f    apiv1.Freshness
		last time.Time
	}
	var changes []change
	s.mu.Lock()
	for id, l := range s.latest {
		if f := s.classify(l.receivedAt, now); f != l.freshness {
			l.freshness = f
			changes = append(changes, change{id, f, l.receivedAt})
		}
	}
	s.mu.Unlock()
	for _, c := range changes {
		s.broadcastFreshness(c.id, c.f, c.last)
	}
}

func (s *Service) broadcastFreshness(robotID string, f apiv1.Freshness, last time.Time) {
	ev := &apiv1.FreshnessChange{RobotId: robotID, Freshness: f, LastReceivedAt: timestamppb.New(last)}
	s.subsMu.RLock()
	for sub := range s.subs {
		sub.offerFreshness(ev)
	}
	s.subsMu.RUnlock()
}

// snapshot returns the latest state for robotID as an API snapshot.
func (s *Service) snapshot(robotID string, now time.Time) *apiv1.StateSnapshot {
	s.mu.RLock()
	l, ok := s.latest[robotID]
	s.mu.RUnlock()
	if !ok {
		return &apiv1.StateSnapshot{RobotId: robotID, Freshness: apiv1.Freshness_FRESHNESS_OFFLINE}
	}
	return &apiv1.StateSnapshot{
		RobotId:    robotID,
		State:      l.state,
		Freshness:  s.classify(l.receivedAt, now),
		ReceivedAt: timestamppb.New(l.receivedAt),
		AgeMs:      now.Sub(l.receivedAt).Milliseconds(),
	}
}

func (s *Service) ageOf(snap *apiv1.StateSnapshot) (int64, apiv1.Freshness) {
	now := s.nowFunc()
	rt := snap.GetReceivedAt().AsTime()
	return now.Sub(rt).Milliseconds(), s.classify(rt, now)
}

func (s *Service) addSubscriber(sub *subscriber) {
	s.subsMu.Lock()
	s.subs[sub] = struct{}{}
	s.subsMu.Unlock()
}

func (s *Service) removeSubscriber(sub *subscriber) {
	s.subsMu.Lock()
	delete(s.subs, sub)
	s.subsMu.Unlock()
}
