package telemetry

import (
	"connectrpc.com/connect"
	"context"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/fleetview"
)

var t0 = time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)

func ageOf(now time.Time) func(*apiv1.StateSnapshot) (int64, apiv1.Freshness) {
	return func(s *apiv1.StateSnapshot) (int64, apiv1.Freshness) {
		return now.Sub(s.GetReceivedAt().AsTime()).Milliseconds(), apiv1.Freshness_FRESHNESS_FRESH
	}
}

func snap(id string, at time.Time) *apiv1.StateSnapshot {
	return &apiv1.StateSnapshot{RobotId: id, ReceivedAt: timestamppb.New(at)}
}

func TestSubscriberCoalescesAndRateLimits(t *testing.T) {
	sub := newSubscriber(nil, 10, false, func(string) bool { return true }) // 100 ms per robot
	for i := 0; i < 5; i++ {
		sub.offerState(snap("r1", t0.Add(time.Duration(i)*time.Millisecond)))
	}
	out, wait, _ := sub.drain(t0, ageOf(t0))
	if len(out) != 1 || wait != 0 {
		t.Fatalf("expected 1 coalesced update, got %d (wait %v)", len(out), wait)
	}
	if got := out[0].GetState().GetReceivedAt().AsTime(); !got.Equal(t0.Add(4 * time.Millisecond)) {
		t.Fatalf("latest-wins violated: got %v", got)
	}
	sub.offerState(snap("r1", t0.Add(10*time.Millisecond)))
	out, wait, _ = sub.drain(t0.Add(40*time.Millisecond), ageOf(t0))
	if len(out) != 0 || wait != 60*time.Millisecond {
		t.Fatalf("expected update held back 60ms, got %d / %v", len(out), wait)
	}
	out, _, _ = sub.drain(t0.Add(100*time.Millisecond), ageOf(t0))
	if len(out) != 1 {
		t.Fatalf("held update not released: %d", len(out))
	}
}

func TestSubscriberFiltersAndNeverDropsFreshness(t *testing.T) {
	sub := newSubscriber([]string{"r1"}, 10, false, func(id string) bool { return id != "hidden" })
	sub.offerState(snap("r2", t0)) // not requested
	sub.offerFreshness(&apiv1.FreshnessChange{RobotId: "r1", Freshness: apiv1.Freshness_FRESHNESS_STALE})
	sub.offerFreshness(&apiv1.FreshnessChange{RobotId: "r1", Freshness: apiv1.Freshness_FRESHNESS_FRESH})
	out, _, _ := sub.drain(t0, ageOf(t0))
	if len(out) != 2 || out[0].GetFreshness().GetFreshness() != apiv1.Freshness_FRESHNESS_STALE {
		t.Fatalf("freshness events must be delivered in order, got %v", out)
	}
	all := newSubscriber(nil, 10, true, func(id string) bool { return id != "hidden" })
	all.offerState(snap("hidden", t0))
	all.offerHealth(&apiv1.HealthSnapshot{RobotId: "hidden"})
	if out, _, _ := all.drain(t0, ageOf(t0)); len(out) != 0 {
		t.Fatal("invisible robot leaked into stream")
	}
}

func TestSubscriberOverflowDisconnects(t *testing.T) {
	sub := newSubscriber(nil, 10, false, func(string) bool { return true })
	for i := 0; i <= maxQueuedEvents; i++ {
		sub.offerFreshness(&apiv1.FreshnessChange{RobotId: "r"})
	}
	if _, _, overflow := sub.drain(t0, ageOf(t0)); !overflow {
		t.Fatal("expected overflow")
	}
}

func state(seq uint64, session string) *urpv1.RobotState {
	return &urpv1.RobotState{
		Header:        &urpv1.Header{RobotId: "ugv-001", Sequence: seq, SessionId: session, SourceTimeUnixNs: 1},
		Position:      &urpv1.GeoPosition{LatitudeDeg: 21, LongitudeDeg: 105},
		PositionValid: true,
	}
}

func TestIngestAndFreshness(t *testing.T) {
	fleet := fleetview.Static{"ugv-001": &apiv1.Robot{RobotId: "ugv-001"}}
	s := newService(slog.New(slog.NewTextHandler(io.Discard, nil)), fleet, 2*time.Second, 10*time.Second)
	now := t0
	s.nowFunc = func() time.Time { return now }
	sub := newSubscriber(nil, 50, false, func(string) bool { return true })
	s.addSubscriber(sub)

	if !s.ingestState("ugv-001", state(1, "a")) {
		t.Fatal("valid frame rejected")
	}
	if s.ingestState("ugv-001", state(1, "a")) {
		t.Fatal("duplicate accepted")
	}
	if s.ingestState("ugv-999", state(2, "a")) {
		t.Fatal("unregistered robot accepted")
	}
	if got := s.snapshot("ugv-001", now).GetFreshness(); got != apiv1.Freshness_FRESHNESS_FRESH {
		t.Fatalf("freshness %v", got)
	}
	now = t0.Add(3 * time.Second)
	s.evaluateFreshness(now)
	if got := s.snapshot("ugv-001", now); got.GetFreshness() != apiv1.Freshness_FRESHNESS_STALE || got.GetAgeMs() != 3000 {
		t.Fatalf("after 3s: %v age %d", got.GetFreshness(), got.GetAgeMs())
	}
	now = t0.Add(11 * time.Second)
	s.evaluateFreshness(now)
	if got := s.snapshot("ugv-001", now).GetFreshness(); got != apiv1.Freshness_FRESHNESS_OFFLINE {
		t.Fatalf("after 11s: %v", got)
	}
	out, _, _ := sub.drain(now, s.ageOf)
	var seq []apiv1.Freshness
	for _, m := range out {
		if f := m.GetFreshness(); f != nil {
			seq = append(seq, f.GetFreshness())
		}
	}
	want := []apiv1.Freshness{apiv1.Freshness_FRESHNESS_FRESH, apiv1.Freshness_FRESHNESS_STALE, apiv1.Freshness_FRESHNESS_OFFLINE}
	if len(seq) != len(want) {
		t.Fatalf("transitions %v, want %v", seq, want)
	}
	for i := range want {
		if seq[i] != want[i] {
			t.Fatalf("transitions %v, want %v", seq, want)
		}
	}
	// The queued state snapshot must be reported as stale data, not live.
	for _, m := range out {
		if st := m.GetState(); st != nil && st.GetFreshness() != apiv1.Freshness_FRESHNESS_OFFLINE {
			t.Fatalf("old snapshot sent as %v", st.GetFreshness())
		}
	}
}

// A message authorized when queued must not retain that decision after an
// ownership/share change. Other robots in the same stream remain usable.
func TestSubscriberReauthorizesQueuedMultiRobotBatch(t *testing.T) {
	allowed := map[string]bool{"a": true, "b": true}
	sub := newSubscriber(nil, 10, true, func(id string) bool { return allowed[id] })
	for _, id := range []string{"a", "b"} {
		sub.offerState(snap(id, t0))
		sub.offerHealth(&apiv1.HealthSnapshot{RobotId: id})
		sub.offerFreshness(&apiv1.FreshnessChange{RobotId: id, Freshness: apiv1.Freshness_FRESHNESS_STALE})
	}
	allowed["a"] = false
	out, _, _ := sub.drain(t0, ageOf(t0))
	if len(out) != 3 {
		t.Fatalf("only b's state/health/freshness should remain, got %d", len(out))
	}
	for _, m := range out {
		id := m.GetState().GetRobotId()
		if id == "" {
			id = m.GetHealth().GetRobotId()
		}
		if id == "" {
			id = m.GetFreshness().GetRobotId()
		}
		if id != "b" {
			t.Fatalf("revoked payload leaked: %q", id)
		}
	}
	sub.offerState(snap("a", t0.Add(time.Second)))
	if out, _, _ := sub.drain(t0.Add(time.Second), ageOf(t0)); len(out) != 0 {
		t.Fatal("revoked robot accepted a new event")
	}
}

func TestWatchTelemetryRejectsAnyUnauthorizedExplicitRobot(t *testing.T) {
	fleet := fleetview.Static{"ugv-001": &apiv1.Robot{RobotId: "ugv-001", OwnerSubject: "member"}, "hidden": &apiv1.Robot{RobotId: "hidden", OwnerSubject: "someone-else"}}
	svc := newService(slog.New(slog.NewTextHandler(io.Discard, nil)), fleet, time.Second, 2*time.Second)
	ctx := auth.WithPrincipal(context.Background(), &auth.Principal{Subject: "member", Roles: []string{auth.RoleMember}})
	err := (&handler{svc: svc}).WatchTelemetry(ctx, connect.NewRequest(&apiv1.WatchTelemetryRequest{RobotIds: []string{"ugv-001", "hidden"}}), nil)
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("unauthorized explicit scope accepted: %v", err)
	}
}

func TestSubscriberConcurrentRevocationAndEventOffers(t *testing.T) {
	var allowed atomic.Bool
	allowed.Store(true)
	sub := newSubscriber(nil, 10, true, func(id string) bool { return id == "b" || allowed.Load() })
	var writers sync.WaitGroup
	for i := 0; i < 4; i++ {
		writers.Add(1)
		go func() {
			defer writers.Done()
			for j := 0; j < 100; j++ {
				sub.offerState(snap("a", t0))
				sub.offerState(snap("b", t0))
				sub.offerHealth(&apiv1.HealthSnapshot{RobotId: "a"})
			}
		}()
	}
	allowed.Store(false)
	writers.Wait()
	out, _, _ := sub.drain(t0, ageOf(t0))
	if len(out) != 1 || out[0].GetState().GetRobotId() != "b" {
		t.Fatalf("post-revocation drain leaked queued a: %v", out)
	}
}
