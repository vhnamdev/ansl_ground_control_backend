package control

import (
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"testing"
)

func TestForwardRollingVelocityEnvelope(t *testing.T) {
	c := &urpv1.ControlCapability{Kind: urpv1.CommandKind_COMMAND_KIND_VELOCITY_SETPOINT, Frame: urpv1.Frame_FRAME_BODY_FLU, SetpointTimeoutMs: 250, Limits: &urpv1.VelocityLimits{MaxLinearXMps: .25, MaxAngularZRadps: .3, ForwardOnly: true, MinTurnRadiusM: .86}}
	for _, tc := range []struct {
		x, yaw float64
		valid  bool
	}{{.2, .1, true}, {.25, 0, true}, {0, 0, true}, {-.1, 0, false}, {0, .1, false}, {.1, .2, false}} {
		_, err := checkSetpoint(&urpv1.VelocitySetpoint{Frame: c.Frame, LinearMps: &urpv1.Vector3{X: tc.x}, AngularRadps: &urpv1.Vector3{Z: tc.yaw}}, c)
		if (err == nil) != tc.valid {
			t.Errorf("x=%v yaw=%v valid=%v got %v", tc.x, tc.yaw, tc.valid, err)
		}
	}
}
