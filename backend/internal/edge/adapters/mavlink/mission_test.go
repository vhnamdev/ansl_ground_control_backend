package mavlink

import (
	"context"
	"log/slog"
	"math"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bluenviron/gomavlib/v3"
	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/ansl/ground-control/backend/internal/edge/adapters/mavlink/fakepx4"
	"github.com/ansl/ground-control/backend/internal/edge/rcmode"
	"github.com/ansl/ground-control/backend/internal/urp"
)

func freeUDP(t *testing.T) string {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := pc.LocalAddr().String()
	pc.Close()
	return addr
}

// rig runs an adapter (listening on UDP) against a fake PX4 sending to it.
type rig struct {
	a   *Adapter
	px4 *fakepx4.PX4
}

func newRig(t *testing.T, cfg Config, fo fakepx4.Options) *rig {
	t.Helper()
	addr := freeUDP(t)
	cfg.RobotID, cfg.VehicleType = "ugv-201", urpv1.VehicleType_VEHICLE_TYPE_UGV
	cfg.Endpoint, cfg.Heartbeat, cfg.Log = "udp://"+addr, HeartbeatOff, slog.New(slog.DiscardHandler)
	a := New(cfg)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = a.Run(ctx); close(done) }()
	fo.Endpoint = gomavlib.EndpointUDPClient{Address: addr}
	if fo.StepEvery == 0 {
		fo.StepEvery = 300 * time.Millisecond
	}
	fo.Lat, fo.Lng = 21.03, 105.85
	px4, err := fakepx4.New(fo)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { px4.Close(); cancel(); <-done })
	waitFor(t, 5*time.Second, "autopilot heartbeat", func() bool { return a.State() != nil })
	return &rig{a: a, px4: px4}
}

func waitFor(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out after %s waiting for %s", d, what)
}

func testMission() *urpv1.Mission {
	wp := func(e, n float64) *urpv1.MissionItem {
		return &urpv1.MissionItem{Kind: urpv1.MissionItemKind_MISSION_ITEM_KIND_WAYPOINT,
			Position: &urpv1.GeoPosition{LatitudeDeg: 21.03 + n/111_320, LongitudeDeg: 105.85 + e/104_000}}
	}
	m := &urpv1.Mission{MissionId: "m-1", Version: 3, Name: "test", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV,
		Items:    []*urpv1.MissionItem{wp(5, 0), wp(5, 5), wp(0, 5), {Kind: urpv1.MissionItemKind_MISSION_ITEM_KIND_RETURN_HOME}},
		Defaults: &urpv1.MissionDefaults{SpeedMps: 1, AcceptanceRadiusM: 2}}
	m.Checksum = urp.MissionChecksum(m)
	return m
}

func envelope(cmd any) *urpv1.CommandEnvelope {
	e := &urpv1.CommandEnvelope{CommandId: "c", RobotId: "ugv-201"}
	switch c := cmd.(type) {
	case *urpv1.SetOperatingModeCommand:
		e.Command = &urpv1.CommandEnvelope_SetOperatingMode{SetOperatingMode: c}
	case *urpv1.MissionStartCommand:
		e.Command = &urpv1.CommandEnvelope_MissionStart{MissionStart: c}
	case *urpv1.MissionPauseCommand:
		e.Command = &urpv1.CommandEnvelope_MissionPause{MissionPause: c}
	case *urpv1.MissionResumeCommand:
		e.Command = &urpv1.CommandEnvelope_MissionResume{MissionResume: c}
	case *urpv1.MissionAbortCommand:
		e.Command = &urpv1.CommandEnvelope_MissionAbort{MissionAbort: c}
	}
	return e
}

func start(m *urpv1.Mission) *urpv1.CommandEnvelope {
	return envelope(&urpv1.MissionStartCommand{MissionId: m.GetMissionId(), Version: m.GetVersion(), Checksum: m.GetChecksum()})
}

func missionMode() *urpv1.CommandEnvelope {
	return envelope(&urpv1.SetOperatingModeCommand{Mode: urpv1.OperatingMode_OPERATING_MODE_MISSION})
}

func TestParseControlMode(t *testing.T) {
	for in, want := range map[string]ControlMode{"": ControlOff, "off": ControlOff, "mission": ControlMission, "MISSION": ControlMission} {
		if got, err := ParseControlMode(in); err != nil || got != want {
			t.Errorf("ParseControlMode(%q) = %v, %v", in, got, err)
		}
	}
	if _, err := ParseControlMode("offboard"); err == nil {
		t.Error("offboard must be refused (not implemented, not gated)")
	}
}

// Default config: nothing declared, nothing written except (optionally) the
// companion heartbeat.
func TestControlOffDeclaresNothingAndWritesNothing(t *testing.T) {
	a := New(Config{RobotID: "ugv-t", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV, Endpoint: "udp://:0"})
	if c := a.Capabilities(); len(c.GetControls()) != 0 || c.GetMissions().GetSupported() {
		t.Fatalf("ControlOff declares %v", c)
	}
	if _, err := a.StoreMission(testMission(), "u"); err != ErrReadOnly {
		t.Fatalf("StoreMission: %v", err)
	}
	if r := a.Execute(context.Background(), start(testMission())); r.Status == urpv1.AckStatus_ACK_STATUS_APPLIED || r.Status == urpv1.AckStatus_ACK_STATUS_ACCEPTED {
		t.Fatalf("Execute in ControlOff: %+v", r)
	}

	addr := freeUDP(t)
	peer := &gomavlib.Node{Endpoints: []gomavlib.EndpointConf{gomavlib.EndpointUDPServer{Address: addr}},
		Dialect: common.Dialect, OutVersion: gomavlib.V2, OutSystemID: 1, HeartbeatDisable: true}
	if err := peer.Initialize(); err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	b := New(Config{RobotID: "ugv-t", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV, Endpoint: "udp-client://" + addr,
		Heartbeat: HeartbeatOn, Log: slog.New(slog.DiscardHandler)})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = b.Run(ctx); close(done) }()
	b.Hold("test")
	deadline := time.After(3 * time.Second)
	for {
		select {
		case <-deadline:
			cancel()
			<-done
			return
		case e := <-peer.Events():
			if f, ok := e.(*gomavlib.EventFrame); ok {
				if _, hb := f.Message().(*common.MessageHeartbeat); !hb {
					t.Fatalf("ControlOff transmitted %T", f.Message())
				}
			}
		}
	}
}

func TestMissionRoundTrip(t *testing.T) {
	r := newRig(t, Config{Control: ControlMission}, fakepx4.Options{})
	caps := r.a.Capabilities()
	if !caps.GetMissions().GetSupported() || len(caps.GetControls()) == 0 {
		t.Fatalf("ControlMission caps: %v", caps)
	}
	for _, c := range caps.GetControls() {
		if c.GetKind() == urpv1.CommandKind_COMMAND_KIND_ARM || c.GetKind() == urpv1.CommandKind_COMMAND_KIND_VELOCITY_SETPOINT {
			t.Fatalf("%s must not be declared", c.GetKind())
		}
	}
	m := testMission()
	sum, err := r.a.StoreMission(m, "up-1")
	if err != nil {
		t.Fatal(err)
	}
	if sum != m.GetChecksum() {
		t.Fatalf("checksum %s, want %s", sum, m.GetChecksum())
	}
	stored := r.px4.Items()
	if len(stored) < len(m.GetItems()) || stored[len(stored)-1].Command != common.MAV_CMD_NAV_RETURN_TO_LAUNCH {
		t.Fatalf("PX4 stored %d items: %+v", len(stored), stored)
	}
	if res := r.a.Execute(context.Background(), missionMode()); res.Status != urpv1.AckStatus_ACK_STATUS_APPLIED {
		t.Fatalf("Mission mode: %+v", res)
	}
	if res := r.a.Execute(context.Background(), start(m)); res.Status != urpv1.AckStatus_ACK_STATUS_REJECTED || res.Message != "vehicle disarmed" {
		t.Fatalf("start disarmed: %+v", res)
	}
	r.px4.SetArmed(true)
	waitFor(t, 3*time.Second, "armed", func() bool { return r.a.State().GetMode().GetArmed() })
	if res := r.a.Execute(context.Background(), start(m)); res.Status != urpv1.AckStatus_ACK_STATUS_APPLIED {
		t.Fatalf("start: %+v", res)
	}
	waitFor(t, 3*time.Second, "AUTO.MISSION and progress", func() bool {
		st := r.a.State()
		return st.GetMode().GetMode() == "AUTO" && st.GetMission().GetCurrentIndex() >= 1 &&
			st.GetMission().GetState() == urpv1.MissionRunState_MISSION_RUN_STATE_ACTIVE
	})
	if res := r.a.Execute(context.Background(), envelope(&urpv1.MissionPauseCommand{})); res.Status != urpv1.AckStatus_ACK_STATUS_APPLIED {
		t.Fatalf("pause: %+v", res)
	}
	if r.px4.Mode() != fakepx4.ModeLoiter || r.a.State().GetMission().GetState() != urpv1.MissionRunState_MISSION_RUN_STATE_PAUSED {
		t.Fatalf("after pause: px4 mode %#x, state %v", r.px4.Mode(), r.a.State().GetMission())
	}
	if res := r.a.Execute(context.Background(), envelope(&urpv1.MissionResumeCommand{})); res.Status != urpv1.AckStatus_ACK_STATUS_APPLIED {
		t.Fatalf("resume: %+v", res)
	}
	waitFor(t, 5*time.Second, "mission completed", func() bool {
		return r.a.State().GetMission().GetState() == urpv1.MissionRunState_MISSION_RUN_STATE_COMPLETED
	})
}

func TestUploadInterruptedLeavesNoFalseChecksum(t *testing.T) {
	for name, fo := range map[string]fakepx4.Options{"error at item 2": {FailAtItem: 2}, "silent after 1 item": {DropAckAfter: 1}} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, Config{Control: ControlMission}, fo)
			m := testMission()
			if _, err := r.a.StoreMission(m, "up-x"); err == nil {
				t.Fatal("interrupted upload reported success")
			}
			r.px4.SetArmed(true)
			r.a.Execute(context.Background(), missionMode())
			res := r.a.Execute(context.Background(), start(m))
			if res.Status != urpv1.AckStatus_ACK_STATUS_REJECTED || !strings.Contains(res.Message, "no mission stored") {
				t.Fatalf("start after failed upload: %+v", res)
			}
			if r.px4.Mode() == fakepx4.ModeMission {
				t.Fatal("PX4 was switched to AUTO.MISSION")
			}
		})
	}
}

func TestMissionRefusedWhenManualOrDisarmed(t *testing.T) {
	rule, _ := rcmode.Parse("ch5<1300&&ch8>1700")
	rc := []uint16{1500, 1500, 1000, 1500, 1000, 1500, 1500, 1900}
	r := newRig(t, Config{Control: ControlMission, RCManual: rule}, fakepx4.Options{RC: rc})
	m := testMission()
	if _, err := r.a.StoreMission(m, "up-2"); err != nil {
		t.Fatal(err)
	}
	r.px4.SetArmed(true)
	waitFor(t, 3*time.Second, "RC manual", func() bool {
		return r.a.State().GetMode().GetOperatingMode() == urpv1.OperatingMode_OPERATING_MODE_MANUAL
	})
	if res := r.a.Execute(context.Background(), missionMode()); res.Status != urpv1.AckStatus_ACK_STATUS_REJECTED || res.Message != "RC manual mode is active" {
		t.Fatalf("Mission mode while RC manual: %+v", res)
	}
	if res := r.a.Execute(context.Background(), start(m)); res.Status != urpv1.AckStatus_ACK_STATUS_REJECTED || res.Message != "RC manual mode is active" {
		t.Fatalf("start while RC manual: %+v", res)
	}
	// Hold never takes the vehicle from the RC pilot.
	r.a.Hold("lease lost")
	time.Sleep(300 * time.Millisecond)
	if r.px4.Mode() != fakepx4.ModeManual {
		t.Fatalf("Hold changed PX4 mode to %#x while the RC pilot drives", r.px4.Mode())
	}
	r.px4.SetRC([]uint16{1500, 1500, 1000, 1500, 1900, 1500, 1500, 1100})
	waitFor(t, 3*time.Second, "RC released", func() bool {
		return r.a.State().GetMode().GetOperatingMode() != urpv1.OperatingMode_OPERATING_MODE_MANUAL
	})
	r.px4.SetArmed(false)
	waitFor(t, 3*time.Second, "disarmed", func() bool { return !r.a.State().GetMode().GetArmed() })
	r.a.Execute(context.Background(), missionMode())
	if res := r.a.Execute(context.Background(), start(m)); res.Status != urpv1.AckStatus_ACK_STATUS_REJECTED || res.Message != "vehicle disarmed" {
		t.Fatalf("start disarmed: %+v", res)
	}
}

// ugv-201's mode selector is CH7/CH8 (measured 2026-11-21): manual = CH7 high
// + CH8 low, mission = CH7 low + CH8 high. PX4 itself does not read CH7/CH8,
// so flipping to manual during a mission must make the edge hand PX4 back to
// MANUAL, or the mission would keep driving.
func TestRCManualTakesPX4OutOfAuto(t *testing.T) {
	rule, _ := rcmode.Parse("ch7>1700&&ch8<1300")
	missionPos := []uint16{1500, 1500, 1500, 1500, 2005, 1494, 982, 2005}
	manualPos := []uint16{1500, 1500, 1500, 1500, 2005, 1494, 2005, 982}
	r := newRig(t, Config{Control: ControlMission, RCManual: rule}, fakepx4.Options{RC: missionPos, StepEvery: 5 * time.Second})
	m := testMission()
	if _, err := r.a.StoreMission(m, "up-rc"); err != nil {
		t.Fatal(err)
	}
	r.px4.SetArmed(true)
	waitFor(t, 3*time.Second, "armed", func() bool { return r.a.State().GetMode().GetArmed() })
	r.a.Execute(context.Background(), missionMode())
	if res := r.a.Execute(context.Background(), start(m)); res.Status != urpv1.AckStatus_ACK_STATUS_APPLIED {
		t.Fatalf("start: %+v", res)
	}
	if r.px4.Mode() != fakepx4.ModeMission {
		t.Fatalf("px4 mode %#x, want AUTO.MISSION", r.px4.Mode())
	}
	r.px4.SetRC(manualPos)
	waitFor(t, 3*time.Second, "PX4 back in MANUAL", func() bool { return r.px4.Mode() == fakepx4.ModeManual })
	waitFor(t, 3*time.Second, "GCS sees MANUAL and a paused mission", func() bool {
		st := r.a.State()
		return st.GetMode().GetOperatingMode() == urpv1.OperatingMode_OPERATING_MODE_MANUAL &&
			st.GetMission().GetState() == urpv1.MissionRunState_MISSION_RUN_STATE_PAUSED
	})
}

// Read-only (ControlOff) never writes, even when the RC says manual.
func TestRCManualNeverWritesWhenControlOff(t *testing.T) {
	rule, _ := rcmode.Parse("ch7>1700&&ch8<1300")
	manualPos := []uint16{1500, 1500, 1500, 1500, 2005, 1494, 2005, 982}
	r := newRig(t, Config{RCManual: rule}, fakepx4.Options{RC: manualPos})
	r.px4.SetMode(fakepx4.ModeMission) // e.g. started from QGC
	time.Sleep(1500 * time.Millisecond)
	if r.px4.Mode() != fakepx4.ModeMission {
		t.Fatal("read-only adapter changed the PX4 mode")
	}
}

// The takeover reacts to the selector being FLIPPED to manual, never fights
// the pilot: selector already on manual + PX4 HOLD chosen with the PX4 mode
// switch (CH6) stays HOLD.
func TestRCManualDoesNotFightPX4ModeSwitch(t *testing.T) {
	rule, _ := rcmode.Parse("ch7>1700&&ch8<1300")
	manualPos := []uint16{1500, 1500, 1500, 1500, 2005, 982, 2005, 982}
	r := newRig(t, Config{Control: ControlMission, RCManual: rule}, fakepx4.Options{RC: manualPos})
	time.Sleep(500 * time.Millisecond)
	r.px4.SetMode(fakepx4.ModeLoiter) // pilot: CH6 -> HOLD
	time.Sleep(2500 * time.Millisecond)
	if r.px4.Mode() != fakepx4.ModeLoiter {
		t.Fatalf("edge overrode the pilot's PX4 mode: %#x", r.px4.Mode())
	}
}

// ---- RC selects every mode (user decision A, 2026-11-21) ----

var (
	ugv201Manual  = []uint16{1500, 1500, 1500, 1500, 2005, 1494, 2005, 982}
	ugv201Mission = []uint16{1500, 1500, 1500, 1500, 2005, 1494, 982, 2005}
	ugv201AI      = []uint16{1500, 1500, 1500, 1500, 2005, 1494, 982, 982}
)

func rcSelectConfig(t *testing.T) Config {
	t.Helper()
	man, _ := rcmode.Parse("ch7>1700&&ch8<1300")
	mis, _ := rcmode.Parse("ch7<1300&&ch8>1700")
	ai, _ := rcmode.Parse("ch7<1300&&ch8<1300")
	return Config{Control: ControlMission, RCManual: man, RCMission: mis, RCAI: ai}
}

func TestRCSelectsEveryMode(t *testing.T) {
	r := newRig(t, rcSelectConfig(t), fakepx4.Options{RC: ugv201AI})
	op := func() urpv1.OperatingMode { return r.a.State().GetMode().GetOperatingMode() }
	waitFor(t, 3*time.Second, "AI", func() bool { return op() == urpv1.OperatingMode_OPERATING_MODE_AI })
	r.px4.SetRC(ugv201Mission)
	waitFor(t, 3*time.Second, "MISSION", func() bool { return op() == urpv1.OperatingMode_OPERATING_MODE_MISSION })
	r.px4.SetRC(ugv201Manual)
	waitFor(t, 3*time.Second, "MANUAL", func() bool { return op() == urpv1.OperatingMode_OPERATING_MODE_MANUAL })
	// The web cannot pick a mode on this robot.
	for _, c := range r.a.Capabilities().GetControls() {
		if c.GetKind() == urpv1.CommandKind_COMMAND_KIND_SET_OPERATING_MODE {
			t.Fatal("SET_OPERATING_MODE declared although the RC selects the mode")
		}
	}
	if res := r.a.Execute(context.Background(), missionMode()); res.Status != urpv1.AckStatus_ACK_STATUS_REJECTED ||
		res.Message != "the operating mode is selected with the RC switch" {
		t.Fatalf("web mode change: %+v", res)
	}
}

func TestUploadRefusedWhileDrivingItself(t *testing.T) {
	r := newRig(t, rcSelectConfig(t), fakepx4.Options{RC: ugv201Mission})
	r.px4.SetArmed(true)
	r.px4.SetMode(fakepx4.ModeMission)
	waitFor(t, 3*time.Second, "armed in AUTO", func() bool {
		m := r.a.State().GetMode()
		return m.GetArmed() && m.GetMode() == "AUTO"
	})
	_, err := r.a.StoreMission(testMission(), "up-busy")
	if err == nil || !strings.Contains(err.Error(), "driving itself") {
		t.Fatalf("upload while driving itself: %v", err)
	}
	if len(r.px4.Items()) != 0 {
		t.Fatal("mission reached PX4")
	}
}

// Flipping the RC to Mission (armed) makes PX4 run the stored mission on its
// own; the GCS must see it as running.
func TestRCMissionPositionRunsStoredMission(t *testing.T) {
	r := newRig(t, rcSelectConfig(t), fakepx4.Options{RC: ugv201Manual})
	m := testMission()
	if _, err := r.a.StoreMission(m, "up-rc2"); err != nil {
		t.Fatal(err)
	}
	r.px4.SetArmed(true)
	r.px4.SetRC(ugv201Mission)
	r.px4.SetMode(fakepx4.ModeMission) // PX4's own RC mode mapping
	waitFor(t, 3*time.Second, "mission ACTIVE", func() bool {
		return r.a.State().GetMission().GetState() == urpv1.MissionRunState_MISSION_RUN_STATE_ACTIVE
	})
	r.px4.SetRC(ugv201Manual)
	r.px4.SetMode(fakepx4.ModeManual)
	waitFor(t, 3*time.Second, "mission PAUSED", func() bool {
		return r.a.State().GetMission().GetState() == urpv1.MissionRunState_MISSION_RUN_STATE_PAUSED
	})
}

// With only the RC manual rule configured, the web chooses Mission and AI.
// AI is a mode of its own (the UGV's AI stack drives, not a PX4 mission): a
// running PX4 mission stops and holds when AI is selected.
func TestWebSelectsAIModeAndStopsMission(t *testing.T) {
	rule, _ := rcmode.Parse("ch7>1700&&ch8<1300")
	away := []uint16{1500, 1500, 1500, 1500, 2005, 1494, 982, 982}
	r := newRig(t, Config{Control: ControlMission, RCManual: rule}, fakepx4.Options{RC: away, StepEvery: 5 * time.Second})
	m := testMission()
	if _, err := r.a.StoreMission(m, "up-ai"); err != nil {
		t.Fatal(err)
	}
	r.px4.SetArmed(true)
	waitFor(t, 3*time.Second, "armed", func() bool { return r.a.State().GetMode().GetArmed() })
	if res := r.a.Execute(context.Background(), missionMode()); res.Status != urpv1.AckStatus_ACK_STATUS_APPLIED {
		t.Fatalf("Mission mode from the web: %+v", res)
	}
	if res := r.a.Execute(context.Background(), start(m)); res.Status != urpv1.AckStatus_ACK_STATUS_APPLIED {
		t.Fatalf("start: %+v", res)
	}
	ai := envelope(&urpv1.SetOperatingModeCommand{Mode: urpv1.OperatingMode_OPERATING_MODE_AI})
	if res := r.a.Execute(context.Background(), ai); res.Status != urpv1.AckStatus_ACK_STATUS_APPLIED {
		t.Fatalf("AI mode from the web: %+v", res)
	}
	if r.px4.Mode() != fakepx4.ModeLoiter {
		t.Fatalf("px4 mode %#x after AI, want AUTO.LOITER (hold)", r.px4.Mode())
	}
	waitFor(t, 3*time.Second, "GCS sees AI and a paused mission", func() bool {
		st := r.a.State()
		return st.GetMode().GetOperatingMode() == urpv1.OperatingMode_OPERATING_MODE_AI &&
			st.GetMission().GetState() == urpv1.MissionRunState_MISSION_RUN_STATE_PAUSED
	})
}

func setParam(name string, v float64) *urpv1.CommandEnvelope {
	return &urpv1.CommandEnvelope{CommandId: "c", RobotId: "ugv-201",
		Command: &urpv1.CommandEnvelope_SetParameter{SetParameter: &urpv1.SetParameterCommand{Name: name, Value: v}}}
}

// The adapter lists the tuning parameters the autopilot actually has (read
// back from PX4) and changes them only while disarmed and within range.
func TestTuningParameters(t *testing.T) {
	r := newRig(t, Config{Control: ControlMission}, fakepx4.Options{
		Params: map[string]float32{"RO_SPEED_LIM": 1.5, "RO_YAW_RATE_LIM": 90}})
	params := func() map[string]*urpv1.ParameterValue {
		out := map[string]*urpv1.ParameterValue{}
		for _, p := range r.a.State().GetParameters() {
			out[p.GetName()] = p
		}
		return out
	}
	waitFor(t, 8*time.Second, "parameters read from PX4", func() bool { return len(params()) == 2 })
	sp := params()["RO_SPEED_LIM"]
	if sp.GetValue() != 1.5 || sp.GetLabel() != "Max speed" || sp.GetUnit() != "m/s" || sp.GetMax() <= sp.GetMin() {
		t.Fatalf("speed limit %v", sp)
	}
	if !slices.ContainsFunc(r.a.Capabilities().GetControls(), func(c *urpv1.ControlCapability) bool {
		return c.GetKind() == urpv1.CommandKind_COMMAND_KIND_SET_PARAMETER
	}) {
		t.Fatal("SET_PARAMETER not declared")
	}
	ctx := context.Background()
	if res := r.a.Execute(ctx, setParam("RO_SPEED_LIM", 0.8)); res.Status != urpv1.AckStatus_ACK_STATUS_APPLIED {
		t.Fatalf("set speed: %+v", res)
	}
	if got := r.px4.Param("RO_SPEED_LIM"); got != 0.8 {
		t.Fatalf("PX4 holds %v", got)
	}
	if v := params()["RO_SPEED_LIM"].GetValue(); math.Abs(v-0.8) > 1e-6 {
		t.Fatalf("state shows %v", v)
	}
	for _, tc := range []struct {
		env  *urpv1.CommandEnvelope
		want string
	}{
		{setParam("RO_SPEED_LIM", 50), "RO_SPEED_LIM must be between"},
		{setParam("COM_ARM_WO_GPS", 1), "COM_ARM_WO_GPS is not a tuning parameter of this robot"},
	} {
		if res := r.a.Execute(ctx, tc.env); res.Status != urpv1.AckStatus_ACK_STATUS_REJECTED || !strings.HasPrefix(res.Message, tc.want) {
			t.Errorf("%v: %+v", tc.env.GetSetParameter(), res)
		}
	}
	r.px4.SetArmed(true)
	waitFor(t, 3*time.Second, "armed", func() bool { return r.a.State().GetMode().GetArmed() })
	if res := r.a.Execute(ctx, setParam("RO_SPEED_LIM", 1)); res.Status != urpv1.AckStatus_ACK_STATUS_REJECTED {
		t.Fatalf("set while armed: %+v", res)
	}
	if got := r.px4.Param("RO_SPEED_LIM"); got != 0.8 {
		t.Fatalf("PX4 changed while armed: %v", got)
	}
}

func compassCal(cancel bool) *urpv1.CommandEnvelope {
	return &urpv1.CommandEnvelope{CommandId: "c", RobotId: "ugv-201",
		Command: &urpv1.CommandEnvelope_CompassCalibration{CompassCalibration: &urpv1.CompassCalibrationCommand{Cancel: cancel}}}
}

// Start sends PREFLIGHT_CALIBRATION with only param2 (mag) set, cancel sends
// zeros, and PX4's [cal] STATUSTEXT lines become calibration.* events.
func TestCompassCalibration(t *testing.T) {
	r := newRig(t, Config{Control: ControlMission}, fakepx4.Options{})
	if !slices.ContainsFunc(r.a.Capabilities().GetControls(), func(c *urpv1.ControlCapability) bool {
		return c.GetKind() == urpv1.CommandKind_COMMAND_KIND_COMPASS_CALIBRATION
	}) {
		t.Fatal("COMPASS_CALIBRATION not declared with control enabled")
	}
	ro := newRig(t, Config{}, fakepx4.Options{})
	for _, c := range ro.a.Capabilities().GetControls() {
		if c.GetKind() == urpv1.CommandKind_COMMAND_KIND_COMPASS_CALIBRATION {
			t.Fatal("telemetry-only adapter declares COMPASS_CALIBRATION")
		}
	}
	waitFor(t, 8*time.Second, "heartbeat", func() bool { return r.a.State().GetMode().GetMode() != "" })
	ctx := context.Background()
	if res := r.a.Execute(ctx, compassCal(false)); res.Status != urpv1.AckStatus_ACK_STATUS_ACCEPTED {
		t.Fatalf("start: %+v", res)
	}
	if res := r.a.Execute(ctx, compassCal(true)); res.Status != urpv1.AckStatus_ACK_STATUS_APPLIED {
		t.Fatalf("cancel: %+v", res)
	}
	cmds := r.px4.CalibrationCommands()
	if len(cmds) != 2 || cmds[0].Command != common.MAV_CMD_PREFLIGHT_CALIBRATION || cmds[0].Param2 != 1 ||
		cmds[0].Param1 != 0 || cmds[0].Param3 != 0 || cmds[0].Param4 != 0 || cmds[0].Param5 != 0 || cmds[0].Param6 != 0 || cmds[0].Param7 != 0 {
		t.Fatalf("start command %+v", cmds)
	}
	if c := cmds[1]; c.Param1 != 0 || c.Param2 != 0 || c.Param3 != 0 || c.Param4 != 0 || c.Param5 != 0 || c.Param6 != 0 || c.Param7 != 0 {
		t.Fatalf("cancel must be all zeros: %+v", c)
	}
	for _, line := range []string{"[cal] calibration started: 2 mag", "[cal] progress 40", "[cal] progress 100",
		"[cal] mag calibration done", "[cal] calibration failed: no data", "[cal] calibration cancelled", "[cal] progress x"} {
		r.px4.StatusText(line)
	}
	want := []struct{ code, percent string }{{"calibration.started", ""}, {"calibration.progress", "40"}, {"calibration.progress", "100"},
		{"calibration.done", "100"}, {"calibration.failed", ""}, {"calibration.cancelled", ""}}
	var got []adapter.Event
	deadline := time.After(5 * time.Second)
	for len(got) < len(want) {
		select {
		case e := <-r.a.Events():
			if strings.HasPrefix(e.Code, "calibration.") {
				got = append(got, e)
			}
		case <-deadline:
			t.Fatalf("events so far: %+v", got)
		}
	}
	for i, w := range want {
		if got[i].Code != w.code || got[i].Attributes["percent"] != w.percent {
			t.Errorf("event %d: %+v, want %+v", i, got[i], w)
		}
	}
	r.px4.SetArmed(true)
	waitFor(t, 3*time.Second, "armed", func() bool { return r.a.State().GetMode().GetArmed() })
	if res := r.a.Execute(ctx, compassCal(false)); res.Status != urpv1.AckStatus_ACK_STATUS_REJECTED {
		t.Fatalf("start while armed: %+v", res)
	}
}

func TestCancelledRollingUploadPreservesStoredMission(t *testing.T) {
	a := New(Config{Control: ControlMission})
	stored := &missionState{m: &urpv1.Mission{MissionId: "old"}, sum: "old-checksum"}
	a.mis = stored
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.StoreOnboardMission(ctx, &urpv1.Mission{}, "new"); err == nil {
		t.Fatal("cancelled upload accepted")
	}
	if a.mis != stored {
		t.Fatal("cancelled upload discarded the stored mission")
	}
}
