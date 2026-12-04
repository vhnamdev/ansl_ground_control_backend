package telemetry

import (
	"io"
	"log/slog"
	"testing"
	"time"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/fleetview"
)

func lidarScan(sequence uint64) *urpv1.LidarScan2D {
	return &urpv1.LidarScan2D{
		Header:    &urpv1.Header{RobotId: "ugv-001", SourceTimeUnixNs: 1, SchemaVersion: "1.0", SessionId: "test", Sequence: sequence},
		RangeMaxM: 20, SourcePoints: 96, PointsXyCm: []byte{1, 0, 2, 0},
	}
}

func TestLidarIngestKeepsLatestAndSubscriberDropsOld(t *testing.T) {
	fleet := fleetview.Static{"ugv-001": &apiv1.Robot{RobotId: "ugv-001"}}
	svc := newService(slog.New(slog.NewTextHandler(io.Discard, nil)), fleet, time.Second, 2*time.Second)
	svc.nowFunc = func() time.Time { return t0 }
	sub := newLidarSubscriber("ugv-001")
	svc.addLidarSubscriber(sub)

	if !svc.ingestLidar("ugv-001", lidarScan(1)) || !svc.ingestLidar("ugv-001", lidarScan(2)) {
		t.Fatal("valid LiDAR scan rejected")
	}
	if svc.ingestLidar("ugv-001", lidarScan(1)) {
		t.Fatal("out-of-order LiDAR scan accepted")
	}
	update := <-sub.updates
	if got := update.GetScan().GetHeader().GetSequence(); got != 2 {
		t.Fatalf("slow subscriber received sequence %d, want latest sequence 2", got)
	}
	svc.mu.RLock()
	latest := svc.lidar["ugv-001"]
	svc.mu.RUnlock()
	if latest.GetScan().GetHeader().GetSequence() != 2 || !latest.GetReceivedAt().AsTime().Equal(t0) {
		t.Fatalf("unexpected latest scan: %v", latest)
	}
}
