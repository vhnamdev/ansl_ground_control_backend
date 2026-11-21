//go:build integration

package integration

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

// Operating modes (spec §8): MISSION / AI are chosen on the web, MANUAL only
// on the RC transmitter; a mission starts only in MISSION mode.
func TestOperatingModeFlow(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	m1 := e.as("member1")
	const robot = "usv-001"
	waitOnline(t, m1, robot)
	eventually(t, 10*time.Second, "capability advertised", func() bool {
		r, err := m1.fleet.GetRobot(ctx, connect.NewRequest(&apiv1.GetRobotRequest{RobotId: robot}))
		if err != nil {
			return false
		}
		for _, c := range r.Msg.GetRobot().GetCapabilities().GetControls() {
			if c.GetKind() == urpv1.CommandKind_COMMAND_KIND_SET_OPERATING_MODE {
				return true
			}
		}
		return false
	})
	l, err := m1.control.AcquireLease(ctx, connect.NewRequest(&apiv1.AcquireLeaseRequest{RobotId: robot, TtlS: 30}))
	if err != nil {
		t.Fatal(err)
	}
	lease := l.Msg.GetLease().GetLeaseId()
	defer func() {
		_, _ = m1.control.ReleaseLease(ctx, connect.NewRequest(&apiv1.ReleaseLeaseRequest{LeaseId: lease}))
	}()
	setMode := func(mode urpv1.OperatingMode, confirmed bool) (*apiv1.CommandRecord, error) {
		r, err := m1.control.IssueCommand(ctx, connect.NewRequest(&apiv1.IssueCommandRequest{RobotId: robot, LeaseId: lease, Confirmed: confirmed,
			Command: &apiv1.IssueCommandRequest_SetOperatingMode{SetOperatingMode: &urpv1.SetOperatingModeCommand{Mode: mode}}}))
		if err != nil {
			return nil, err
		}
		return r.Msg.GetCommand(), nil
	}
	operating := func() urpv1.OperatingMode {
		return latest(t, m1, robot).GetMode().GetOperatingMode()
	}

	t.Run("needs confirmation", func(t *testing.T) {
		c, err := setMode(urpv1.OperatingMode_OPERATING_MODE_MISSION, false)
		if err != nil || c.GetStatus() != apiv1.CommandStatus_COMMAND_STATUS_DENIED {
			t.Fatalf("unconfirmed: %v %v", err, c)
		}
	})
	t.Run("mission start in IDLE is refused", func(t *testing.T) {
		if c, err := setMode(urpv1.OperatingMode_OPERATING_MODE_IDLE, true); err != nil || c.GetStatus() != apiv1.CommandStatus_COMMAND_STATUS_APPLIED {
			t.Fatalf("set IDLE: %v %v", err, c)
		}
		r, err := m1.control.IssueCommand(ctx, connect.NewRequest(&apiv1.IssueCommandRequest{RobotId: robot, LeaseId: lease, Confirmed: true,
			Command: &apiv1.IssueCommandRequest_MissionStart{MissionStart: &urpv1.MissionStartCommand{MissionId: "m", Version: 1, Checksum: "c"}}}))
		if err != nil {
			t.Fatal(err)
		}
		c := r.Msg.GetCommand()
		if c.GetStatus() != apiv1.CommandStatus_COMMAND_STATUS_REJECTED || c.GetRejectReason() != urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED || c.GetMessage() != "select Mission mode first" {
			t.Fatalf("mission start in IDLE: %v", c)
		}
	})
	t.Run("MISSION is reported by the robot", func(t *testing.T) {
		c, err := setMode(urpv1.OperatingMode_OPERATING_MODE_MISSION, true)
		if err != nil || c.GetStatus() != apiv1.CommandStatus_COMMAND_STATUS_APPLIED {
			t.Fatalf("set MISSION: %v %v", err, c)
		}
		eventually(t, 5*time.Second, "state reports MISSION", func() bool {
			return operating() == urpv1.OperatingMode_OPERATING_MODE_MISSION
		})
	})
	t.Run("AI is not supported yet", func(t *testing.T) {
		c, err := setMode(urpv1.OperatingMode_OPERATING_MODE_AI, true)
		if err != nil || c.GetStatus() != apiv1.CommandStatus_COMMAND_STATUS_REJECTED ||
			c.GetRejectReason() != urpv1.RejectReason_REJECT_REASON_NOT_SUPPORTED || c.GetMessage() != "AI control is not supported yet" {
			t.Fatalf("set AI: %v %v", err, c)
		}
	})
	t.Run("MANUAL is chosen on the RC only", func(t *testing.T) {
		if _, err := setMode(urpv1.OperatingMode_OPERATING_MODE_MANUAL, true); code(err) != connect.CodeInvalidArgument {
			t.Fatalf("set MANUAL from the web: %v", err)
		}
	})
	if c, err := setMode(urpv1.OperatingMode_OPERATING_MODE_IDLE, true); err != nil || c.GetStatus() != apiv1.CommandStatus_COMMAND_STATUS_APPLIED {
		t.Fatalf("back to IDLE: %v %v", err, c)
	}
}
