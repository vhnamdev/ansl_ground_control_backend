package control

import (
	"math"
	"strings"
	"testing"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

var velCap = &urpv1.ControlCapability{
	Kind: urpv1.CommandKind_COMMAND_KIND_VELOCITY_SETPOINT, SetpointTimeoutMs: 500, Frame: urpv1.Frame_FRAME_BODY_FLU,
	Limits: &urpv1.VelocityLimits{MaxLinearXMps: 2, MaxAngularZRadps: 1},
}

func sp(x, wz float64) *urpv1.VelocitySetpoint {
	return &urpv1.VelocitySetpoint{Frame: urpv1.Frame_FRAME_BODY_FLU, LinearMps: &urpv1.Vector3{X: x}, AngularRadps: &urpv1.Vector3{Z: wz}}
}

func TestCheckSetpoint(t *testing.T) {
	cases := []struct {
		name string
		sp   *urpv1.VelocitySetpoint
		cap  *urpv1.ControlCapability
		want urpv1.RejectReason
	}{
		{"ok", sp(1.9, -0.9), velCap, urpv1.RejectReason_REJECT_REASON_UNSPECIFIED},
		{"reverse ok", sp(-2, 0), velCap, urpv1.RejectReason_REJECT_REASON_UNSPECIFIED},
		{"too fast", sp(2.01, 0), velCap, urpv1.RejectReason_REJECT_REASON_OUT_OF_BOUNDS},
		{"yaw too fast", sp(0, 1.5), velCap, urpv1.RejectReason_REJECT_REASON_OUT_OF_BOUNDS},
		{"lateral on diff drive", &urpv1.VelocitySetpoint{Frame: urpv1.Frame_FRAME_BODY_FLU, LinearMps: &urpv1.Vector3{Y: 0.1}}, velCap, urpv1.RejectReason_REJECT_REASON_OUT_OF_BOUNDS},
		{"NaN", sp(math.NaN(), 0), velCap, urpv1.RejectReason_REJECT_REASON_INVALID},
		{"wrong frame", &urpv1.VelocitySetpoint{Frame: urpv1.Frame_FRAME_BODY_FRD}, velCap, urpv1.RejectReason_REJECT_REASON_INVALID},
		{"no capability", sp(1, 0), nil, urpv1.RejectReason_REJECT_REASON_NOT_SUPPORTED},
		{"missing", nil, velCap, urpv1.RejectReason_REJECT_REASON_INVALID},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := checkSetpoint(tc.sp, tc.cap)
			if got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}

func TestCommandFromRequest(t *testing.T) {
	env := &urpv1.CommandEnvelope{}
	kind, err := commandFromRequest(&apiv1.IssueCommandRequest{Command: &apiv1.IssueCommandRequest_Arm{Arm: &urpv1.ArmCommand{}}}, env)
	if err != nil || kind != urpv1.CommandKind_COMMAND_KIND_ARM || env.GetArm() == nil {
		t.Fatalf("arm: %v %v", kind, err)
	}
	if !hazardous[kind] {
		t.Fatal("ARM must require confirmation")
	}
	if hazardous[urpv1.CommandKind_COMMAND_KIND_STOP_MOTION] || hazardous[urpv1.CommandKind_COMMAND_KIND_HOLD] {
		t.Fatal("STOP/HOLD must never require confirmation")
	}
	bad := []*apiv1.IssueCommandRequest{
		{},
		{Command: &apiv1.IssueCommandRequest_SetMode{SetMode: &urpv1.SetModeCommand{}}},
		{Command: &apiv1.IssueCommandRequest_Takeoff{Takeoff: &urpv1.TakeoffCommand{AltitudeRelHomeM: 500}}},
		{Command: &apiv1.IssueCommandRequest_MissionStart{MissionStart: &urpv1.MissionStartCommand{MissionId: "x"}}},
	}
	for i, r := range bad {
		if _, err := commandFromRequest(r, &urpv1.CommandEnvelope{}); err == nil {
			t.Errorf("case %d accepted", i)
		}
	}
}

func TestStatusFromAck(t *testing.T) {
	m := map[urpv1.AckStatus]apiv1.CommandStatus{
		urpv1.AckStatus_ACK_STATUS_ACCEPTED: apiv1.CommandStatus_COMMAND_STATUS_ACCEPTED,
		urpv1.AckStatus_ACK_STATUS_APPLIED:  apiv1.CommandStatus_COMMAND_STATUS_APPLIED,
		urpv1.AckStatus_ACK_STATUS_REJECTED: apiv1.CommandStatus_COMMAND_STATUS_REJECTED,
		urpv1.AckStatus_ACK_STATUS_FAILED:   apiv1.CommandStatus_COMMAND_STATUS_FAILED,
		// An unknown/garbled ACK must never be reported as success.
		urpv1.AckStatus_ACK_STATUS_UNSPECIFIED: apiv1.CommandStatus_COMMAND_STATUS_REJECTED,
	}
	for in, want := range m {
		if got := statusFromAck(&urpv1.CommandAck{Status: in}); got != want {
			t.Errorf("%v -> %v, want %v", in, got, want)
		}
	}
}

func TestSetParameterPolicy(t *testing.T) {
	req := func(name string, v float64) *apiv1.IssueCommandRequest {
		return &apiv1.IssueCommandRequest{Command: &apiv1.IssueCommandRequest_SetParameter{
			SetParameter: &urpv1.SetParameterCommand{Name: name, Value: v}}}
	}
	env := &urpv1.CommandEnvelope{}
	kind, err := commandFromRequest(req("RO_SPEED_LIM", 1.2), env)
	if err != nil || kind != urpv1.CommandKind_COMMAND_KIND_SET_PARAMETER || env.GetSetParameter().GetValue() != 1.2 {
		t.Fatalf("kind %v err %v env %v", kind, err, env)
	}
	if !hazardous[kind] {
		t.Fatal("changing a tuning parameter must need confirmation")
	}
	for _, r := range []*apiv1.IssueCommandRequest{req("", 1), req("RO_SPEED_LIM", math.NaN()), req("RO_SPEED_LIM", math.Inf(1))} {
		if _, err := commandFromRequest(r, &urpv1.CommandEnvelope{}); err == nil {
			t.Errorf("accepted %v", r.GetSetParameter())
		}
	}
}

func TestInvalidCapabilityCannotEnableCommandOrSetpoint(t *testing.T) {
	r := &apiv1.Robot{Capabilities: &urpv1.CapabilitySet{Controls: []*urpv1.ControlCapability{{Kind: urpv1.CommandKind_COMMAND_KIND_ARM}, {Kind: urpv1.CommandKind_COMMAND_KIND_ARM}}}}
	if findCapability(r, urpv1.CommandKind_COMMAND_KIND_ARM) != nil {
		t.Fatal("duplicate declarations enabled ARM")
	}
	if reason, _ := checkSetpoint(sp(0, 0), &urpv1.ControlCapability{Kind: urpv1.CommandKind_COMMAND_KIND_VELOCITY_SETPOINT, Frame: urpv1.Frame_FRAME_BODY_FLU}); reason != urpv1.RejectReason_REJECT_REASON_NOT_SUPPORTED {
		t.Fatalf("missing limits accepted: %v", reason)
	}
	r.Capabilities = &urpv1.CapabilitySet{Controls: []*urpv1.ControlCapability{{Kind: urpv1.CommandKind(999)}}}
	if findCapability(r, urpv1.CommandKind_COMMAND_KIND_ARM) != nil {
		t.Fatal("unknown extension implied ARM support")
	}
}

func TestCommandModeMustBeDeclared(t *testing.T) {
	r := &apiv1.Robot{Capabilities: &urpv1.CapabilitySet{Controls: []*urpv1.ControlCapability{{Kind: urpv1.CommandKind_COMMAND_KIND_SET_MODE}}, Modes: []string{"HOLD", "AUTO"}}}
	e := &urpv1.CommandEnvelope{Command: &urpv1.CommandEnvelope_SetMode{SetMode: &urpv1.SetModeCommand{Mode: "UNDECLARED"}}}
	if err := checkCommandContract(r, urpv1.CommandKind_COMMAND_KIND_SET_MODE, e); err == nil {
		t.Fatal("undeclared mode accepted")
	}
	e.GetSetMode().Mode = "HOLD"
	if err := checkCommandContract(r, urpv1.CommandKind_COMMAND_KIND_SET_MODE, e); err != nil {
		t.Fatal(err)
	}
	r.Capabilities.Controls = nil
	if err := checkCommandContract(r, urpv1.CommandKind_COMMAND_KIND_SET_MODE, e); err == nil {
		t.Fatal("revoked capability accepted")
	}
}

func TestCompassCalibrationPolicy(t *testing.T) {
	env := &urpv1.CommandEnvelope{}
	kind, err := commandFromRequest(&apiv1.IssueCommandRequest{Command: &apiv1.IssueCommandRequest_CompassCalibration{
		CompassCalibration: &urpv1.CompassCalibrationCommand{Cancel: true}}}, env)
	if err != nil || kind != urpv1.CommandKind_COMMAND_KIND_COMPASS_CALIBRATION || !env.GetCompassCalibration().GetCancel() || !hazardous[kind] {
		t.Fatalf("kind %v err %v env %v hazardous %v", kind, err, env, hazardous[kind])
	}
}

func TestSetFrameAlignmentPolicy(t *testing.T) {
	for _, cmd := range []*urpv1.SetFrameAlignmentCommand{
		{XM: 1.5, YM: -2, YawRad: 0.5, ReferenceRobotId: "ugv-001", SlamSession: 42},
		{XM: -10000, YM: 10000, ReferenceRobotId: strings.Repeat("r", 128), SlamSession: 1},
		{Clear: true},
	} {
		env := &urpv1.CommandEnvelope{}
		kind, err := commandFromRequest(&apiv1.IssueCommandRequest{Command: &apiv1.IssueCommandRequest_SetFrameAlignment{SetFrameAlignment: cmd}}, env)
		if err != nil || kind != urpv1.CommandKind_COMMAND_KIND_SET_FRAME_ALIGNMENT || env.GetSetFrameAlignment() != cmd || !hazardous[kind] {
			t.Fatalf("kind %v err %v env %v hazardous %v", kind, err, env, hazardous[kind])
		}
	}
	for _, tc := range []struct {
		name   string
		change func(*urpv1.SetFrameAlignmentCommand)
	}{
		{"x NaN", func(c *urpv1.SetFrameAlignmentCommand) { c.XM = math.NaN() }},
		{"x +Inf", func(c *urpv1.SetFrameAlignmentCommand) { c.XM = math.Inf(1) }},
		{"x -Inf", func(c *urpv1.SetFrameAlignmentCommand) { c.XM = math.Inf(-1) }},
		{"y NaN", func(c *urpv1.SetFrameAlignmentCommand) { c.YM = math.NaN() }},
		{"y +Inf", func(c *urpv1.SetFrameAlignmentCommand) { c.YM = math.Inf(1) }},
		{"y -Inf", func(c *urpv1.SetFrameAlignmentCommand) { c.YM = math.Inf(-1) }},
		{"yaw NaN", func(c *urpv1.SetFrameAlignmentCommand) { c.YawRad = math.NaN() }},
		{"yaw +Inf", func(c *urpv1.SetFrameAlignmentCommand) { c.YawRad = math.Inf(1) }},
		{"yaw -Inf", func(c *urpv1.SetFrameAlignmentCommand) { c.YawRad = math.Inf(-1) }},
		{"x too large", func(c *urpv1.SetFrameAlignmentCommand) { c.XM = 10000.1 }},
		{"x too small", func(c *urpv1.SetFrameAlignmentCommand) { c.XM = -10000.1 }},
		{"y too large", func(c *urpv1.SetFrameAlignmentCommand) { c.YM = 10000.1 }},
		{"y too small", func(c *urpv1.SetFrameAlignmentCommand) { c.YM = -10000.1 }},
		{"missing reference", func(c *urpv1.SetFrameAlignmentCommand) { c.ReferenceRobotId = "" }},
		{"long reference", func(c *urpv1.SetFrameAlignmentCommand) { c.ReferenceRobotId = strings.Repeat("r", 129) }},
		{"zero session", func(c *urpv1.SetFrameAlignmentCommand) { c.SlamSession = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := &urpv1.SetFrameAlignmentCommand{ReferenceRobotId: "ugv-001", SlamSession: 42}
			tc.change(cmd)
			env := &urpv1.CommandEnvelope{}
			if _, err := commandFromRequest(&apiv1.IssueCommandRequest{Command: &apiv1.IssueCommandRequest_SetFrameAlignment{SetFrameAlignment: cmd}}, env); err == nil {
				t.Fatalf("accepted %v", cmd)
			}
			if env.GetCommand() != nil {
				t.Fatal("invalid command mapped onto envelope")
			}
		})
	}
}

func TestResetLocalMapPolicy(t *testing.T) {
	cmd := &urpv1.ResetLocalMapCommand{}
	env := &urpv1.CommandEnvelope{}
	kind, err := commandFromRequest(&apiv1.IssueCommandRequest{Command: &apiv1.IssueCommandRequest_ResetLocalMap{ResetLocalMap: cmd}}, env)
	if err != nil || kind != urpv1.CommandKind_COMMAND_KIND_RESET_LOCAL_MAP || env.GetResetLocalMap() != cmd || hazardous[kind] {
		t.Fatalf("kind %v err %v env %v hazardous %v", kind, err, env, hazardous[kind])
	}
	r := &apiv1.Robot{Capabilities: &urpv1.CapabilitySet{}}
	if err := checkCommandContract(r, kind, env); err == nil {
		t.Fatal("undeclared reset accepted")
	}
	r.Capabilities.Controls = []*urpv1.ControlCapability{{Kind: kind}}
	if err := checkCommandContract(r, kind, env); err != nil {
		t.Fatal(err)
	}
	env = &urpv1.CommandEnvelope{}
	if _, err := commandFromRequest(&apiv1.IssueCommandRequest{Command: &apiv1.IssueCommandRequest_ResetLocalMap{}}, env); err == nil || env.GetCommand() != nil {
		t.Fatal("nil reset payload accepted")
	}
}
