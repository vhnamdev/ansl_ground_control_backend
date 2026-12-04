// Package fleet is the fleet service: robot registry, capabilities and
// connectivity. It is the single writer of the fleet schema and of the
// fleet_registry KV bucket that other services read via fleetview.
package fleet

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/gen/orgcs/api/v1/apiv1connect"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/app"
	"github.com/ansl/ground-control/backend/internal/platform/auditlog"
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
	schema      = "fleet"
	serviceName = "fleet"
)

// Module registers the fleet service.
var Module = app.Module{Name: serviceName, Register: Register}

// Service holds fleet state. The in-memory map mirrors the database and is
// what API reads are served from.
type Service struct {
	configurations configurationRepository
	robotNATSURLs  []string

	log   *slog.Logger
	store *store
	kv    jetstream.KeyValue
	audit auditlog.Logger
	hub   *pubsub.Hub[*apiv1.WatchFleetResponse]

	// mu guards robots. Values are immutable once stored (copy-on-write):
	// readers copy pointers under the read lock and clone outside it, so a
	// read burst never holds the lock for long.
	mu     sync.RWMutex
	robots map[string]*apiv1.Robot
	// liveMu guards live and dirtySeen. Heartbeats (one per robot per
	// second) take only this lock; it must never wait on API reads, or a
	// read burst makes healthy robots look STALE/OFFLINE (stress test
	// 2026-11-20: 128 workers on ListRobots flipped 300 robots offline).
	// Lock order: mu, then liveMu.
	liveMu sync.Mutex
	live   *liveness
	// robots whose last_seen must be flushed to the database
	dirtySeen map[string]time.Time
	// rate limit for "unregistered robot" audit records
	unknownLogged map[string]time.Time

	// dir resolves usernames (sharing, transfer, seed owners).
	dir directory
	// onOrphaned runs when a robot lost its owner (key revocation).
	onOrphaned func(ctx context.Context, robotID string)
	// callout answers NATS auth for robots enrolled with SetRobotKey.
	callout *callout

	// Saved-configuration delivery (see configdelivery.go).
	nc           interface{ Publish(string, []byte) error }
	cfgMu        sync.Mutex
	cfgApplied   map[string]appliedConfig
	cfgPushed    map[string]time.Time
	latestConfig func(ctx context.Context, robotID string) (*apiv1.RobotConfiguration, error)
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
	d.Server.AddReadinessCheck("fleet-db", database.ReadinessCheck(pool))

	kv, err := natsx.FleetBucket(ctx, d.JS)
	if err != nil {
		return err
	}
	s := &Service{
		log:           d.Log.With("component", serviceName),
		store:         &store{db: pool},
		kv:            kv,
		audit:         auditlog.NewPublisher(d.JS, serviceName, d.Log),
		hub:           pubsub.New[*apiv1.WatchFleetResponse](),
		robots:        map[string]*apiv1.Robot{},
		live:          newLiveness(d.Cfg.Fleet.StaleAfter, d.Cfg.Fleet.OfflineAfter),
		dirtySeen:     map[string]time.Time{},
		unknownLogged: map[string]time.Time{},
		nc:            d.NC,
	}
	s.latestConfig = s.store.latestConfiguration
	if d.Cfg.Auth.Mode == config.AuthModeDev {
		s.dir = devDirectory{}
	} else {
		kc := d.Cfg.Keycloak
		s.dir = keycloak.NewAdmin(kc.AdminURL, kc.Realm, kc.ClientID, kc.ClientSecret, nil)
	}
	if err := s.load(ctx); err != nil {
		return err
	}
	if d.Cfg.Fleet.SeedFile != "" {
		if err := s.seed(ctx, d.Cfg.Fleet.SeedFile); err != nil {
			return fmt.Errorf("seed fleet: %w", err)
		}
	}
	if err := s.syncKV(ctx); err != nil {
		return err
	}
	if err := s.subscribe(d.NC); err != nil {
		return err
	}
	if _, err := d.NC.Subscribe("fleet.user.deleted", s.onUserDeleted); err != nil {
		return err
	}
	var sys *nats.Conn
	if d.Cfg.NATS.SysPassword != "" {
		sc := d.Cfg.NATS
		sc.CredsFile, sc.NkeySeedFile, sc.User, sc.Password = "", "", sc.SysUser, sc.SysPassword
		if sys, err = natsx.Connect(ctx, d.Log, sc, "orgcs-fleet-sys"); err != nil {
			return fmt.Errorf("system-account connection: %w", err)
		}
		go func() { <-ctx.Done(); sys.Close() }()
	}
	if err := s.startCallout(d.NC, d.Cfg.NATS.CalloutSeed, sys); err != nil {
		return err
	}
	// A robot that lost its owner loses its key too: whoever held the seed
	// (the deleted member) must not get back in after a transfer.
	s.onOrphaned = func(ctx context.Context, id string) {
		if _, old, err := s.store.deleteKey(ctx, id); err == nil && old != "" {
			s.disconnectRobot(id, "owner account deleted")
		}
	}
	go s.livenessLoop(ctx)
	go s.persistLoop(ctx, d.Cfg.Fleet.LastSeenPersistEvery)

	h := &handler{svc: s}
	d.Server.Handle(apiv1connect.NewFleetServiceHandler(h, d.HandlerOptions()))
	urls, caPEM, err := loadEnrollmentConfig(d.Cfg.RobotNATS.URLs, d.Cfg.RobotNATS.CAFile)
	if err != nil {
		return fmt.Errorf("enrollment config: %w", err)
	}
	s.robotNATSURLs = urls
	d.Server.Handle(apiv1connect.NewEnrollmentServiceHandler(&enrollmentHandler{svc: s, natsURLs: urls, caPEM: caPEM}, d.HandlerOptions()))
	d.Server.Handle(apiv1connect.NewIdentityServiceHandler(&identityHandler{}, d.HandlerOptions()))
	return nil
}

// load fills the in-memory registry from the database.
func (s *Service) load(ctx context.Context) error {
	robots, err := s.store.list(ctx)
	if err != nil {
		return fmt.Errorf("load robots: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.liveMu.Lock()
	defer s.liveMu.Unlock()
	for _, r := range robots {
		s.live.init(r.GetRobotId(), r.GetLastSeenAt() != nil)
		r.Connectivity = s.live.get(r.GetRobotId())
		s.robots[r.GetRobotId()] = r
	}
	s.log.Info("fleet registry loaded", "robots", len(robots))
	return nil
}

// syncKV makes the KV bucket mirror the registry exactly.
func (s *Service) syncKV(ctx context.Context) error {
	snapshot := s.list()

	keep := map[string]bool{}
	for _, r := range snapshot {
		keep[r.GetRobotId()] = true
		if err := s.putKV(ctx, r); err != nil {
			return err
		}
	}
	keys, err := s.kv.ListKeys(ctx)
	if err != nil {
		return err
	}
	for k := range keys.Keys() {
		if !keep[k] {
			_ = s.kv.Delete(ctx, k)
		}
	}
	return nil
}

func (s *Service) putKV(ctx context.Context, r *apiv1.Robot) error {
	b, err := proto.Marshal(r)
	if err != nil {
		return err
	}
	_, err = s.kv.Put(ctx, r.GetRobotId(), b)
	return err
}

// upsert replaces a robot in memory, then publishes to KV and watchers.
// Callers must not hold s.mu.
func (s *Service) upsert(ctx context.Context, r *apiv1.Robot) {
	s.mu.Lock()
	s.liveMu.Lock()
	r.Connectivity = s.live.get(r.GetRobotId())
	s.liveMu.Unlock()
	s.robots[r.GetRobotId()] = r
	snapshot := proto.Clone(r).(*apiv1.Robot)
	s.mu.Unlock()
	s.publish(ctx, snapshot)
}

func (s *Service) publish(ctx context.Context, snapshot *apiv1.Robot) {
	if err := s.putKV(ctx, snapshot); err != nil {
		s.log.Error("fleet kv put failed", "robot_id", snapshot.GetRobotId(), "err", err)
	}
	s.hub.Publish(&apiv1.WatchFleetResponse{Event: &apiv1.WatchFleetResponse_Upsert{Upsert: snapshot}})
}

// get returns a clone of a robot with its latest last_seen.
func (s *Service) get(id string) (*apiv1.Robot, bool) {
	s.mu.RLock()
	r, ok := s.robots[id]
	s.mu.RUnlock()
	if !ok {
		return nil, false
	}
	return s.withLastSeen([]*apiv1.Robot{r})[0], true
}

// list returns clones of all robots with their latest last_seen.
func (s *Service) list() []*apiv1.Robot {
	s.mu.RLock()
	ptrs := make([]*apiv1.Robot, 0, len(s.robots))
	for _, r := range s.robots {
		ptrs = append(ptrs, r)
	}
	s.mu.RUnlock()
	return s.withLastSeen(ptrs)
}

// withLastSeen clones robots (outside mu: stored values are immutable) and
// fills last_seen from the heartbeat clock, which is updated without
// touching the stored robot.
func (s *Service) withLastSeen(rs []*apiv1.Robot) []*apiv1.Robot {
	seen := make([]time.Time, len(rs))
	s.liveMu.Lock()
	for i, r := range rs {
		seen[i] = s.live.lastSeen[r.GetRobotId()]
	}
	s.liveMu.Unlock()
	out := make([]*apiv1.Robot, len(rs))
	for i, r := range rs {
		c := proto.Clone(r).(*apiv1.Robot)
		if !seen[i].IsZero() && (c.GetLastSeenAt() == nil || seen[i].After(c.GetLastSeenAt().AsTime())) {
			c.LastSeenAt = timestamppb.New(seen[i])
		}
		out[i] = c
	}
	return out
}

// subscribe attaches the robot-plane ingest handlers.
func (s *Service) subscribe(nc *nats.Conn) error {
	if _, err := nc.Subscribe(urp.Wildcard(urp.SuffixAnnounce), s.onAnnounce); err != nil {
		return err
	}
	if _, err := nc.Subscribe(urp.Wildcard(urp.SuffixHealth), s.onHealth); err != nil {
		return err
	}
	if _, err := nc.Subscribe(urp.Wildcard(urp.SuffixConfigAck), s.onConfigAck); err != nil {
		return err
	}
	return nil
}

func (s *Service) onAnnounce(msg *nats.Msg) {
	robotID, err := urp.RobotIDFromSubject(msg.Subject)
	if err != nil {
		metrics.NATSMessages.WithLabelValues(serviceName, "announce", "rejected").Inc()
		return
	}
	var a urpv1.Announce
	if err := proto.Unmarshal(msg.Data, &a); err != nil {
		metrics.NATSMessages.WithLabelValues(serviceName, "announce", "rejected").Inc()
		return
	}
	now := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := urp.ValidateAnnounce(&a, robotID); err != nil {
		if errors.Is(err, urp.ErrIncompatible) {
			metrics.NATSMessages.WithLabelValues(serviceName, "announce", "incompatible").Inc()
			if s.throttleLog(robotID, now) {
				s.log.Error("announce from incompatible robot rejected", "robot_id", robotID, "err", err,
					"min_protocol", a.GetIdentity().GetMinProtocol(), "max_protocol", a.GetIdentity().GetMaxProtocol())
				s.audit.Record(ctx, auditlog.Entry{
					Actor: "robot:" + robotID, Action: "fleet.announce", RobotID: robotID,
					Outcome: apiv1.AuditOutcome_AUDIT_OUTCOME_DENIED,
					Reason: fmt.Sprintf("%v (robot declares urp %s..%s)", err,
						a.GetIdentity().GetMinProtocol(), a.GetIdentity().GetMaxProtocol()),
				})
			}
			return
		}
		metrics.NATSMessages.WithLabelValues(serviceName, "announce", "rejected").Inc()
		s.log.Warn("announce rejected", "robot_id", robotID, "err", err)
		return
	}

	s.mu.Lock()
	current, known := s.robots[robotID]
	if !known {
		s.mu.Unlock()
		shouldLog := s.throttleLog(robotID, now)
		metrics.NATSMessages.WithLabelValues(serviceName, "announce", "unregistered").Inc()
		if shouldLog {
			s.log.Warn("announce from unregistered robot ignored", "robot_id", robotID)
			s.audit.Record(ctx, auditlog.Entry{
				Actor: "robot:" + robotID, Action: "fleet.announce", RobotID: robotID,
				Outcome: apiv1.AuditOutcome_AUDIT_OUTCOME_DENIED, Reason: "robot not registered",
			})
		}
		return
	}
	if a.GetIdentity().GetVehicleType() != current.GetVehicleType() {
		s.mu.Unlock()
		s.log.Error("announce vehicle_type mismatch with registry; ignored",
			"robot_id", robotID, "registered", current.GetVehicleType(), "announced", a.GetIdentity().GetVehicleType())
		metrics.NATSMessages.WithLabelValues(serviceName, "announce", "rejected").Inc()
		return
	}
	changed := !proto.Equal(current.GetIdentity(), a.GetIdentity()) || !proto.Equal(current.GetCapabilities(), a.GetCapabilities())
	s.liveMu.Lock()
	tr := s.live.seen(robotID, now)
	s.dirtySeen[robotID] = now
	conn := s.live.get(robotID)
	s.liveMu.Unlock()
	updated := proto.Clone(current).(*apiv1.Robot)
	updated.Identity = a.GetIdentity()
	updated.Capabilities = a.GetCapabilities()
	updated.LastAnnounceAt = timestamppb.New(now)
	updated.LastSeenAt = timestamppb.New(now)
	updated.Connectivity = conn
	s.robots[robotID] = updated
	snapshot := proto.Clone(updated).(*apiv1.Robot)
	s.mu.Unlock()

	metrics.NATSMessages.WithLabelValues(serviceName, "announce", "accepted").Inc()
	s.configCatchUp(robotID, a.GetAppliedConfigRevision(), now)
	if changed {
		if err := s.store.saveAnnounce(ctx, robotID, a.GetIdentity(), a.GetCapabilities(), now); err != nil {
			s.log.Error("persist announce failed", "robot_id", robotID, "err", err)
		}
		s.log.Info("robot capabilities updated", "robot_id", robotID, "adapter", a.GetIdentity().GetAdapterName())
	}
	if changed || tr != nil {
		s.publish(ctx, snapshot)
	}
	if tr != nil {
		s.recordTransition(ctx, *tr)
	}
}

// throttleLog reports whether a rejection for robotID should be logged and
// audited now (at most once a minute per robot: a misconfigured robot
// re-announces every few seconds).
func (s *Service) throttleLog(robotID string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if now.Sub(s.unknownLogged[robotID]) <= time.Minute {
		return false
	}
	s.unknownLogged[robotID] = now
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
	now := time.Now()
	s.mu.RLock()
	_, known := s.robots[robotID]
	s.mu.RUnlock()
	if !known {
		metrics.NATSMessages.WithLabelValues(serviceName, "health", "unregistered").Inc()
		return
	}
	// Hot path: heartbeat clock only.
	s.liveMu.Lock()
	tr := s.live.seen(robotID, now)
	s.dirtySeen[robotID] = now
	s.liveMu.Unlock()
	var snapshot *apiv1.Robot
	if tr != nil { // came online: rare, replace the stored robot
		s.mu.Lock()
		if cur, ok := s.robots[robotID]; ok {
			upd := proto.Clone(cur).(*apiv1.Robot)
			s.liveMu.Lock()
			upd.Connectivity = s.live.get(robotID)
			s.liveMu.Unlock()
			upd.LastSeenAt = timestamppb.New(now)
			s.robots[robotID] = upd
			snapshot = proto.Clone(upd).(*apiv1.Robot)
		}
		s.mu.Unlock()
	}
	metrics.NATSMessages.WithLabelValues(serviceName, "health", "accepted").Inc()
	if snapshot != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		s.publish(ctx, snapshot)
		s.recordTransition(ctx, *tr)
	}
}

func (s *Service) livenessLoop(ctx context.Context) {
	t := time.NewTicker(250 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			s.mu.Lock()
			s.liveMu.Lock()
			trs := s.live.evaluate(now)
			seen := make(map[string]time.Time, len(trs))
			for _, tr := range trs {
				seen[tr.robotID] = s.live.lastSeen[tr.robotID]
			}
			s.liveMu.Unlock()
			type change struct {
				snap *apiv1.Robot
				tr   transition
			}
			var changes []change
			counts := map[apiv1.Connectivity]int{}
			for _, tr := range trs {
				if r, ok := s.robots[tr.robotID]; ok {
					upd := proto.Clone(r).(*apiv1.Robot)
					upd.Connectivity = tr.to
					if t := seen[tr.robotID]; !t.IsZero() {
						upd.LastSeenAt = timestamppb.New(t)
					}
					s.robots[tr.robotID] = upd
					changes = append(changes, change{snap: proto.Clone(upd).(*apiv1.Robot), tr: tr})
				}
			}
			for _, r := range s.robots {
				counts[r.GetConnectivity()]++
			}
			s.mu.Unlock()
			for c, n := range counts {
				metrics.RobotsByConnectivity.WithLabelValues(c.String()).Set(float64(n))
			}
			for _, c := range changes {
				s.publish(ctx, c.snap)
				s.recordTransition(ctx, c.tr)
			}
		}
	}
}

func (s *Service) recordTransition(ctx context.Context, tr transition) {
	s.log.Info("robot connectivity changed", "robot_id", tr.robotID, "from", tr.from.String(), "to", tr.to.String())
	s.audit.Record(ctx, auditlog.Entry{
		Actor:   "service:" + serviceName,
		Action:  "fleet.connectivity",
		RobotID: tr.robotID,
		Details: map[string]any{"from": tr.from.String(), "to": tr.to.String()},
	})
}

func (s *Service) persistLoop(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.liveMu.Lock()
			batch := s.dirtySeen
			s.dirtySeen = map[string]time.Time{}
			s.liveMu.Unlock()
			if err := s.store.saveLastSeen(ctx, batch); err != nil && ctx.Err() == nil {
				s.log.Error("persist last_seen failed", "err", err)
			}
		}
	}
}
