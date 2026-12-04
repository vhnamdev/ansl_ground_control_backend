// One live stream subscriber: keeps only the latest value per robot and
// rate-limits what it sends.

package telemetry

import (
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
)

// maxQueuedEvents bounds undeliverable freshness events per subscriber. A
// client that falls this far behind is disconnected and must resubscribe.
const maxQueuedEvents = 1024

// subscriber is one WatchTelemetry stream. State updates are coalesced
// ("latest wins") and rate-limited per robot, so a slow browser never builds a
// backlog of outdated positions. Freshness transitions are queued in order and
// never coalesced: the UI must not miss a FRESH->STALE edge.
type subscriber struct {
	robots        map[string]bool // nil = every visible robot
	canSee        func(robotID string) bool
	period        time.Duration
	includeHealth bool

	mu            sync.Mutex
	pendingState  map[string]*apiv1.StateSnapshot
	pendingHealth map[string]*apiv1.HealthSnapshot
	events        []*apiv1.WatchTelemetryResponse
	lastSent      map[string]time.Time
	overflow      bool
	signal        chan struct{}
}

func newSubscriber(robotIDs []string, rateHz float64, includeHealth bool, canSee func(string) bool) *subscriber {
	var filter map[string]bool
	if len(robotIDs) > 0 {
		filter = make(map[string]bool, len(robotIDs))
		for _, id := range robotIDs {
			filter[id] = true
		}
	}
	return &subscriber{
		robots:        filter,
		canSee:        canSee,
		period:        time.Duration(float64(time.Second) / rateHz),
		includeHealth: includeHealth,
		pendingState:  map[string]*apiv1.StateSnapshot{},
		pendingHealth: map[string]*apiv1.HealthSnapshot{},
		lastSent:      map[string]time.Time{},
		signal:        make(chan struct{}, 1),
	}
}

func (s *subscriber) wants(robotID string) bool {
	if s.robots != nil && !s.robots[robotID] {
		return false
	}
	return s.canSee(robotID)
}

func (s *subscriber) notify() {
	select {
	case s.signal <- struct{}{}:
	default:
	}
}

func (s *subscriber) offerState(snap *apiv1.StateSnapshot) {
	if !s.wants(snap.GetRobotId()) {
		return
	}
	s.mu.Lock()
	s.pendingState[snap.GetRobotId()] = snap
	s.mu.Unlock()
	s.notify()
}

func (s *subscriber) offerHealth(h *apiv1.HealthSnapshot) {
	if !s.includeHealth || !s.wants(h.GetRobotId()) {
		return
	}
	s.mu.Lock()
	s.pendingHealth[h.GetRobotId()] = h
	s.mu.Unlock()
	s.notify()
}

func (s *subscriber) offerFreshness(f *apiv1.FreshnessChange) {
	if !s.wants(f.GetRobotId()) {
		return
	}
	s.mu.Lock()
	if len(s.events) >= maxQueuedEvents {
		s.overflow = true
	} else {
		s.events = append(s.events, &apiv1.WatchTelemetryResponse{Update: &apiv1.WatchTelemetryResponse_Freshness{Freshness: f}})
	}
	s.mu.Unlock()
	s.notify()
}

// drain returns everything due at `now` and, if some state is held back by
// the rate limit, how long until the next one becomes due (0 = nothing held).
// ageOf computes the data age at send time.
func (s *subscriber) drain(now time.Time, ageOf func(*apiv1.StateSnapshot) (int64, apiv1.Freshness)) (out []*apiv1.WatchTelemetryResponse, wait time.Duration, overflow bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.overflow {
		return nil, 0, true
	}
	for _, event := range s.events {
		if s.wants(event.GetFreshness().GetRobotId()) {
			out = append(out, event)
		}
	}
	s.events = s.events[:0]
	for id, h := range s.pendingHealth {
		if !s.wants(id) {
			delete(s.pendingHealth, id)
			continue
		}
		out = append(out, &apiv1.WatchTelemetryResponse{Update: &apiv1.WatchTelemetryResponse_Health{Health: h}})
		delete(s.pendingHealth, id)
	}
	for id, snap := range s.pendingState {
		if !s.wants(id) {
			delete(s.pendingState, id)
			delete(s.lastSent, id)
			continue
		}
		next := s.lastSent[id].Add(s.period)
		if now.Before(next) {
			if d := next.Sub(now); wait == 0 || d < wait {
				wait = d
			}
			continue
		}
		cp := proto.Clone(snap).(*apiv1.StateSnapshot)
		cp.AgeMs, cp.Freshness = ageOf(snap)
		out = append(out, &apiv1.WatchTelemetryResponse{Update: &apiv1.WatchTelemetryResponse_State{State: cp}})
		s.lastSent[id] = now
		delete(s.pendingState, id)
	}
	return out, wait, false
}
