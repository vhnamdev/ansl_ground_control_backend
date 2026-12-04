package agent

import (
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"testing"
	"time"
)

func TestWebSelectedManualRequiresRCOffNotMissionSwitch(t *testing.T) {
	for _, tc := range []struct {
		name           string
		mode           urpv1.OperatingMode
		link           urpv1.RcLinkState
		fresh, allowed bool
	}{
		{"manual rc off", urpv1.OperatingMode_OPERATING_MODE_MANUAL, urpv1.RcLinkState_RC_LINK_STATE_OFF, true, true},
		{"manual rc on", urpv1.OperatingMode_OPERATING_MODE_MANUAL, urpv1.RcLinkState_RC_LINK_STATE_ON, true, false},
		{"manual rc unknown", urpv1.OperatingMode_OPERATING_MODE_MANUAL, 0, true, false},
		{"manual rc stale", urpv1.OperatingMode_OPERATING_MODE_MANUAL, urpv1.RcLinkState_RC_LINK_STATE_OFF, false, false},
		{"mission rc off", urpv1.OperatingMode_OPERATING_MODE_MISSION, urpv1.RcLinkState_RC_LINK_STATE_OFF, true, false},
		{"ai rc off", urpv1.OperatingMode_OPERATING_MODE_AI, urpv1.RcLinkState_RC_LINK_STATE_OFF, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := NewGuard(robot, 2*time.Second)
			grant(g, "L1", "op", time.Second, t0)
			c := caps()
			c.OperatingModePolicy = urpv1.OperatingModePolicy_OPERATING_MODE_POLICY_WEB_RC_EXCLUSIVE
			v := VehicleView{Mode: "MANUAL", Armed: true, Operating: tc.mode, Rc: &urpv1.RcState{LinkState: tc.link, LinkStateFresh: tc.fresh}}
			e := setpoint("L1", "op", 1, t0, .1)
			e.GetVelocity().InputSessionId = "3fd3e74b-86cc-4e65-8174-5c798e9888b9"
			e.GetVelocity().InputBegin = true
			e.GetVelocity().AuthorityEpoch = 1
			e.GetVelocity().InputSequence = 1
			e.GetVelocity().InputExpiresAtUnixNs = e.GetExpiresAtUnixNs()
			d := g.Check(e, t0.Add(time.Millisecond), c, v)
			if d.OK != tc.allowed {
				t.Fatalf("allowed=%v, got %+v", tc.allowed, d)
			}
		})
	}
}

func TestWebModeSelectionDoesNotRequireRC(t *testing.T) {
	for _, link := range []urpv1.RcLinkState{0, urpv1.RcLinkState_RC_LINK_STATE_OFF, urpv1.RcLinkState_RC_LINK_STATE_ON} {
		for _, mode := range []urpv1.OperatingMode{urpv1.OperatingMode_OPERATING_MODE_MANUAL, urpv1.OperatingMode_OPERATING_MODE_MISSION, urpv1.OperatingMode_OPERATING_MODE_AI} {
			g := NewGuard(robot, 2*time.Second)
			grant(g, "L1", "op", time.Second, t0)
			c := caps()
			c.OperatingModePolicy = urpv1.OperatingModePolicy_OPERATING_MODE_POLICY_WEB_RC_EXCLUSIVE
			c.Controls = append(c.Controls, &urpv1.ControlCapability{Kind: urpv1.CommandKind_COMMAND_KIND_SET_OPERATING_MODE})
			e := setpoint("L1", "op", 1, t0, 0)
			e.Command = &urpv1.CommandEnvelope_SetOperatingMode{SetOperatingMode: &urpv1.SetOperatingModeCommand{Mode: mode}}
			d := g.Check(e, t0, c, VehicleView{Mode: "MANUAL", Operating: urpv1.OperatingMode_OPERATING_MODE_MANUAL, Rc: &urpv1.RcState{LinkState: link}})
			if !d.OK {
				t.Fatalf("mode %v link %v refused: %+v", mode, link, d)
			}
		}
	}
}

func TestUnknownManualPolicyCannotGrantLegacyVelocity(t *testing.T) {
	g := NewGuard(robot, 2*time.Second)
	grant(g, "L1", "op", time.Second, t0)
	c := caps()
	c.OperatingModePolicy = 99
	if d := g.Check(setpoint("L1", "op", 1, t0, .1), t0, c, VehicleView{Mode: "MANUAL", Operating: 3}); d.OK {
		t.Fatal("unknown mode policy granted velocity")
	}
}
