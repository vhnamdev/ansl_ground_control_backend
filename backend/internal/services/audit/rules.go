// Alert rules evaluated on robot state (battery, GPS, link, watchdog...).

package audit

import (
	"fmt"
	"time"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

// A stateRule raises an alert when its condition has held for raiseAfter and
// clears it when the (hysteresis-aware) clear condition holds. Pure logic;
// persistence is done by the engine.
type stateRule struct {
	code       string
	severity   urpv1.Severity
	raiseAfter time.Duration
	// firing reports whether the condition holds. `active` lets rules apply
	// hysteresis (e.g. raise below 25 %, clear above 30 %).
	firing func(st *urpv1.RobotState, active bool) (bool, string)
}

var stateRules = []stateRule{
	{
		code: "battery.low", severity: urpv1.Severity_SEVERITY_WARNING,
		firing: func(st *urpv1.RobotState, active bool) (bool, string) {
			b := st.GetBattery()
			if b.GetAvailability() != urpv1.Availability_AVAILABILITY_AVAILABLE {
				return false, ""
			}
			threshold := 25.0
			if active {
				threshold = 30
			}
			return b.GetPercent() < threshold, fmt.Sprintf("battery at %.0f%%", b.GetPercent())
		},
	},
	{
		code: "battery.critical", severity: urpv1.Severity_SEVERITY_CRITICAL,
		firing: func(st *urpv1.RobotState, active bool) (bool, string) {
			b := st.GetBattery()
			if b.GetAvailability() != urpv1.Availability_AVAILABILITY_AVAILABLE {
				return false, ""
			}
			threshold := 10.0
			if active {
				threshold = 15
			}
			return b.GetPercent() < threshold, fmt.Sprintf("battery critical at %.0f%%", b.GetPercent())
		},
	},
	{
		code: "gps.invalid", severity: urpv1.Severity_SEVERITY_ERROR, raiseAfter: 3 * time.Second,
		firing: func(st *urpv1.RobotState, _ bool) (bool, string) {
			return !st.GetPositionValid(), "no valid position fix"
		},
	},
	{
		code: "control.watchdog_tripped", severity: urpv1.Severity_SEVERITY_WARNING,
		firing: func(st *urpv1.RobotState, _ bool) (bool, string) {
			return st.GetControl().GetWatchdogTripped(), "edge watchdog stopped the vehicle (setpoints stopped arriving)"
		},
	},
	{
		code: "safety.estop", severity: urpv1.Severity_SEVERITY_CRITICAL,
		firing: func(st *urpv1.RobotState, _ bool) (bool, string) {
			return st.GetControl().GetEstopEngaged(), "emergency stop engaged"
		},
	},
}

// connectivityAlert returns the alert code/severity for a connectivity state.
func connectivityAlert(c apiv1.Connectivity) (code string, sev urpv1.Severity, msg string) {
	switch c {
	case apiv1.Connectivity_CONNECTIVITY_STALE:
		return "link.stale", urpv1.Severity_SEVERITY_WARNING, "heartbeat late"
	case apiv1.Connectivity_CONNECTIVITY_OFFLINE:
		return "link.offline", urpv1.Severity_SEVERITY_ERROR, "robot offline"
	}
	return "", 0, ""
}

// ruleTracker remembers since when each (robot, rule) condition has held.
type ruleTracker struct {
	since map[string]time.Time
}

func newRuleTracker() *ruleTracker { return &ruleTracker{since: map[string]time.Time{}} }

type ruleDecision struct {
	code     string
	severity urpv1.Severity
	message  string
	raise    bool // false = clear
}

// evaluate applies every state rule. isActive reports whether an alert for
// the code is currently open. Only transitions are returned.
func (t *ruleTracker) evaluate(robotID string, st *urpv1.RobotState, now time.Time, isActive func(code string) bool) []ruleDecision {
	var out []ruleDecision
	for _, r := range stateRules {
		key := robotID + "/" + r.code
		active := isActive(r.code)
		firing, msg := r.firing(st, active)
		switch {
		case firing && !active:
			first, ok := t.since[key]
			if !ok {
				t.since[key] = now
				first = now
			}
			if now.Sub(first) >= r.raiseAfter {
				out = append(out, ruleDecision{code: r.code, severity: r.severity, message: msg, raise: true})
			}
		case !firing:
			delete(t.since, key)
			if active {
				out = append(out, ruleDecision{code: r.code, raise: false})
			}
		}
	}
	return out
}
