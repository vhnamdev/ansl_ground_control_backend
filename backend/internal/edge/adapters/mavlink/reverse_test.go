package mavlink

import (
	"context"
	"math"
	"testing"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
)

// reverseFixture: armed, RC off, MISSION selected, PX4 in HOLD; the PX4 mode switch is replaced by a recorder.
func reverseFixture(t *testing.T) (*Adapter, *time.Time, *[]*common.MessageTunnel, *[]urpv1.OperatingMode) {
	t.Helper()
	a, now, packets := manualFixture(t)
	a.cfg.ManualReverse = true
	a.v.selected, a.v.mode = urpv1.OperatingMode_OPERATING_MODE_MISSION, "HOLD"
	selected := []urpv1.OperatingMode{}
	a.reverse.selectMode = func(_ context.Context, m urpv1.OperatingMode) adapter.Result {
		selected = append(selected, m)
		a.mu.Lock()
		a.v.selected, a.v.selectSeq = m, a.v.selectSeq+1
		a.v.mode = map[bool]string{true: "MANUAL", false: "HOLD"}[m == urpv1.OperatingMode_OPERATING_MODE_MANUAL]
		a.mu.Unlock()
		return adapter.Applied("ok")
	}
	return a, now, packets, &selected
}

func TestReverseRefusals(t *testing.T) {
	for name, tweak := range map[string]func(a *Adapter){
		"reverse not enabled":      func(a *Adapter) { a.cfg.ManualReverse = false },
		"operator selected MANUAL": func(a *Adapter) { a.v.selected = urpv1.OperatingMode_OPERATING_MODE_MANUAL },
		"disarmed":                 func(a *Adapter) { a.v.armed = false },
		"RC on": func(a *Adapter) {
			a.onRCLink(&common.MessageNamedValueFloat{Name: rcLinkKey, Value: 2, TimeBootMs: 2000}, a.now())
		},
		"operator session active": func(a *Adapter) { a.velocity.active = true },
		"transport fault":         func(a *Adapter) { a.velocity.fault = true },
		"stale heartbeat":         func(a *Adapter) { a.v.lastHB = a.v.lastHB.Add(-2 * time.Second) },
	} {
		t.Run(name, func(t *testing.T) {
			a, _, packets, selected := reverseFixture(t)
			tweak(a)
			if err := a.ReverseBegin(context.Background()); err == nil {
				t.Fatal("reverse accepted")
			}
			if len(*selected) != 0 || len(*packets) != 0 || a.manual.internalLease {
				t.Fatal("refusal had side effects", *selected, len(*packets))
			}
		})
	}
}

func TestReverseStreamsLimitedFramesAndRestoresHold(t *testing.T) {
	a, now, packets, selected := reverseFixture(t)
	if err := a.ReverseBegin(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !a.manual.internalLease || a.manual.operatorID != reverseOperator {
		t.Fatal("neutral source has no lease")
	}
	a.SetManualLease("", "", time.Time{}) // the watchdog clears the web lease every 20 ms
	if a.manual.leaseID == "" {
		t.Fatal("internal lease wiped by the watchdog")
	}
	for i := 0; i < 3; i++ {
		*now = now.Add(50 * time.Millisecond)
		a.v.lastHB, a.v.rcLinkAt, a.manual.received = *now, *now, *now
		if err := a.ReverseFrame(-.25, .29); err != nil {
			t.Fatal(err)
		}
	}
	if len(*packets) != 3 || (*packets)[0].Payload[4] != 3 || (*packets)[1].Payload[4] != 4 {
		t.Fatal("expected BEGIN then samples", len(*packets))
	}
	p := manualMotion(t, (*packets)[2])
	if got := reverseFrameValue(p, 4); math.Abs(got+.25) > 1e-7 {
		t.Fatal("speed", got)
	}
	if got := reverseFrameValue(p, 8); math.Abs(got+.29) > 1e-6 { // firmware right-positive
		t.Fatal("yaw", got)
	}
	if a.ReverseFrame(-.26, 0) == nil || a.ReverseFrame(-.2, .31) == nil {
		t.Fatal("out-of-profile frame accepted")
	}
	a.ReverseEnd(context.Background())
	last := (*packets)[len(*packets)-1]
	if last.Payload[4] != 5 {
		t.Fatal("no authority END")
	}
	if got := reverseFrameValue(manualMotion(t, last), 4); got != 0 {
		t.Fatal("END not zero", got)
	}
	if want := []urpv1.OperatingMode{urpv1.OperatingMode_OPERATING_MODE_MANUAL, urpv1.OperatingMode_OPERATING_MODE_MISSION}; len(*selected) != 2 || (*selected)[0] != want[0] || (*selected)[1] != want[1] {
		t.Fatal("mode selections", *selected)
	}
	if a.manual.internalLease || a.manual.leaseID != "" || a.ReverseFrame(-.2, 0) == nil {
		t.Fatal("not released")
	}
	a.ReverseEnd(context.Background()) // idempotent
	if len(*selected) != 2 {
		t.Fatal("second End restored again")
	}
}

func TestReverseEndKeepsAnOperatorsLaterSelection(t *testing.T) {
	a, _, _, selected := reverseFixture(t)
	if err := a.ReverseBegin(context.Background()); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.v.selectSeq++ // an operator command selected a mode meanwhile
	a.mu.Unlock()
	a.ReverseEnd(context.Background())
	if len(*selected) != 1 {
		t.Fatal("overrode the operator's selection", *selected)
	}
}

func TestReverseUsesLiveOperatorLeaseIdentity(t *testing.T) {
	a, now, _, _ := reverseFixture(t)
	a.SetManualLease(manualTestLease, "operator", now.Add(time.Minute))
	if err := a.ReverseBegin(context.Background()); err != nil {
		t.Fatal(err)
	}
	if a.manual.internalLease || a.reverse.lease.String() != manualTestLease {
		t.Fatal("should reuse the web lease the neutral source already follows")
	}
	a.ReverseEnd(context.Background())
	if a.manual.leaseID != manualTestLease {
		t.Fatal("End erased the operator's lease")
	}
}

func TestReverseCancelledDuringBeginRestoresModeAndHold(t *testing.T) {
	a, now, _, selected := reverseFixture(t)
	holds := 0
	a.reverse.forceHold = func(c context.Context) error {
		if c.Err() != nil {
			t.Fatal("HOLD sent on a cancelled context")
		}
		holds++
		return nil
	}
	inner := a.reverse.selectMode
	a.reverse.selectMode = func(c context.Context, m urpv1.OperatingMode) adapter.Result {
		if m == urpv1.OperatingMode_OPERATING_MODE_MISSION && c.Err() != nil {
			t.Fatal("restore used the cancelled context")
		}
		*now = now.Add(10 * time.Second) // slow switch
		return inner(c, m)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := a.ReverseBegin(ctx); err == nil {
		t.Fatal("begin succeeded on a cancelled context")
	}
	if a.v.selected != urpv1.OperatingMode_OPERATING_MODE_MISSION || holds != 1 || a.manual.internalLease || a.reverse.active {
		t.Fatal("not undone", a.v.selected, holds, *selected)
	}
	a.v.lastHB, a.v.rcLinkAt, a.manual.received = *now, *now, *now
	if err := a.ReverseBegin(context.Background()); err != nil {
		t.Fatal("later reverse refused:", err)
	}
	if !a.manual.leaseUntil.Equal(now.Add(15 * time.Second)) {
		t.Fatal("lease not refreshed after the mode switch", a.manual.leaseUntil)
	}
}
