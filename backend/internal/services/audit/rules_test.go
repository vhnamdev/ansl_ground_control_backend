package audit

import (
	"testing"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

func batteryState(pct float64) *urpv1.RobotState {
	return &urpv1.RobotState{PositionValid: true, Battery: &urpv1.BatteryState{Percent: pct, Availability: urpv1.Availability_AVAILABILITY_AVAILABLE}}
}

// evalLoop applies decisions to an "open" set like the engine does.
func evalLoop(tr *ruleTracker, open map[string]bool, st *urpv1.RobotState, at time.Time) []ruleDecision {
	ds := tr.evaluate("r", st, at, func(c string) bool { return open[c] })
	for _, d := range ds {
		open[d.code] = d.raise
	}
	return ds
}

func TestBatteryHysteresis(t *testing.T) {
	tr, open := newRuleTracker(), map[string]bool{}
	t0 := time.Unix(0, 0)
	evalLoop(tr, open, batteryState(24), t0)
	if !open["battery.low"] || open["battery.critical"] {
		t.Fatalf("24%%: %v", open)
	}
	evalLoop(tr, open, batteryState(27), t0) // between 25 and 30: stays raised
	if !open["battery.low"] {
		t.Fatal("cleared inside hysteresis band")
	}
	evalLoop(tr, open, batteryState(31), t0)
	if open["battery.low"] {
		t.Fatal("not cleared above 30%")
	}
	evalLoop(tr, open, batteryState(5), t0)
	if !open["battery.critical"] || !open["battery.low"] {
		t.Fatalf("5%%: %v", open)
	}
}

func TestGPSDebounce(t *testing.T) {
	tr, open := newRuleTracker(), map[string]bool{}
	t0 := time.Unix(0, 0)
	bad := &urpv1.RobotState{PositionValid: false}
	evalLoop(tr, open, bad, t0)
	evalLoop(tr, open, bad, t0.Add(2*time.Second))
	if open["gps.invalid"] {
		t.Fatal("raised before 3s debounce")
	}
	evalLoop(tr, open, bad, t0.Add(3*time.Second))
	if !open["gps.invalid"] {
		t.Fatal("not raised after 3s")
	}
	evalLoop(tr, open, &urpv1.RobotState{PositionValid: true}, t0.Add(4*time.Second))
	if open["gps.invalid"] {
		t.Fatal("not cleared on recovery")
	}
}

func TestUnavailableBatteryNeverAlerts(t *testing.T) {
	tr, open := newRuleTracker(), map[string]bool{}
	evalLoop(tr, open, &urpv1.RobotState{PositionValid: true, Battery: &urpv1.BatteryState{Percent: 0}}, time.Unix(0, 0))
	if open["battery.low"] || open["battery.critical"] {
		t.Fatal("unknown battery must not be treated as empty")
	}
}
