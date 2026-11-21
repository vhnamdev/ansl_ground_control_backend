//go:build integration

package integration

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/nats-io/nats.go"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/geo"
)

// countMessages counts messages on subject until the returned stop is called.
func countMessages(t *testing.T, nc *nats.Conn, subject string) func() int64 {
	t.Helper()
	var n atomic.Int64
	sub, err := nc.Subscribe(subject, func(*nats.Msg) { n.Add(1) })
	if err != nil {
		t.Fatal(err)
	}
	_ = nc.Flush()
	return func() int64 {
		time.Sleep(300 * time.Millisecond)
		_ = sub.Unsubscribe()
		return n.Load()
	}
}

func waitOnline(t *testing.T, c clients, ids ...string) {
	t.Helper()
	eventually(t, 15*time.Second, "robots online", func() bool {
		for _, id := range ids {
			r, err := c.fleet.GetRobot(context.Background(), connect.NewRequest(&apiv1.GetRobotRequest{RobotId: id}))
			if err != nil || r.Msg.GetRobot().GetConnectivity() != apiv1.Connectivity_CONNECTIVITY_ONLINE {
				return false
			}
		}
		return true
	})
}

func TestIssueCommandIsIdempotent(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	m1 := e.as("member1")
	waitOnline(t, m1, "ugv-001")
	rid := fmt.Sprintf("r-%d", time.Now().UnixNano())
	stop := countMessages(t, e.nc, "robot.ugv-001.control.command")

	var wg sync.WaitGroup
	ids := make([]string, 2)
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := m1.control.IssueCommand(ctx, connect.NewRequest(&apiv1.IssueCommandRequest{
				RobotId: "ugv-001", RequestId: rid, Command: &apiv1.IssueCommandRequest_StopMotion{StopMotion: &urpv1.StopMotionCommand{}}}))
			errs[i] = err
			if err == nil {
				ids[i] = r.Msg.GetCommand().GetCommandId()
			}
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if ids[0] == "" || ids[0] != ids[1] {
		t.Fatalf("command ids %q and %q, want the same", ids[0], ids[1])
	}
	var rows int
	if err := e.db.QueryRow(ctx, `SELECT count(*) FROM control.commands WHERE request_id=$1`, rid).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("%d command rows for one request id", rows)
	}
	if n := stop(); n != 1 {
		t.Fatalf("command published %d times, want 1", n)
	}
	// A later retry (e.g. after a lost response) still returns the record.
	r, err := m1.control.IssueCommand(ctx, connect.NewRequest(&apiv1.IssueCommandRequest{
		RobotId: "ugv-001", RequestId: rid, Command: &apiv1.IssueCommandRequest_StopMotion{StopMotion: &urpv1.StopMotionCommand{}}}))
	if err != nil || r.Msg.GetCommand().GetCommandId() != ids[0] {
		t.Fatalf("retry: %v %v", err, r)
	}
}

func TestRequestIDReuseForDifferentCommandIsRefused(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	m1 := e.as("member1")
	waitOnline(t, m1, "ugv-001", "usv-001")
	rid := fmt.Sprintf("r-%d", time.Now().UnixNano())
	stopOn := func(robot, id string) error {
		_, err := m1.control.IssueCommand(ctx, connect.NewRequest(&apiv1.IssueCommandRequest{
			RobotId: robot, RequestId: id, Command: &apiv1.IssueCommandRequest_StopMotion{StopMotion: &urpv1.StopMotionCommand{}}}))
		return err
	}
	if err := stopOn("ugv-001", rid); err != nil {
		t.Fatal(err)
	}
	if err := stopOn("usv-001", rid); code(err) != connect.CodeInvalidArgument {
		t.Fatalf("reused request id on another robot: %v", err)
	}
	for _, bad := range []string{"has space", "x/y", string(make([]byte, 65))} {
		if err := stopOn("ugv-001", bad); code(err) != connect.CodeInvalidArgument {
			t.Fatalf("request id %q: %v", bad, err)
		}
	}
	// Another operator may use the same id: ids are per operator.
	if _, err := e.as("member2").control.IssueCommand(ctx, connect.NewRequest(&apiv1.IssueCommandRequest{
		RobotId: "ugv-001", RequestId: rid, Command: &apiv1.IssueCommandRequest_StopMotion{StopMotion: &urpv1.StopMotionCommand{}}})); err != nil {
		t.Fatalf("other operator, same id: %v", err)
	}
}

func TestUploadIsIdempotent(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	m1 := e.as("member1")
	waitOnline(t, m1, "usv-001")
	pt := func(east, north float64) *urpv1.MissionItem {
		p := geo.OffsetENU(home, east, north)
		return &urpv1.MissionItem{Kind: urpv1.MissionItemKind_MISSION_ITEM_KIND_WAYPOINT, Position: &urpv1.GeoPosition{LatitudeDeg: p.Lat, LongitudeDeg: p.Lng}}
	}
	plan := &apiv1.MissionPlan{Name: fmt.Sprintf("idem-%d", time.Now().UnixNano()), VehicleType: urpv1.VehicleType_VEHICLE_TYPE_USV, RobotId: "usv-001",
		Items: []*urpv1.MissionItem{pt(5, 0), pt(5, 5)}}
	cr, err := m1.mission.CreateMission(ctx, connect.NewRequest(&apiv1.CreateMissionRequest{Plan: plan}))
	if err != nil {
		t.Fatal(err)
	}
	mid := cr.Msg.GetMission().GetMissionId()
	pub, err := m1.mission.PublishMission(ctx, connect.NewRequest(&apiv1.PublishMissionRequest{MissionId: mid, ExpectedRevision: 1}))
	if err != nil {
		t.Fatal(err)
	}
	ver := pub.Msg.GetVersion().GetVersion()
	rid := fmt.Sprintf("u-%d", time.Now().UnixNano())
	stop := countMessages(t, e.nc, "robot.usv-001.mission.upload")

	var wg sync.WaitGroup
	ups := make([]*apiv1.MissionUpload, 2)
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := m1.mission.UploadMission(ctx, connect.NewRequest(&apiv1.UploadMissionRequest{MissionId: mid, Version: ver, RobotId: "usv-001", RequestId: rid}))
			errs[i] = err
			if err == nil {
				ups[i] = r.Msg.GetUpload()
			}
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if ups[0].GetUploadId() != ups[1].GetUploadId() {
		t.Fatalf("upload ids %q and %q, want the same", ups[0].GetUploadId(), ups[1].GetUploadId())
	}
	if ups[0].GetStatus() != apiv1.UploadStatus_UPLOAD_STATUS_ACKNOWLEDGED || ups[1].GetStatus() != ups[0].GetStatus() {
		t.Fatalf("statuses %v / %v", ups[0].GetStatus(), ups[1].GetStatus())
	}
	if n := stop(); n != 1 {
		t.Fatalf("upload published %d times, want 1", n)
	}
	// Same id, different target → refused.
	if _, err := m1.mission.UploadMission(ctx, connect.NewRequest(&apiv1.UploadMissionRequest{MissionId: mid, Version: ver, RobotId: "ugv-001", RequestId: rid})); code(err) != connect.CodeInvalidArgument {
		t.Fatalf("reused upload id: %v", err)
	}
}
