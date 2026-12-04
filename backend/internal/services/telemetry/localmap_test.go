package telemetry

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/gen/orgcs/api/v1/apiv1connect"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/fleetview"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
)

func localMap(seq uint64, full bool, x float32) *urpv1.LocalMap2D {
	m := &urpv1.LocalMap2D{
		Header: &urpv1.Header{RobotId: "ugv-001", SourceTimeUnixNs: 1, SchemaVersion: "1.0", SessionId: "test", Sequence: seq},
		Pose:   &urpv1.Pose2D{XM: x},
	}
	if full {
		m.ResolutionM, m.Width, m.Height, m.CellsZlib = 0.05, 4, 4, []byte{1, 2}
	}
	return m
}

func TestLocalMapIngestKeepsGridAndPoseAndSubscriberDropsOld(t *testing.T) {
	fleet := fleetview.Static{"ugv-001": &apiv1.Robot{RobotId: "ugv-001"}}
	svc := newService(slog.New(slog.NewTextHandler(io.Discard, nil)), fleet, time.Second, 2*time.Second)
	svc.nowFunc = func() time.Time { return t0 }
	sub := newLocalMapSubscriber("ugv-001")
	svc.mapSubs[sub] = struct{}{}

	if !svc.ingestLocalMap("ugv-001", localMap(1, true, 1)) || !svc.ingestLocalMap("ugv-001", localMap(2, false, 2)) {
		t.Fatal("valid map rejected")
	}
	if svc.ingestLocalMap("ugv-001", localMap(1, true, 9)) {
		t.Fatal("out-of-order map accepted")
	}
	bad := localMap(3, true, 1)
	bad.CellsZlib = nil
	if svc.ingestLocalMap("ugv-001", bad) {
		t.Fatal("invalid map accepted")
	}
	if got := (<-sub.updates).GetMap().GetHeader().GetSequence(); got != 2 {
		t.Fatalf("slow subscriber got sequence %d, want newest 2", got)
	}
	svc.mu.RLock()
	grid, pose := svc.mapGrid["ugv-001"], svc.mapPose["ugv-001"]
	svc.mu.RUnlock()
	if grid.GetMap().GetHeader().GetSequence() != 1 || pose.GetXM() != 2 {
		t.Fatalf("pose-only frame must not replace the grid: grid=%v pose=%v", grid, pose)
	}
	if svc.ingestLocalMap("nobody", localMap(1, true, 1)) {
		t.Fatal("unregistered robot accepted")
	}
}

func TestWatchLocalMapInitialGridAndAuthorization(t *testing.T) {
	fleet := fleetview.Static{
		"ugv-001": &apiv1.Robot{RobotId: "ugv-001", OwnerSubject: "owner", Grants: []*apiv1.RobotGrant{{Subject: "dev-viewer1", Level: apiv1.AccessLevel_ACCESS_LEVEL_VIEW}}},
		"ugv-002": &apiv1.Robot{RobotId: "ugv-002", OwnerSubject: "owner"},
	}
	svc := newService(slog.New(slog.NewTextHandler(io.Discard, nil)), fleet, time.Second, 2*time.Second)
	svc.nowFunc = func() time.Time { return t0 }
	svc.ingestLocalMap("ugv-001", localMap(1, true, 1))
	svc.ingestLocalMap("ugv-001", localMap(2, false, 5))
	_, h := apiv1connect.NewTelemetryServiceHandler(&handler{svc: svc}, connect.WithInterceptors(auth.NewInterceptor(auth.DevVerifier{})))
	server := httptest.NewServer(h)
	defer server.Close()
	client := apiv1connect.NewTelemetryServiceClient(http.DefaultClient, server.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	open := func(robot string) (*connect.ServerStreamForClient[apiv1.WatchLocalMapResponse], error) {
		req := connect.NewRequest(&apiv1.WatchLocalMapRequest{RobotId: robot})
		req.Header().Set("Authorization", "Bearer dev:viewer1")
		return client.WatchLocalMap(ctx, req)
	}

	stream, err := open("ugv-001")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if !stream.Receive() {
		t.Fatal(stream.Err())
	}
	if m := stream.Msg().GetMap(); m.GetWidth() != 4 || m.GetPose().GetXM() != 5 {
		t.Fatalf("initial must be the grid with the latest pose: %v", m)
	}

	// Denied robot: error on first Receive, no data.
	denied, err := open("ugv-002")
	if err == nil {
		defer denied.Close()
		if denied.Receive() {
			t.Fatal("unauthorized robot streamed data")
		}
		err = denied.Err()
	}
	if err == nil {
		t.Fatal("unauthorized WatchLocalMap succeeded")
	}
}
