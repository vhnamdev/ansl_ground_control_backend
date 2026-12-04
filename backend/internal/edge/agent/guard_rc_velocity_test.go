package agent

import (
	"testing"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

// Pure guard regression: no adapter, NATS or real robot is initialized.
func TestRCManualRejectsRemoteVelocity(t *testing.T) {
	for _, speed := range []float64{-1, 0, 1} {
		g := NewGuard(robot, 2*time.Second)
		grant(g, "L1", "op", 10*time.Second, t0)
		rc := VehicleView{Mode: "MANUAL", Operating: urpv1.OperatingMode_OPERATING_MODE_MANUAL}
		d := g.Check(setpoint("L1", "op", 1, t0, speed), t0.Add(20*time.Millisecond), caps(), rc)
		if d.OK || d.Reason != urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED {
			t.Errorf("RC must override velocity %v, got OK=%v reason=%v message=%q", speed, d.OK, d.Reason, d.Message)
		}
	}
}

func TestRCVelocityRejectionPreservesRemoteRecoveryAndStop(t *testing.T) {
	g := NewGuard(robot, 2*time.Second)
	grant(g, "L1", "op", 10*time.Second, t0)
	env := setpoint("L1", "op", 1, t0, 0.5)
	rc := VehicleView{Mode: "MANUAL", Operating: urpv1.OperatingMode_OPERATING_MODE_MANUAL}
	if d := g.Check(env, t0.Add(20*time.Millisecond), caps(), rc); d.OK {
		t.Fatal("velocity accepted during RC manual")
	}
	// A rejected packet must not consume sequence or revoke an otherwise valid lease.
	remote := VehicleView{Mode: "MANUAL", Operating: urpv1.OperatingMode_OPERATING_MODE_IDLE}
	if d := g.Check(env, t0.Add(30*time.Millisecond), caps(), remote); !d.OK {
		t.Fatalf("valid remote recovery refused: %+v", d)
	}
	stop := setpoint("wrong-lease", "other", 0, t0, 0)
	stop.Command = &urpv1.CommandEnvelope_StopMotion{StopMotion: &urpv1.StopMotionCommand{}}
	if d := g.Check(stop, t0.Add(40*time.Millisecond), caps(), rc); !d.OK {
		t.Fatalf("network STOP must still be allowed under RC: %+v", d)
	}
}

func TestVelocityCannotOutliveLease(t *testing.T) {
	g := NewGuard(robot, 2*time.Second)
	grant(g, "L1", "op", 50*time.Millisecond, t0)
	d := g.Check(setpoint("L1", "op", 1, t0, .1), t0.Add(20*time.Millisecond), caps(), manual)
	if !d.OK || d.ValidFor != 30*time.Millisecond {
		t.Fatalf("velocity exceeded lease lifetime: %+v", d)
	}
}

func TestGuardRejectsReverseAndPivotIndependentlyOfBackend(t *testing.T) {
	for _, tc := range []struct {
		x, yaw float64
		valid  bool
	}{{-.1, 0, false}, {0, .1, false}, {.1, .2, false}, {.1, .1, true}} {
		g := NewGuard(robot, 2*time.Second)
		grant(g, "L1", "op", 10*time.Second, t0)
		c := caps()
		c.Controls[0].Limits.ForwardOnly = true
		c.Controls[0].Limits.MinTurnRadiusM = .86
		e := setpoint("L1", "op", 1, t0, tc.x)
		e.GetVelocity().AngularRadps.Z = tc.yaw
		d := g.Check(e, t0.Add(20*time.Millisecond), c, manual)
		if d.OK != tc.valid {
			t.Fatalf("x=%v yaw=%v: %+v", tc.x, tc.yaw, d)
		}
	}
}

func TestVelocityKeepsAbsoluteEnvelopeExpiry(t *testing.T) {
	for _, delay := range []time.Duration{240 * time.Millisecond, 250 * time.Millisecond, 251 * time.Millisecond} {
		g := NewGuard(robot, 2*time.Second)
		grant(g, "L1", "op", 10*time.Second, t0)
		e := setpoint("L1", "op", 1, t0, .1)
		e.TtlMs = 250
		e.ExpiresAtUnixNs = t0.Add(250 * time.Millisecond).UnixNano()
		d := g.Check(e, t0.Add(delay), caps(), manual)
		if delay < 250*time.Millisecond {
			if !d.OK || d.ValidFor != 10*time.Millisecond {
				t.Fatalf("renewed delayed input: %+v", d)
			}
		} else if d.OK || d.Reason != urpv1.RejectReason_REJECT_REASON_EXPIRED {
			t.Fatalf("accepted expired input: %+v", d)
		}
	}
}
