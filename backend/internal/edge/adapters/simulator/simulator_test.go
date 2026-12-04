package simulator

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/ansl/ground-control/backend/internal/geo"
	"github.com/ansl/ground-control/backend/internal/urp"
)

var home = geo.Point{Lat: 21.0288, Lng: 105.8525}

func newSim(t *testing.T, vt urpv1.VehicleType) *Sim {
	t.Helper()
	s, err := New(Config{RobotID: "sim-1", VehicleType: vt, Home: home, Seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func exec(t *testing.T, s *Sim, cmd *urpv1.CommandEnvelope) {
	t.Helper()
	if r := s.Execute(context.Background(), cmd); r.Status != urpv1.AckStatus_ACK_STATUS_APPLIED {
		t.Fatalf("%T: %v %s", cmd.GetCommand(), r.Reason, r.Message)
	}
}

func run(s *Sim, seconds float64) {
	for i := 0; i < int(seconds/StepInterval.Seconds()); i++ {
		s.Step(StepInterval.Seconds())
	}
}

func enu(s *Sim) (float64, float64) {
	st := s.State()
	return geo.ToENU(home, geo.Point{Lat: st.GetPosition().GetLatitudeDeg(), Lng: st.GetPosition().GetLongitudeDeg()})
}

func TestUGVDrivesNorthWhenHeadingNorth(t *testing.T) {
	s := newSim(t, urpv1.VehicleType_VEHICLE_TYPE_UGV) // heading 0 = north
	if err := s.ApplySetpoint(&urpv1.VelocitySetpoint{LinearMps: &urpv1.Vector3{X: 1}}); err == nil {
		t.Fatal("setpoint accepted while disarmed")
	}
	exec(t, s, &urpv1.CommandEnvelope{Command: &urpv1.CommandEnvelope_Arm{Arm: &urpv1.ArmCommand{}}})
	exec(t, s, &urpv1.CommandEnvelope{Command: &urpv1.CommandEnvelope_SetMode{SetMode: &urpv1.SetModeCommand{Mode: ModeManual}}})
	if err := s.ApplySetpoint(&urpv1.VelocitySetpoint{LinearMps: &urpv1.Vector3{X: 1}, AngularRadps: &urpv1.Vector3{}}); err != nil {
		t.Fatal(err)
	}
	run(s, 10)
	e, n := enu(s)
	if n < 8 || math.Abs(e) > 0.5 {
		t.Fatalf("after 10 s at 1 m/s north: e=%.2f n=%.2f", e, n)
	}
	if h := s.State().GetHeadingDeg(); h > 1 && h < 359 {
		t.Fatalf("heading drifted to %.2f", h)
	}
	s.Hold("test")
	run(s, 3)
	if st := s.State(); st.GetGroundSpeedMps() > 0.05 || st.GetMode().GetMode() != ModeHold {
		t.Fatalf("Hold did not stop: %.2f m/s, mode %s", st.GetGroundSpeedMps(), st.GetMode().GetMode())
	}
}

func mission(vt urpv1.VehicleType, items ...*urpv1.MissionItem) *urpv1.Mission {
	m := &urpv1.Mission{MissionId: "m1", Version: 1, VehicleType: vt, Items: items}
	m.Checksum = urp.MissionChecksum(m)
	return m
}

func wp(e, n, alt float64) *urpv1.MissionItem {
	p := geo.OffsetENU(home, e, n)
	return &urpv1.MissionItem{Kind: urpv1.MissionItemKind_MISSION_ITEM_KIND_WAYPOINT,
		Position: &urpv1.GeoPosition{LatitudeDeg: p.Lat, LongitudeDeg: p.Lng, AltitudeM: alt, AltitudeReference: urpv1.AltitudeReference_ALTITUDE_REFERENCE_REL_HOME}}
}

func drain(s *Sim) []string {
	var codes []string
	for {
		select {
		case e := <-s.Events():
			codes = append(codes, e.Code)
		default:
			return codes
		}
	}
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func TestUGVMissionCompletes(t *testing.T) {
	s := newSim(t, urpv1.VehicleType_VEHICLE_TYPE_UGV)
	m := mission(urpv1.VehicleType_VEHICLE_TYPE_UGV, wp(10, 10, 0), wp(20, 0, 0), &urpv1.MissionItem{Kind: urpv1.MissionItemKind_MISSION_ITEM_KIND_RETURN_HOME})
	tampered := mission(urpv1.VehicleType_VEHICLE_TYPE_UGV, wp(10, 10, 0))
	tampered.Checksum = "deadbeef"
	if _, err := s.StoreMission(tampered, "u0"); err == nil {
		t.Fatal("tampered mission accepted")
	}
	sum, err := s.StoreMission(m, "u1")
	if err != nil || sum != m.GetChecksum() {
		t.Fatalf("store: %v %s", err, sum)
	}
	start := &urpv1.CommandEnvelope{Command: &urpv1.CommandEnvelope_MissionStart{MissionStart: &urpv1.MissionStartCommand{MissionId: "m1", Version: 1, Checksum: sum}}}
	if r := s.Execute(context.Background(), start); r.Reason != urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED {
		t.Fatal("mission started while disarmed")
	}
	exec(t, s, &urpv1.CommandEnvelope{Command: &urpv1.CommandEnvelope_Arm{Arm: &urpv1.ArmCommand{}}})
	exec(t, s, start)
	run(s, 120)
	st := s.State()
	if st.GetMission().GetState() != urpv1.MissionRunState_MISSION_RUN_STATE_COMPLETED {
		t.Fatalf("mission state %v at index %d", st.GetMission().GetState(), st.GetMission().GetCurrentIndex())
	}
	if e, n := enu(s); math.Hypot(e, n) > 2 {
		t.Fatalf("did not return home: %.1f m away", math.Hypot(e, n))
	}
	codes := drain(s)
	for _, c := range []string{"mission.started", "mission.item_reached", "mission.completed"} {
		if !contains(codes, c) {
			t.Errorf("missing event %s in %v", c, codes)
		}
	}
}

func TestUAVTakeoffMissionLand(t *testing.T) {
	s := newSim(t, urpv1.VehicleType_VEHICLE_TYPE_UAV)
	takeoff := wp(0, 0, 15)
	takeoff.Kind = urpv1.MissionItemKind_MISSION_ITEM_KIND_TAKEOFF
	land := wp(30, 0, 0)
	land.Kind = urpv1.MissionItemKind_MISSION_ITEM_KIND_LAND
	m := mission(urpv1.VehicleType_VEHICLE_TYPE_UAV, takeoff, wp(30, 30, 20), land)
	sum, err := s.StoreMission(m, "u1")
	if err != nil {
		t.Fatal(err)
	}
	exec(t, s, &urpv1.CommandEnvelope{Command: &urpv1.CommandEnvelope_Arm{Arm: &urpv1.ArmCommand{}}})
	exec(t, s, &urpv1.CommandEnvelope{Command: &urpv1.CommandEnvelope_MissionStart{MissionStart: &urpv1.MissionStartCommand{MissionId: "m1", Version: 1, Checksum: sum}}})
	run(s, 8)
	if s.State().GetUav().GetAltitudeRelHomeM() < 5 {
		t.Fatalf("not climbing: %.1f m", s.State().GetUav().GetAltitudeRelHomeM())
	}
	if r := s.Execute(context.Background(), &urpv1.CommandEnvelope{Command: &urpv1.CommandEnvelope_Disarm{Disarm: &urpv1.DisarmCommand{}}}); r.Status == urpv1.AckStatus_ACK_STATUS_APPLIED {
		t.Fatal("disarmed in flight")
	}
	run(s, 120)
	st := s.State()
	if st.GetUav().GetLandedState() != urpv1.LandedState_LANDED_STATE_ON_GROUND || st.GetMode().GetArmed() {
		t.Fatalf("expected landed+disarmed, got %v armed=%v alt=%.1f", st.GetUav().GetLandedState(), st.GetMode().GetArmed(), st.GetUav().GetAltitudeRelHomeM())
	}
	if st.GetMission().GetState() != urpv1.MissionRunState_MISSION_RUN_STATE_COMPLETED {
		t.Fatalf("mission %v", st.GetMission().GetState())
	}
}

func TestGPSDropoutAndStateValidity(t *testing.T) {
	s, _ := New(Config{RobotID: "sim-2", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_USV, Home: home,
		GPSDropoutEvery: 10e9, GPSDropoutDuration: 2e9})
	seenInvalid := false
	for i := 0; i < 220; i++ {
		s.Step(0.05)
		st := s.State()
		st.Header = &urpv1.Header{RobotId: "sim-2", SourceTimeUnixNs: 1}
		if err := urp.ValidateState(st, "sim-2"); err != nil {
			t.Fatalf("simulator produced invalid state: %v", err)
		}
		if !st.GetPositionValid() {
			seenInvalid = true
		}
	}
	if !seenInvalid {
		t.Fatal("GPS dropout never happened")
	}
}

func TestEstopBlocksMotion(t *testing.T) {
	s := newSim(t, urpv1.VehicleType_VEHICLE_TYPE_UGV)
	exec(t, s, &urpv1.CommandEnvelope{Command: &urpv1.CommandEnvelope_Arm{Arm: &urpv1.ArmCommand{}}})
	exec(t, s, &urpv1.CommandEnvelope{Command: &urpv1.CommandEnvelope_SetMode{SetMode: &urpv1.SetModeCommand{Mode: ModeManual}}})
	_ = s.ApplySetpoint(&urpv1.VelocitySetpoint{LinearMps: &urpv1.Vector3{X: 2}, AngularRadps: &urpv1.Vector3{}})
	s.SetEstop(true)
	run(s, 3)
	if v := s.State().GetGroundSpeedMps(); v > 0.05 {
		t.Fatalf("moving at %.2f m/s with e-stop engaged", v)
	}
}

func TestBatteryChargesWhenDisarmedAndStationary(t *testing.T) {
	s, err := New(Config{RobotID: "sim-1", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV, Home: home,
		InitialBattery: 20, ChargeRate: 1, ChargeLimit: 50})
	if err != nil {
		t.Fatal(err)
	}
	run(s, 10)
	if b := s.State().GetBattery().GetPercent(); b < 29 || b > 31 {
		t.Fatalf("after 10 s at 1 %%/s from 20 %%: battery %.2f", b)
	}
	run(s, 60)
	if b := s.State().GetBattery().GetPercent(); b != 50 {
		t.Fatalf("charge limit not respected: %.2f", b)
	}

	// Armed: no charging, normal drain.
	exec(t, s, &urpv1.CommandEnvelope{Command: &urpv1.CommandEnvelope_Arm{Arm: &urpv1.ArmCommand{}}})
	run(s, 10)
	if b := s.State().GetBattery().GetPercent(); b >= 50 {
		t.Fatalf("battery charged while armed: %.2f", b)
	}
}

func TestBatteryDoesNotChargeByDefault(t *testing.T) {
	s, err := New(Config{RobotID: "sim-1", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV, Home: home, InitialBattery: 20})
	if err != nil {
		t.Fatal(err)
	}
	run(s, 10)
	if b := s.State().GetBattery().GetPercent(); b >= 20 {
		t.Fatalf("charged without ChargeRate: %.2f", b)
	}
}

func TestUAVChargesOnlyWhenLanded(t *testing.T) {
	s, err := New(Config{RobotID: "sim-1", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UAV, Home: home,
		InitialBattery: 60, ChargeRate: 1})
	if err != nil {
		t.Fatal(err)
	}
	run(s, 5)
	if b := s.State().GetBattery().GetPercent(); b < 64 {
		t.Fatalf("landed+disarmed UAV did not charge: %.2f", b)
	}
	s.mu.Lock()
	s.landed, s.u = false, 10 // airborne and disarmed (e.g. failsafe glide): must not charge
	s.mu.Unlock()
	before := s.State().GetBattery().GetPercent()
	s.Step(StepInterval.Seconds())
	if b := s.State().GetBattery().GetPercent(); b > before {
		t.Fatalf("airborne UAV charged: %.4f -> %.4f", before, b)
	}
}

func TestAIModePausesRunningMission(t *testing.T) {
	s := newSim(t, urpv1.VehicleType_VEHICLE_TYPE_UGV)
	m := mission(urpv1.VehicleType_VEHICLE_TYPE_UGV, wp(30, 0, 0), wp(60, 0, 0))
	sum, err := s.StoreMission(m, "u-ai")
	if err != nil {
		t.Fatal(err)
	}
	mode := func(m urpv1.OperatingMode) *urpv1.CommandEnvelope {
		return &urpv1.CommandEnvelope{Command: &urpv1.CommandEnvelope_SetOperatingMode{SetOperatingMode: &urpv1.SetOperatingModeCommand{Mode: m}}}
	}
	exec(t, s, &urpv1.CommandEnvelope{Command: &urpv1.CommandEnvelope_Arm{Arm: &urpv1.ArmCommand{}}})
	exec(t, s, mode(urpv1.OperatingMode_OPERATING_MODE_MISSION))
	exec(t, s, &urpv1.CommandEnvelope{Command: &urpv1.CommandEnvelope_MissionStart{MissionStart: &urpv1.MissionStartCommand{MissionId: "m1", Version: 1, Checksum: sum}}})
	run(s, 2)
	exec(t, s, mode(urpv1.OperatingMode_OPERATING_MODE_AI))
	st := s.State()
	if st.GetMode().GetOperatingMode() != urpv1.OperatingMode_OPERATING_MODE_AI {
		t.Fatalf("operating mode %v, want AI", st.GetMode().GetOperatingMode())
	}
	if st.GetMission().GetState() != urpv1.MissionRunState_MISSION_RUN_STATE_PAUSED {
		t.Fatalf("mission %v, want PAUSED", st.GetMission().GetState())
	}
}

func detectEvents(s *Sim) (n int, last adapter.Event) {
	for {
		select {
		case ev := <-s.Events():
			if ev.Code == "detection.found" {
				n++
				last = ev
			}
		default:
			return
		}
	}
}

func TestDetectOncePerTargetWithinRadius(t *testing.T) {
	near := geo.OffsetENU(home, 5, 0)
	far := geo.OffsetENU(home, 500, 0)
	mk := func(detects bool) *Sim {
		s, err := New(Config{RobotID: "sim-1", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV, Home: home, Seed: 1, Detects: detects,
			Targets: []Target{{ID: "t1", Label: "person", Lat: near.Lat, Lon: near.Lng}, {ID: "t2", Label: "person", Lat: far.Lat, Lon: far.Lng}}})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := mk(true)
	run(s, 1)
	run(s, 1)
	n, ev := detectEvents(s)
	if n != 1 || ev.Attributes["target_id"] != "t1" || ev.Attributes["confidence"] != "0.90" || ev.Category != urpv1.EventCategory_EVENT_CATEGORY_MISSION {
		t.Fatalf("want one t1 detection, got n=%d %+v", n, ev)
	}
	if ev.Attributes["lat"] != fmt.Sprintf("%.7f", near.Lat) {
		t.Fatalf("lat attr %q", ev.Attributes["lat"])
	}
	s = mk(false)
	run(s, 1)
	if n, _ := detectEvents(s); n != 0 {
		t.Fatalf("non-detecting robot emitted %d", n)
	}
}

func TestObstacleReportedOnceWithinMapRadius(t *testing.T) {
	box := func(e, n float64) [][2]float64 {
		var out [][2]float64
		for _, c := range [][2]float64{{e, n}, {e + 20, n}, {e + 20, n + 20}, {e, n + 20}} {
			p := geo.OffsetENU(home, c[0], c[1])
			out = append(out, [2]float64{p.Lat, p.Lng})
		}
		return out
	}
	s, err := New(Config{RobotID: "sim-1", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UAV, Home: home, Seed: 1, Detects: true,
		Obstacles: []Obstacle{{ID: "near", Polygon: box(20, -10)}, {ID: "far", Polygon: box(300, 0)}}})
	if err != nil {
		t.Fatal(err)
	}
	run(s, 1)
	run(s, 1)
	var got []adapter.Event
	for len(s.Events()) > 0 {
		if ev := <-s.Events(); ev.Code == "obstacle.found" {
			got = append(got, ev)
		}
	}
	if len(got) != 1 || got[0].Attributes["obstacle_id"] != "near" || strings.Count(got[0].Attributes["polygon"], ";") != 3 {
		t.Fatalf("want one 'near' obstacle with 4 vertices, got %+v", got)
	}
	if d := polygonDistance(home, box(-10, -10)); d != 0 {
		t.Fatalf("inside distance %v", d)
	}
	if d := polygonDistance(home, box(20, -10)); math.Abs(d-20) > 0.1 {
		t.Fatalf("edge distance %v, want 20", d)
	}
}
