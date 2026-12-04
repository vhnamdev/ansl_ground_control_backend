package agent

import (
	"context"
	"log/slog"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bluenviron/gomavlib/v3"
	"google.golang.org/protobuf/proto"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/ansl/ground-control/backend/internal/edge/adapters/mavlink"
	"github.com/ansl/ground-control/backend/internal/edge/adapters/mavlink/fakepx4"
	"github.com/ansl/ground-control/backend/internal/urp"
	"github.com/nats-io/nats.go"
)

type missionHoldSpy struct {
	adapter.Adapter
	holds atomic.Int32
}

func (s *missionHoldSpy) Hold(reason string) {
	s.holds.Add(1)
	s.Adapter.Hold(reason)
}

func runningPX4Mission(t *testing.T) (*Agent, *fakepx4.PX4) {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := pc.LocalAddr().String()
	_ = pc.Close()

	a := mavlink.New(mavlink.Config{
		RobotID:     robot,
		VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV,
		Control:     mavlink.ControlMission,
		Endpoint:    "udp://" + addr,
		Heartbeat:   mavlink.HeartbeatOff,
		Log:         slog.New(slog.DiscardHandler),
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = a.Run(ctx); close(done) }()
	px4, err := fakepx4.New(fakepx4.Options{
		Endpoint:  gomavlib.EndpointUDPClient{Address: addr},
		Lat:       21.03,
		Lng:       105.85,
		StepEvery: 10 * time.Second,
	})
	if err != nil {
		cancel()
		<-done
		t.Fatal(err)
	}
	t.Cleanup(func() {
		px4.Close()
		cancel()
		<-done
	})
	deadline := time.Now().Add(5 * time.Second)
	for a.State() == nil && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if a.State() == nil {
		t.Fatal("timed out waiting for fake PX4 heartbeat")
	}

	m := &urpv1.Mission{
		MissionId:   "lease-loss-mission",
		Version:     1,
		Name:        "lease loss characterization",
		VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV,
		Items: []*urpv1.MissionItem{
			{Kind: urpv1.MissionItemKind_MISSION_ITEM_KIND_WAYPOINT, Position: &urpv1.GeoPosition{LatitudeDeg: 21.03, LongitudeDeg: 105.8501}},
			{Kind: urpv1.MissionItemKind_MISSION_ITEM_KIND_WAYPOINT, Position: &urpv1.GeoPosition{LatitudeDeg: 21.0301, LongitudeDeg: 105.8501}},
		},
		Defaults: &urpv1.MissionDefaults{SpeedMps: 1, AcceptanceRadiusM: 2},
	}
	m.Checksum = urp.MissionChecksum(m)
	if _, err := a.StoreMission(m, "upload-1"); err != nil {
		t.Fatal(err)
	}
	mode := &urpv1.CommandEnvelope{Command: &urpv1.CommandEnvelope_SetOperatingMode{SetOperatingMode: &urpv1.SetOperatingModeCommand{Mode: urpv1.OperatingMode_OPERATING_MODE_MISSION}}}
	if result := a.Execute(context.Background(), mode); result.Status != urpv1.AckStatus_ACK_STATUS_APPLIED {
		t.Fatalf("select mission mode: %+v", result)
	}
	px4.SetArmed(true)
	deadline = time.Now().Add(3 * time.Second)
	for !a.State().GetMode().GetArmed() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	start := &urpv1.CommandEnvelope{Command: &urpv1.CommandEnvelope_MissionStart{MissionStart: &urpv1.MissionStartCommand{MissionId: m.MissionId, Version: m.Version, Checksum: m.Checksum}}}
	if result := a.Execute(context.Background(), start); result.Status != urpv1.AckStatus_ACK_STATUS_APPLIED {
		t.Fatalf("start mission: %+v", result)
	}
	deadline = time.Now().Add(3 * time.Second)
	for px4.Mode() != fakepx4.ModeMission && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if px4.Mode() != fakepx4.ModeMission {
		t.Fatal("mission did not reach AUTO.MISSION")
	}

	spy := &missionHoldSpy{Adapter: a}
	agent := New(Config{RobotID: robot}, slog.New(slog.DiscardHandler), spy)
	return agent, px4
}

// A completed MISSION_START is autonomous PX4 work, not an active remote
// setpoint session. The current edge safety contract therefore does not send
// HOLD when its lease later ends. Pending commands and manual control retain
// their existing fail-safe behavior in the other agent tests.
func TestRunningPX4MissionSurvivesLeaseLoss(t *testing.T) {
	for _, tc := range []struct {
		name string
		lose func(t *testing.T, a *Agent, lease *urpv1.ControlLease)
	}{
		{
			name: "explicit release",
			lose: func(t *testing.T, a *Agent, lease *urpv1.ControlLease) {
				lease.Action = urpv1.LeaseAction_LEASE_ACTION_REVOKE
				data, err := proto.Marshal(lease)
				if err != nil {
					t.Fatal(err)
				}
				a.onLease(&nats.Msg{Data: data})
			},
		},
		{
			name: "expiry",
			lose: func(t *testing.T, a *Agent, _ *urpv1.ControlLease) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				go a.watchdogLoop(ctx)
				time.Sleep(180 * time.Millisecond)
			},
		},
		{
			name: "administrative revoke",
			lose: func(t *testing.T, a *Agent, lease *urpv1.ControlLease) {
				lease.Action = urpv1.LeaseAction_LEASE_ACTION_REVOKE
				data, err := proto.Marshal(lease)
				if err != nil {
					t.Fatal(err)
				}
				a.onLease(&nats.Msg{Data: data})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, px4 := runningPX4Mission(t)
			now := time.Now()
			lease := &urpv1.ControlLease{
				LeaseId: "mission-lease", RobotId: robot, OperatorId: "operator",
				TtlMs: 100, ExpiresAtUnixNs: now.Add(100 * time.Millisecond).UnixNano(),
				Action: urpv1.LeaseAction_LEASE_ACTION_GRANT,
			}
			a.guard.OnLease(lease, now)
			tc.lose(t, a, lease)
			time.Sleep(100 * time.Millisecond)
			if got := a.adapter.(*missionHoldSpy).holds.Load(); got != 0 {
				t.Fatalf("lease loss sent %d HOLD command(s) after mission was running", got)
			}
			if got := px4.Mode(); got != fakepx4.ModeMission {
				t.Fatalf("PX4 mode after lease loss = %#x, want AUTO.MISSION %#x", got, fakepx4.ModeMission)
			}
		})
	}
}
