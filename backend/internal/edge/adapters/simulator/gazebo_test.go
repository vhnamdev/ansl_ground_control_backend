package simulator

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

// A fake bridge pins the UGV at a "wall": the sim must use the Gazebo pose,
// not its own integration, and fall back (with a warning) once poses stop.
func TestGazeboPoseOverridesIntegration(t *testing.T) {
	peer, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	s, err := New(Config{RobotID: "ugv-1", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV, Home: home, Seed: 1, GazeboAddr: peer.LocalAddr().String()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.recvGazebo(ctx)

	exec(t, s, &urpv1.CommandEnvelope{Command: &urpv1.CommandEnvelope_Arm{Arm: &urpv1.ArmCommand{}}})
	exec(t, s, &urpv1.CommandEnvelope{Command: &urpv1.CommandEnvelope_SetMode{SetMode: &urpv1.SetModeCommand{Mode: ModeManual}}})
	if err := s.ApplySetpoint(&urpv1.VelocitySetpoint{LinearMps: &urpv1.Vector3{X: 1}, AngularRadps: &urpv1.Vector3{}}); err != nil {
		t.Fatal(err)
	}

	// The sim sends its commanded velocity; reply with a fixed pose each step.
	var from *net.UDPAddr
	var cmd map[string]any
	pose, _ := json.Marshal(gazeboPose{RobotID: "ugv-1", E: 5, N: -3, Yaw: 1})
	deadline := time.Now().Add(2 * time.Second)
	for {
		s.Step(StepInterval.Seconds())
		buf := make([]byte, 512)
		_ = peer.SetReadDeadline(time.Now().Add(time.Second))
		n, addr, err := peer.ReadFromUDP(buf)
		if err != nil {
			t.Fatal(err)
		}
		from = addr
		_ = json.Unmarshal(buf[:n], &cmd)
		_, _ = peer.WriteToUDP(pose, from)
		time.Sleep(5 * time.Millisecond)
		s.mu.Lock()
		e, n2, yaw := s.e, s.n, s.yaw
		s.mu.Unlock()
		if e == 5 && n2 == -3 && yaw == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("pose not applied: e=%v n=%v yaw=%v", e, n2, yaw)
		}
	}
	if cmd["robot_id"] != "ugv-1" || cmd["vx"].(float64) <= 0 {
		t.Fatalf("command packet %v", cmd)
	}
	// Commanded forward but Gazebo says blocked: position must not advance.
	for range 20 {
		_, _ = peer.WriteToUDP(pose, from)
		time.Sleep(2 * time.Millisecond)
		s.Step(StepInterval.Seconds())
	}
	if e, _ := enu(s); e < 4.8 || e > 5.2 {
		t.Fatalf("integrated past the Gazebo pose: e=%v", e)
	}
	if h := s.Health().GetAdapters(); len(h) != 2 || !h[1].GetHealthy() {
		t.Fatalf("health %v", h)
	}

	// Bridge goes silent: after 2 s the sim integrates again and warns.
	run(s, 3)
	s.mu.Lock()
	e := s.e
	s.mu.Unlock()
	if e < 5.5 {
		t.Fatalf("no fallback integration: e=%v", e)
	}
	var lost bool
	for len(s.Events()) > 0 {
		if ev := <-s.Events(); ev.Code == "gazebo.pose_lost" {
			lost = true
		}
	}
	if !lost || s.Health().GetAdapters()[1].GetHealthy() {
		t.Fatal("expected gazebo.pose_lost and unhealthy gazebo adapter")
	}
}
