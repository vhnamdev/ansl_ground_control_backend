package agent

import (
	"testing"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

// These tests pin down the edge safety rules:
// no stale/replayed command is ever accepted, every command needs a live
// lease (except STOP), and bounds are enforced locally.

const robot = "ugv-001"

var t0 = time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)

func caps() *urpv1.CapabilitySet {
	return &urpv1.CapabilitySet{Controls: []*urpv1.ControlCapability{
		{Kind: urpv1.CommandKind_COMMAND_KIND_VELOCITY_SETPOINT, Frame: urpv1.Frame_FRAME_BODY_FLU, AllowedModes: []string{"MANUAL"},
			SetpointTimeoutMs: 500, Limits: &urpv1.VelocityLimits{MaxLinearXMps: 2, MaxAngularZRadps: 1.5}},
		{Kind: urpv1.CommandKind_COMMAND_KIND_HOLD},
		{Kind: urpv1.CommandKind_COMMAND_KIND_ARM},
	}}
}

func grant(g *Guard, id, op string, ttl time.Duration, now time.Time) bool {
	return g.OnLease(&urpv1.ControlLease{LeaseId: id, RobotId: robot, OperatorId: op, TtlMs: uint32(ttl.Milliseconds()),
		ExpiresAtUnixNs: now.Add(ttl).UnixNano(), Action: urpv1.LeaseAction_LEASE_ACTION_GRANT}, now)
}

func setpoint(lease, op string, seq uint64, issued time.Time, x float64) *urpv1.CommandEnvelope {
	return &urpv1.CommandEnvelope{
		CommandId: "c", RobotId: robot, OperatorId: op, LeaseId: lease, Sequence: seq,
		IssuedAtUnixNs: issued.UnixNano(), ExpiresAtUnixNs: issued.Add(300 * time.Millisecond).UnixNano(), TtlMs: 300,
		Command: &urpv1.CommandEnvelope_Velocity{Velocity: &urpv1.VelocitySetpoint{Frame: urpv1.Frame_FRAME_BODY_FLU, LinearMps: &urpv1.Vector3{X: x}, AngularRadps: &urpv1.Vector3{}}},
	}
}

var manual = VehicleView{Mode: "MANUAL"}

func TestGuardAcceptsValidSetpoint(t *testing.T) {
	g := NewGuard(robot, 2*time.Second)
	grant(g, "L1", "op", 10*time.Second, t0)
	d := g.Check(setpoint("L1", "op", 1, t0, 1), t0.Add(20*time.Millisecond), caps(), manual)
	if !d.OK {
		t.Fatalf("expected OK, got %v %s", d.Reason, d.Message)
	}
	if d.ValidFor != 280*time.Millisecond {
		t.Fatalf("ValidFor = %v, want remaining absolute expiry = 280ms", d.ValidFor)
	}
}

func TestGuardRejections(t *testing.T) {
	now := t0.Add(10 * time.Millisecond)
	cases := []struct {
		name  string
		setup func(g *Guard)
		env   *urpv1.CommandEnvelope
		view  VehicleView
		want  urpv1.RejectReason
	}{
		{"no lease", func(*Guard) {}, setpoint("L1", "op", 1, t0, 1), manual, urpv1.RejectReason_REJECT_REASON_NO_LEASE},
		{"wrong lease", func(g *Guard) { grant(g, "L1", "op", 10*time.Second, t0) }, setpoint("L2", "op", 1, t0, 1), manual, urpv1.RejectReason_REJECT_REASON_LEASE_MISMATCH},
		{"wrong operator", func(g *Guard) { grant(g, "L1", "op", 10*time.Second, t0) }, setpoint("L1", "mallory", 1, t0, 1), manual, urpv1.RejectReason_REJECT_REASON_LEASE_MISMATCH},
		{"expired envelope", func(g *Guard) { grant(g, "L1", "op", 10*time.Second, t0) }, setpoint("L1", "op", 1, t0.Add(-time.Second), 1), manual, urpv1.RejectReason_REJECT_REASON_EXPIRED},
		{"issued in the future (skew)", func(g *Guard) { grant(g, "L1", "op", 10*time.Second, t0) }, setpoint("L1", "op", 1, t0.Add(5*time.Second), 1), manual, urpv1.RejectReason_REJECT_REASON_EXPIRED},
		{"out of bounds", func(g *Guard) { grant(g, "L1", "op", 10*time.Second, t0) }, setpoint("L1", "op", 1, t0, 2.5), manual, urpv1.RejectReason_REJECT_REASON_OUT_OF_BOUNDS},
		{"wrong mode", func(g *Guard) { grant(g, "L1", "op", 10*time.Second, t0) }, setpoint("L1", "op", 1, t0, 1), VehicleView{Mode: "AUTO"}, urpv1.RejectReason_REJECT_REASON_MODE_MISMATCH},
		{"estop", func(g *Guard) { grant(g, "L1", "op", 10*time.Second, t0) }, setpoint("L1", "op", 1, t0, 1), VehicleView{Mode: "MANUAL", Estop: true}, urpv1.RejectReason_REJECT_REASON_ESTOP_ENGAGED},
		{"other robot", func(g *Guard) { grant(g, "L1", "op", 10*time.Second, t0) }, func() *urpv1.CommandEnvelope {
			e := setpoint("L1", "op", 1, t0, 1)
			e.RobotId = "ugv-002"
			return e
		}(), manual, urpv1.RejectReason_REJECT_REASON_INVALID},
		{"unsupported kind", func(g *Guard) { grant(g, "L1", "op", 10*time.Second, t0) }, &urpv1.CommandEnvelope{
			RobotId: robot, LeaseId: "L1", OperatorId: "op", Sequence: 1, IssuedAtUnixNs: t0.UnixNano(), ExpiresAtUnixNs: t0.Add(time.Second).UnixNano(),
			Command: &urpv1.CommandEnvelope_Takeoff{Takeoff: &urpv1.TakeoffCommand{AltitudeRelHomeM: 5}},
		}, manual, urpv1.RejectReason_REJECT_REASON_NOT_SUPPORTED},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := NewGuard(robot, 2*time.Second)
			tc.setup(g)
			d := g.Check(tc.env, now, caps(), tc.view)
			if d.OK || d.Reason != tc.want {
				t.Fatalf("got ok=%v reason=%v (%s), want %v", d.OK, d.Reason, d.Message, tc.want)
			}
		})
	}
}

func TestGuardRejectsReplayAndReorder(t *testing.T) {
	g := NewGuard(robot, 2*time.Second)
	grant(g, "L1", "op", 10*time.Second, t0)
	if d := g.Check(setpoint("L1", "op", 5, t0, 1), t0, caps(), manual); !d.OK {
		t.Fatal(d.Message)
	}
	for _, seq := range []uint64{5, 4, 1} {
		if d := g.Check(setpoint("L1", "op", seq, t0, 1), t0, caps(), manual); d.OK || d.Reason != urpv1.RejectReason_REJECT_REASON_STALE_SEQUENCE {
			t.Fatalf("seq %d: expected STALE_SEQUENCE, got %v", seq, d.Reason)
		}
	}
	// A rejected command must not consume the sequence number.
	g.Check(setpoint("L1", "op", 9, t0, 99), t0, caps(), manual) // out of bounds
	if d := g.Check(setpoint("L1", "op", 6, t0, 1), t0, caps(), manual); !d.OK {
		t.Fatalf("seq 6 after a rejected seq 9 should pass: %s", d.Message)
	}
}

func TestGuardLeaseExpiresOnMonotonicClock(t *testing.T) {
	g := NewGuard(robot, 2*time.Second)
	grant(g, "L1", "op", 3*time.Second, t0)
	late := t0.Add(3*time.Second + time.Millisecond)
	if d := g.Check(setpoint("L1", "op", 1, late, 1), late, caps(), manual); d.Reason != urpv1.RejectReason_REJECT_REASON_NO_LEASE {
		t.Fatalf("expected NO_LEASE after ttl, got %v", d.Reason)
	}
	if !g.Expire(late) && g.lease != nil {
		t.Fatal("Expire should drop the lease")
	}
}

func TestGuardLeaseRevokeAndSupersede(t *testing.T) {
	g := NewGuard(robot, 2*time.Second)
	grant(g, "L1", "op", 10*time.Second, t0)
	if lost := g.OnLease(&urpv1.ControlLease{LeaseId: "L1", RobotId: robot, Action: urpv1.LeaseAction_LEASE_ACTION_REVOKE}, t0); !lost {
		t.Fatal("revoking a live lease must report lost")
	}
	if d := g.Check(setpoint("L1", "op", 1, t0, 1), t0, caps(), manual); d.Reason != urpv1.RejectReason_REJECT_REASON_NO_LEASE {
		t.Fatalf("got %v", d.Reason)
	}
	grant(g, "L1", "op", 10*time.Second, t0)
	g.Check(setpoint("L1", "op", 7, t0, 1), t0, caps(), manual)
	if lost := grant(g, "L2", "op2", 10*time.Second, t0); !lost {
		t.Fatal("a different lease superseding a live one must report lost")
	}
	// Sequence resets for the new lease.
	if d := g.Check(setpoint("L2", "op2", 1, t0, 1), t0, caps(), manual); !d.OK {
		t.Fatalf("new lease seq 1: %s", d.Message)
	}
}

func TestGuardIgnoresLateGrant(t *testing.T) {
	g := NewGuard(robot, 2*time.Second)
	old := t0.Add(-time.Minute)
	g.OnLease(&urpv1.ControlLease{LeaseId: "L1", RobotId: robot, OperatorId: "op", TtlMs: 10000,
		ExpiresAtUnixNs: old.Add(10 * time.Second).UnixNano(), Action: urpv1.LeaseAction_LEASE_ACTION_GRANT}, t0)
	if _, ok := g.Lease(t0); ok {
		t.Fatal("a grant already expired by the server clock must be ignored")
	}
}

func TestGuardStopNeedsNoLease(t *testing.T) {
	g := NewGuard(robot, 2*time.Second)
	stop := &urpv1.CommandEnvelope{RobotId: robot, IssuedAtUnixNs: t0.UnixNano(), ExpiresAtUnixNs: t0.Add(time.Second).UnixNano(),
		Command: &urpv1.CommandEnvelope_StopMotion{StopMotion: &urpv1.StopMotionCommand{}}}
	if d := g.Check(stop, t0, caps(), VehicleView{Mode: "AUTO", Estop: true}); !d.OK {
		t.Fatalf("STOP must always pass: %s", d.Message)
	}
	// ...but never an expired STOP either (it would be a replay).
	if d := g.Check(stop, t0.Add(2*time.Second), caps(), manual); d.OK {
		t.Fatal("expired STOP must be rejected")
	}
}

func TestOutbox(t *testing.T) {
	o := newOutbox(2)
	o.add("a", []byte("1"))
	o.add("b", []byte("2"))
	o.add("c", []byte("3")) // evicts a
	o.ack("b")
	var sent []string
	o.flush(func(id string, _ []byte) { sent = append(sent, id) })
	if len(sent) != 1 || sent[0] != "c" {
		t.Fatalf("flush sent %v, want [c]", sent)
	}
}

func modeCaps() *urpv1.CapabilitySet {
	c := caps()
	c.Controls = append(c.Controls,
		&urpv1.ControlCapability{Kind: urpv1.CommandKind_COMMAND_KIND_MISSION_START},
		&urpv1.ControlCapability{Kind: urpv1.CommandKind_COMMAND_KIND_SET_OPERATING_MODE})
	return c
}

// While the RC switches select MANUAL, nothing remote may take the vehicle:
// web-selected MISSION/AI and MISSION_START are refused. STOP still works.
func TestAgentRefusesMissionWhileManual(t *testing.T) {
	g := NewGuard(robot, 2*time.Second)
	grant(g, "L1", "op", 10*time.Second, t0)
	rc := VehicleView{Mode: "MANUAL", Operating: urpv1.OperatingMode_OPERATING_MODE_MANUAL}
	env := func(seq uint64, cmd any) *urpv1.CommandEnvelope {
		e := &urpv1.CommandEnvelope{CommandId: "c", RobotId: robot, LeaseId: "L1", OperatorId: "op", Sequence: seq,
			IssuedAtUnixNs: t0.UnixNano(), ExpiresAtUnixNs: t0.Add(time.Second).UnixNano()}
		switch c := cmd.(type) {
		case *urpv1.SetOperatingModeCommand:
			e.Command = &urpv1.CommandEnvelope_SetOperatingMode{SetOperatingMode: c}
		case *urpv1.MissionStartCommand:
			e.Command = &urpv1.CommandEnvelope_MissionStart{MissionStart: c}
		case *urpv1.StopMotionCommand:
			e.Command = &urpv1.CommandEnvelope_StopMotion{StopMotion: c}
		}
		return e
	}
	for i, cmd := range []any{
		&urpv1.SetOperatingModeCommand{Mode: urpv1.OperatingMode_OPERATING_MODE_MISSION},
		&urpv1.SetOperatingModeCommand{Mode: urpv1.OperatingMode_OPERATING_MODE_AI},
		&urpv1.MissionStartCommand{MissionId: "m"},
	} {
		d := g.Check(env(uint64(i+1), cmd), t0, modeCaps(), rc)
		if d.OK || d.Reason != urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED || d.Message != "RC manual mode is active" {
			t.Errorf("%T while MANUAL: %+v", cmd, d)
		}
	}
	if d := g.Check(env(10, &urpv1.StopMotionCommand{}), t0, modeCaps(), rc); !d.OK {
		t.Errorf("STOP while MANUAL: %+v", d)
	}
	// Selecting IDLE is always allowed (it only gives control back).
	if d := g.Check(env(11, &urpv1.SetOperatingModeCommand{Mode: urpv1.OperatingMode_OPERATING_MODE_IDLE}), t0, modeCaps(), rc); !d.OK {
		t.Errorf("IDLE while MANUAL: %+v", d)
	}
	// Not manual: mission start needs Mission mode selected first.
	idle := VehicleView{Mode: "HOLD", Operating: urpv1.OperatingMode_OPERATING_MODE_IDLE}
	if d := g.Check(env(12, &urpv1.MissionStartCommand{MissionId: "m"}), t0, modeCaps(), idle); d.OK || d.Message != "select Mission mode first" {
		t.Errorf("mission start when idle: %+v", d)
	}
	mission := VehicleView{Mode: "HOLD", Operating: urpv1.OperatingMode_OPERATING_MODE_MISSION}
	if d := g.Check(env(13, &urpv1.MissionStartCommand{MissionId: "m"}), t0, modeCaps(), mission); !d.OK {
		t.Errorf("mission start in Mission mode: %+v", d)
	}
}

// Tuning parameters change only while disarmed (before a mission, never
// while the vehicle can move).
func TestGuardSetParameterOnlyWhileDisarmed(t *testing.T) {
	g := NewGuard(robot, 2*time.Second)
	grant(g, "L1", "op", 10*time.Second, t0)
	c := caps()
	c.Controls = append(c.Controls, &urpv1.ControlCapability{Kind: urpv1.CommandKind_COMMAND_KIND_SET_PARAMETER})
	env := func(seq uint64) *urpv1.CommandEnvelope {
		return &urpv1.CommandEnvelope{CommandId: "c", RobotId: robot, LeaseId: "L1", OperatorId: "op", Sequence: seq,
			IssuedAtUnixNs: t0.UnixNano(), ExpiresAtUnixNs: t0.Add(time.Second).UnixNano(),
			Command: &urpv1.CommandEnvelope_SetParameter{SetParameter: &urpv1.SetParameterCommand{Name: "RO_SPEED_LIM", Value: 1}}}
	}
	armed := VehicleView{Mode: "HOLD", Armed: true}
	if d := g.Check(env(1), t0, c, armed); d.OK || d.Reason != urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED ||
		d.Message != "disarm the vehicle before changing parameters" {
		t.Fatalf("set parameter while armed: %+v", d)
	}
	if d := g.Check(env(2), t0, c, VehicleView{Mode: "HOLD"}); !d.OK || d.Kind != urpv1.CommandKind_COMMAND_KIND_SET_PARAMETER {
		t.Fatalf("set parameter while disarmed: %+v", d)
	}
}

func calEnv(seq uint64, now time.Time, body any) *urpv1.CommandEnvelope {
	e := &urpv1.CommandEnvelope{CommandId: "c", RobotId: robot, LeaseId: "L1", OperatorId: "op", Sequence: seq,
		IssuedAtUnixNs: now.UnixNano(), ExpiresAtUnixNs: now.Add(time.Second).UnixNano()}
	switch b := body.(type) {
	case *urpv1.CompassCalibrationCommand:
		e.Command = &urpv1.CommandEnvelope_CompassCalibration{CompassCalibration: b}
	case *urpv1.ArmCommand:
		e.Command = &urpv1.CommandEnvelope_Arm{Arm: b}
	case *urpv1.DisarmCommand:
		e.Command = &urpv1.CommandEnvelope_Disarm{Disarm: b}
	case *urpv1.MissionStartCommand:
		e.Command = &urpv1.CommandEnvelope_MissionStart{MissionStart: b}
	case *urpv1.StopMotionCommand:
		e.Command = &urpv1.CommandEnvelope_StopMotion{StopMotion: b}
	}
	return e
}

func calCaps() *urpv1.CapabilitySet {
	c := caps()
	for _, k := range []urpv1.CommandKind{urpv1.CommandKind_COMMAND_KIND_COMPASS_CALIBRATION, urpv1.CommandKind_COMMAND_KIND_MISSION_START, urpv1.CommandKind_COMMAND_KIND_DISARM} {
		c.Controls = append(c.Controls, &urpv1.ControlCapability{Kind: k})
	}
	return c
}

func TestGuardCompassCalibrationPreconditions(t *testing.T) {
	idle := VehicleView{Mode: "HOLD", Operating: urpv1.OperatingMode_OPERATING_MODE_IDLE}
	start := &urpv1.CompassCalibrationCommand{}
	g := NewGuard(robot, 2*time.Second)
	if d := g.Check(calEnv(1, t0, start), t0, calCaps(), idle); d.OK || d.Reason != urpv1.RejectReason_REJECT_REASON_NO_LEASE {
		t.Fatalf("without lease: %+v", d)
	}
	grant(g, "L1", "op", 10*time.Second, t0)
	if d := g.Check(calEnv(1, t0, start), t0, calCaps(), VehicleView{Mode: "HOLD", Armed: true}); d.OK || d.Reason != urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED {
		t.Fatalf("armed: %+v", d)
	}
	for _, v := range []VehicleView{
		{Mode: "AUTO", Operating: urpv1.OperatingMode_OPERATING_MODE_IDLE},
		{Mode: "HOLD", Operating: urpv1.OperatingMode_OPERATING_MODE_MISSION},
		{Mode: "HOLD", Operating: urpv1.OperatingMode_OPERATING_MODE_MANUAL},
	} {
		if d := g.Check(calEnv(1, t0, start), t0, calCaps(), v); d.OK {
			t.Fatalf("accepted in %+v", v)
		}
	}
	if d := g.Check(calEnv(1, t0, start), t0, caps(), idle); d.OK || d.Reason != urpv1.RejectReason_REJECT_REASON_NOT_SUPPORTED {
		t.Fatalf("without capability: %+v", d)
	}
	if g.Calibrating(t0) {
		t.Fatal("a rejected start must not set calibrating")
	}
	if d := g.Check(calEnv(1, t0, start), t0, calCaps(), idle); !d.OK {
		t.Fatalf("valid start: %+v", d)
	}
}

func TestGuardBlocksArmAndMissionWhileCalibrating(t *testing.T) {
	idle := VehicleView{Mode: "HOLD", Operating: urpv1.OperatingMode_OPERATING_MODE_IDLE}
	mission := VehicleView{Mode: "HOLD", Operating: urpv1.OperatingMode_OPERATING_MODE_MISSION}
	g := NewGuard(robot, 2*time.Second)
	grant(g, "L1", "op", 10*time.Minute, t0)
	if d := g.Check(calEnv(1, t0, &urpv1.CompassCalibrationCommand{}), t0, calCaps(), idle); !d.OK {
		t.Fatal(d.Message)
	}
	at := t0.Add(time.Second)
	arm := func(seq uint64, now time.Time) Decision {
		return g.Check(calEnv(seq, now, &urpv1.ArmCommand{}), now, calCaps(), idle)
	}
	ms := func(seq uint64, now time.Time) Decision {
		return g.Check(calEnv(seq, now, &urpv1.MissionStartCommand{MissionId: "m", Version: 1, Checksum: "x"}), now, calCaps(), mission)
	}
	for _, d := range []Decision{arm(2, at), ms(3, at)} {
		if d.OK || d.Message != "compass calibration in progress" {
			t.Fatalf("not blocked: %+v", d)
		}
	}
	// DISARM and STOP stay available.
	if d := g.Check(calEnv(4, at, &urpv1.DisarmCommand{}), at, calCaps(), idle); !d.OK {
		t.Fatalf("disarm blocked: %+v", d)
	}
	if d := g.Check(calEnv(0, at, &urpv1.StopMotionCommand{}), at, calCaps(), idle); !d.OK {
		t.Fatalf("stop blocked: %+v", d)
	}
	// Done/failed/cancelled event clears it.
	g.EndCalibration()
	if d := arm(5, at); !d.OK {
		t.Fatalf("arm after end: %+v", d)
	}
	// Timeout clears it too.
	g2 := NewGuard(robot, time.Hour)
	grant(g2, "L1", "op", 10*time.Minute, t0)
	g2.Check(calEnv(1, t0, &urpv1.CompassCalibrationCommand{}), t0, calCaps(), idle)
	late := t0.Add(CalibrationTimeout - time.Second)
	if d := g2.Check(calEnv(2, late, &urpv1.ArmCommand{}), late, calCaps(), idle); d.OK {
		t.Fatal("arm accepted before timeout")
	}
	late = t0.Add(CalibrationTimeout + time.Second)
	if d := g2.Check(calEnv(3, late, &urpv1.ArmCommand{}), late, calCaps(), idle); !d.OK {
		t.Fatalf("arm after timeout: %+v", d)
	}
}

func TestGuardFrameAlignmentOnlyWhileDisarmed(t *testing.T) {
	g := NewGuard(robot, 2*time.Second)
	grant(g, "L1", "op", 10*time.Second, t0)
	c := caps()
	c.Controls = append(c.Controls, &urpv1.ControlCapability{Kind: urpv1.CommandKind_COMMAND_KIND_SET_FRAME_ALIGNMENT})
	env := func(seq uint64) *urpv1.CommandEnvelope {
		return &urpv1.CommandEnvelope{CommandId: "c", RobotId: robot, LeaseId: "L1", OperatorId: "op", Sequence: seq,
			IssuedAtUnixNs: t0.UnixNano(), ExpiresAtUnixNs: t0.Add(time.Second).UnixNano(),
			Command: &urpv1.CommandEnvelope_SetFrameAlignment{SetFrameAlignment: &urpv1.SetFrameAlignmentCommand{Clear: true}}}
	}
	if d := g.Check(env(1), t0, c, VehicleView{Mode: "HOLD", Armed: true}); d.OK || d.Reason != urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED {
		t.Fatalf("frame alignment while armed: %+v", d)
	}
	if d := g.Check(env(2), t0, c, VehicleView{Mode: "HOLD"}); !d.OK || d.Kind != urpv1.CommandKind_COMMAND_KIND_SET_FRAME_ALIGNMENT {
		t.Fatalf("frame alignment while disarmed: %+v", d)
	}
}
