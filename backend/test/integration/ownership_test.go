//go:build integration

package integration

import (
	"context"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

func TestOwnership(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin, m1, m2, viewer, outsider := e.as("admin"), e.as("member1"), e.as("member2"), e.as("viewer1"), e.as("outsider")
	online := func(id string) {
		eventually(t, 15*time.Second, id+" online", func() bool {
			r, err := admin.fleet.GetRobot(ctx, connect.NewRequest(&apiv1.GetRobotRequest{RobotId: id}))
			return err == nil && r.Msg.GetRobot().GetConnectivity() == apiv1.Connectivity_CONNECTIVITY_ONLINE
		})
	}
	online("ugv-001")

	t.Run("seed owners and shares", func(t *testing.T) {
		r, err := m1.fleet.GetRobot(ctx, connect.NewRequest(&apiv1.GetRobotRequest{RobotId: "ugv-001"}))
		if err != nil || r.Msg.GetRobot().GetOwnerUsername() != "member1" || r.Msg.GetRobot().GetOwnerSubject() != "dev-member1" {
			t.Fatalf("owner: %v %v", r, err)
		}
		if _, err := outsider.fleet.GetRobot(ctx, connect.NewRequest(&apiv1.GetRobotRequest{RobotId: "ugv-001"})); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("stranger sees robot: %v", err)
		}
		if _, err := m1.fleet.GetRobot(ctx, connect.NewRequest(&apiv1.GetRobotRequest{RobotId: "ugv-101"})); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("member1 sees member2's robot: %v", err)
		}
	})

	t.Run("register makes caller owner", func(t *testing.T) {
		id := "own-reg-" + time.Now().Format("150405")
		r, err := m2.fleet.RegisterRobot(ctx, connect.NewRequest(&apiv1.RegisterRobotRequest{RobotId: id, DisplayName: "Own", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV}))
		if err != nil || r.Msg.GetRobot().GetOwnerSubject() != "dev-member2" {
			t.Fatalf("register: %v %v", r, err)
		}
		if _, err := m1.fleet.GetRobot(ctx, connect.NewRequest(&apiv1.GetRobotRequest{RobotId: id})); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("other member sees new robot: %v", err)
		}
		if _, err := admin.fleet.GetRobot(ctx, connect.NewRequest(&apiv1.GetRobotRequest{RobotId: id})); err != nil {
			t.Fatalf("admin cannot see: %v", err)
		}
		if _, err := admin.fleet.RegisterRobot(ctx, connect.NewRequest(&apiv1.RegisterRobotRequest{RobotId: id + "x", DisplayName: "A", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV})); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("admin registering: %v", err)
		}
	})

	t.Run("share rules", func(t *testing.T) {
		share := func(c clients, robot, user string, lvl apiv1.AccessLevel) error {
			_, err := c.fleet.ShareRobot(ctx, connect.NewRequest(&apiv1.ShareRobotRequest{RobotId: robot, Username: user, Level: lvl}))
			return err
		}
		if err := share(m1, "ugv-002", "viewer1", apiv1.AccessLevel_ACCESS_LEVEL_DRIVE); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("drive to viewer: %v", err)
		}
		if err := share(m1, "ugv-002", "member1", apiv1.AccessLevel_ACCESS_LEVEL_VIEW); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("share with self: %v", err)
		}
		if err := share(m2, "ugv-002", "member2", apiv1.AccessLevel_ACCESS_LEVEL_VIEW); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("non-owner who cannot see: %v", err)
		}
		if err := share(viewer, "ugv-002", "member2", apiv1.AccessLevel_ACCESS_LEVEL_VIEW); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("viewer sharing: %v", err)
		}
		if err := share(m1, "ugv-002", "nobody", apiv1.AccessLevel_ACCESS_LEVEL_VIEW); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("unknown user: %v", err)
		}
	})

	t.Run("admin sees all but cannot drive", func(t *testing.T) {
		list, err := admin.fleet.ListRobots(ctx, connect.NewRequest(&apiv1.ListRobotsRequest{}))
		if err != nil || len(list.Msg.GetRobots()) < 5 {
			t.Fatalf("admin list: %v %d", err, len(list.Msg.GetRobots()))
		}
		if _, err := admin.control.AcquireLease(ctx, connect.NewRequest(&apiv1.AcquireLeaseRequest{RobotId: "ugv-002"})); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("admin lease: %v", err)
		}
		c, err := admin.control.IssueCommand(ctx, connect.NewRequest(&apiv1.IssueCommandRequest{RobotId: "ugv-002", Command: &apiv1.IssueCommandRequest_StopMotion{StopMotion: &urpv1.StopMotionCommand{}}}))
		if err != nil || c.Msg.GetCommand().GetStatus() == apiv1.CommandStatus_COMMAND_STATUS_DENIED {
			t.Fatalf("admin STOP: %v %v", c, err)
		}
		if _, err := viewer.control.AcquireLease(ctx, connect.NewRequest(&apiv1.AcquireLeaseRequest{RobotId: "ugv-002"})); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("viewer lease: %v", err)
		}
	})

	t.Run("streams follow access changes", func(t *testing.T) {
		sctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		st, err := m2.telemetry.WatchTelemetry(sctx, connect.NewRequest(&apiv1.WatchTelemetryRequest{MaxRateHz: 10}))
		if err != nil {
			t.Fatal(err)
		}
		var mu sync.Mutex
		last := map[string]time.Time{}
		go func() {
			for st.Receive() {
				if s := st.Msg().GetState(); s != nil {
					mu.Lock()
					last[s.GetRobotId()] = time.Now()
					mu.Unlock()
				}
			}
		}()
		seen := func(id string, since time.Time) bool {
			mu.Lock()
			defer mu.Unlock()
			return last[id].After(since)
		}
		time.Sleep(time.Second)
		if seen("ugv-002", time.Time{}) {
			t.Fatal("member2 receives ugv-002 before any share")
		}
		t0 := time.Now()
		if _, err := m1.fleet.ShareRobot(ctx, connect.NewRequest(&apiv1.ShareRobotRequest{RobotId: "ugv-002", Username: "member2", Level: apiv1.AccessLevel_ACCESS_LEVEL_VIEW})); err != nil {
			t.Fatal(err)
		}
		online("ugv-002")
		eventually(t, 3*time.Second, "same stream delivers ugv-002 after share", func() bool { return seen("ugv-002", t0) })
		if _, err := m1.fleet.UnshareRobot(ctx, connect.NewRequest(&apiv1.UnshareRobotRequest{RobotId: "ugv-002", Username: "member2"})); err != nil {
			t.Fatal(err)
		}
		time.Sleep(500 * time.Millisecond)
		t1 := time.Now()
		time.Sleep(2 * time.Second)
		if seen("ugv-002", t1) {
			t.Fatal("stream still delivers ugv-002 after unshare")
		}
	})

	t.Run("lease revoked when driver loses access", func(t *testing.T) {
		l, err := m2.control.AcquireLease(ctx, connect.NewRequest(&apiv1.AcquireLeaseRequest{RobotId: "ugv-001"}))
		if err != nil {
			t.Fatalf("member2 has drive on ugv-001 (seed): %v", err)
		}
		defer m1.fleet.ShareRobot(context.Background(), connect.NewRequest(&apiv1.ShareRobotRequest{RobotId: "ugv-001", Username: "member2", Level: apiv1.AccessLevel_ACCESS_LEVEL_DRIVE}))
		if _, err := m1.fleet.UnshareRobot(ctx, connect.NewRequest(&apiv1.UnshareRobotRequest{RobotId: "ugv-001", Username: "member2"})); err != nil {
			t.Fatal(err)
		}
		eventually(t, 3*time.Second, "lease revoked", func() bool {
			g, err := m1.control.GetLease(ctx, connect.NewRequest(&apiv1.GetLeaseRequest{RobotId: "ugv-001"}))
			return err == nil && g.Msg.GetLease() == nil
		})
		_, err = m2.control.SendSetpoint(ctx, connect.NewRequest(&apiv1.SendSetpointRequest{RobotId: "ugv-001", LeaseId: l.Msg.GetLease().GetLeaseId(),
			Setpoint: &urpv1.VelocitySetpoint{Frame: urpv1.Frame_FRAME_BODY_FLU, LinearMps: &urpv1.Vector3{X: 0.1}}}))
		if c := connect.CodeOf(err); c != connect.CodeNotFound && c != connect.CodeFailedPrecondition {
			t.Fatalf("setpoint after access loss: %v", err)
		}
	})

	t.Run("owner unique under concurrent transfers", func(t *testing.T) {
		id := "own-xfer-" + time.Now().Format("150405")
		if _, err := m1.fleet.RegisterRobot(ctx, connect.NewRequest(&apiv1.RegisterRobotRequest{RobotId: id, DisplayName: "X", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV})); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for i := 0; i < 20; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				to := []string{"member1", "member2"}[i%2]
				_, _ = admin.fleet.TransferRobot(ctx, connect.NewRequest(&apiv1.TransferRobotRequest{RobotId: id, NewOwnerUsername: to, Reason: "race"}))
			}(i)
		}
		wg.Wait()
		var owners int
		if err := e.db.QueryRow(ctx, `SELECT count(*) FROM fleet.robot_owners WHERE robot_id=$1 AND revoked_at IS NULL`, id).Scan(&owners); err != nil {
			t.Fatal(err)
		}
		if owners != 1 {
			t.Fatalf("%d active owners", owners)
		}
		if _, err := admin.fleet.TransferRobot(ctx, connect.NewRequest(&apiv1.TransferRobotRequest{RobotId: id, NewOwnerUsername: "viewer1"})); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("transfer to a viewer: %v", err)
		}
		if _, err := m1.fleet.TransferRobot(ctx, connect.NewRequest(&apiv1.TransferRobotRequest{RobotId: id, NewOwnerUsername: "member2"})); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("member transferring: %v", err)
		}
	})

	t.Run("deleted member's robots are quarantined and orphaned", func(t *testing.T) {
		id := "own-del-" + time.Now().Format("150405")
		if _, err := m2.fleet.RegisterRobot(ctx, connect.NewRequest(&apiv1.RegisterRobotRequest{RobotId: id, DisplayName: "D", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV})); err != nil {
			t.Fatal(err)
		}
		// What UserService.DeleteUser sends after Keycloak deleted the account.
		if _, err := e.nc.Request("fleet.user.deleted", []byte("dev-member2-ghost"), 5*time.Second); err != nil {
			t.Fatalf("no responder: %v", err)
		}
		// Use a throwaway owner: re-own the robot to a fake subject first.
		if _, err := e.db.Exec(ctx, `UPDATE fleet.robot_owners SET owner_subject='dev-ghost', owner_username='ghost' WHERE robot_id=$1 AND revoked_at IS NULL`, id); err != nil {
			t.Fatal(err)
		}
		if _, err := e.nc.Request("fleet.user.deleted", []byte("dev-ghost"), 5*time.Second); err != nil {
			t.Fatal(err)
		}
		eventually(t, 3*time.Second, "robot orphaned + quarantined", func() bool {
			r, err := admin.fleet.GetRobot(ctx, connect.NewRequest(&apiv1.GetRobotRequest{RobotId: id}))
			return err == nil && r.Msg.GetRobot().GetOwnerSubject() == "" && !r.Msg.GetRobot().GetEnabled()
		})
		if _, err := m2.fleet.GetRobot(ctx, connect.NewRequest(&apiv1.GetRobotRequest{RobotId: id})); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("orphan visible to a member: %v", err)
		}
		if _, err := admin.fleet.TransferRobot(ctx, connect.NewRequest(&apiv1.TransferRobotRequest{RobotId: id, NewOwnerUsername: "member2"})); err != nil {
			t.Fatalf("admin re-homes orphan: %v", err)
		}
	})
}
