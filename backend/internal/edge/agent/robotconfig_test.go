package agent

import (
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/ansl/ground-control/backend/internal/urp"
)

type capStub struct{ adapter.Adapter }

func (capStub) Capabilities() *urpv1.CapabilitySet {
	return &urpv1.CapabilitySet{Controls: []*urpv1.ControlCapability{{Kind: urpv1.CommandKind_COMMAND_KIND_VELOCITY_SETPOINT, Limits: &urpv1.VelocityLimits{MaxLinearXMps: 2}}}}
}

func cfgRev(rev uint64, hz, speed float64) *apiv1.RobotConfiguration {
	return &apiv1.RobotConfiguration{RobotId: "ugv-201", Revision: rev, Modules: &apiv1.ConfigurationModules{
		SchemaVersion: 1,
		Telemetry:     &apiv1.TelemetryModuleConfiguration{MaxRateHz: hz, HistoryWindowMinutes: 10},
		Mission:       &apiv1.MissionModuleConfiguration{DefaultSpeedMps: speed, AcceptanceRadiusM: 2},
		Camera:        &apiv1.CameraModuleConfiguration{PreferredCameraId: "front"},
	}}
}

func TestRobotConfigApplyClampPersistAckAndReload(t *testing.T) {
	url := startMiniNATS(t)
	robot, _ := nats.Connect(url)
	defer robot.Close()
	srv, _ := nats.Connect(url)
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "sub", "robot-config.pb")
	a := New(Config{RobotID: "ugv-201", ConfigStatePath: path}, slog.New(slog.DiscardHandler), capStub{})
	a.nc = robot
	sub, _ := srv.SubscribeSync(urp.Subject("ugv-201", urp.SuffixConfigAck))
	srv.Flush()

	// 20 Hz is faster than the edge's 10 Hz state rate; 5 m/s exceeds the 2 m/s limit.
	b, _ := proto.Marshal(cfgRev(3, 20, 5))
	a.onConfigApply(&nats.Msg{Data: b})
	m, err := sub.NextMsg(5 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var ack apiv1.RobotConfigAck
	if err := proto.Unmarshal(m.Data, &ack); err != nil {
		t.Fatal(err)
	}
	if ack.GetRevision() != 3 || len(ack.GetIssues()) != 2 || len(ack.GetPendingRestart()) == 0 {
		t.Fatalf("ack = %v", &ack)
	}
	if got := a.robotCfg.missionSpeedMps; got != 2 {
		t.Fatalf("speed not clamped: %v", got)
	}
	if d := <-a.stateRateCh; d != 100*time.Millisecond {
		t.Fatalf("rate widened beyond edge limit: %v", d)
	}

	// An older revision never downgrades; the ack reports the applied one.
	b, _ = proto.Marshal(cfgRev(2, 1, 1))
	a.onConfigApply(&nats.Msg{Data: b})
	m, _ = sub.NextMsg(5 * time.Second)
	_ = proto.Unmarshal(m.Data, &ack)
	if ack.GetRevision() != 3 || a.appliedConfigRevision() != 3 {
		t.Fatalf("downgraded: %v", &ack)
	}

	// A restarted agent loads the persisted revision and announces it.
	a2 := New(Config{RobotID: "ugv-201", ConfigStatePath: path}, slog.New(slog.DiscardHandler), capStub{})
	a2.loadConfig()
	if a2.appliedConfigRevision() != 3 || a2.robotCfg.missionSpeedMps != 2 {
		t.Fatalf("reload: rev=%d speed=%v", a2.appliedConfigRevision(), a2.robotCfg.missionSpeedMps)
	}
}
