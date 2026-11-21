package control

import (
	"math"
	"testing"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

var velCap = &urpv1.ControlCapability{
	Kind: urpv1.CommandKind_COMMAND_KIND_VELOCITY_SETPOINT, Frame: urpv1.Frame_FRAME_BODY_FLU,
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
