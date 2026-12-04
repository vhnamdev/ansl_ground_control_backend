package mavlink

import (
	"context"
	"fmt"
	"github.com/ansl/ground-control/backend/internal/edge/rcmode"
	"log/slog"
	"math"
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/bluenviron/gomavlib/v3"
	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/urp"
)

// PX4 AUTO.LOITER / AUTO.MISSION / POSCTL custom modes.
const (
	px4Loiter  = 4<<16 | 3<<24
	px4Mission = 4<<16 | 4<<24
	px4Posctl  = 3 << 16
	px4Manual  = 1 << 16
)

func hb(custom uint32, armed bool) *common.MessageHeartbeat {
	base := common.MAV_MODE_FLAG_CUSTOM_MODE_ENABLED
	if armed {
		base |= common.MAV_MODE_FLAG_SAFETY_ARMED
	}
	return &common.MessageHeartbeat{Type: common.MAV_TYPE_GROUND_ROVER, Autopilot: common.MAV_AUTOPILOT_PX4,
		BaseMode: base, CustomMode: custom, SystemStatus: common.MAV_STATE_STANDBY, MavlinkVersion: 3}
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time      { return c.t }
func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }
func newTestAdapter() (*Adapter, *clock) {
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	a := New(Config{RobotID: "ugv-201", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV, Endpoint: "udp://:0"})
	a.now = c.now
	return a, c
}

func drainCodes(a *Adapter) []string {
	var out []string
	for {
		select {
		case e := <-a.events:
			out = append(out, e.Code)
		default:
			return out
		}
	}
}

func TestPX4Mode(t *testing.T) {
	for custom, want := range map[uint32]string{
		px4Manual: "MANUAL", px4Posctl: "POSCTL", px4Loiter: "HOLD", px4Mission: "AUTO",
		4<<16 | 5<<24: "RTL", 4<<16 | 6<<24: "LAND", 6 << 16: "OFFBOARD", 4<<16 | 8<<24: "AUTO.FOLLOW_TARGET",
		99 << 16: "PX4_99_0",
	} {
		if got := PX4Mode(custom); got != want {
			t.Errorf("PX4Mode(%#x) = %q, want %q", custom, got, want)
		}
	}
}

func TestNoStateUntilAutopilotSeen(t *testing.T) {
	a, _ := newTestAdapter()
	if a.State() != nil {
		t.Fatal("state before any heartbeat")
	}
	// A GCS heartbeat (QGroundControl on the same link) must not lock on.
	a.Handle(255, 190, &common.MessageHeartbeat{Type: common.MAV_TYPE_GCS, Autopilot: common.MAV_AUTOPILOT_INVALID})
	a.Handle(1, 1, &common.MessageGlobalPositionInt{Lat: 210288000, Lon: 1058525000})
	if a.State() != nil {
		t.Fatal("state from a GCS heartbeat / position before autopilot")
	}
}

func TestTelemetryConversion(t *testing.T) {
	a, c := newTestAdapter()
	a.Handle(1, 1, hb(px4Posctl, true))
	// 1 m/s north, 1 m/s east, heading 45°, alt 12.5 m MSL.
	a.Handle(1, 1, &common.MessageGlobalPositionInt{Lat: 210288000, Lon: 1058525000, Alt: 12500, Vx: 100, Vy: 100, Hdg: 4500})
	a.Handle(1, 1, &common.MessageGpsRawInt{FixType: common.GPS_FIX_TYPE_RTK_FIXED, SatellitesVisible: 18, HAcc: 20, VAcc: 40, Eph: 70})
	a.Handle(1, 1, &common.MessageAttitude{Roll: 0.1, Pitch: 0.05, Yaw: float32(math.Pi / 4), Yawspeed: 0.2})
	var cells [10]uint16
	for i := range cells {
		cells[i] = math.MaxUint16
	}
	cells[0], cells[1], cells[2], cells[3] = 4000, 4000, 4000, 4000
	a.Handle(1, 1, &common.MessageBatteryStatus{Id: 0, Voltages: cells, CurrentBattery: 350, BatteryRemaining: 76})
	// Another system id on the same link is ignored.
	a.Handle(2, 1, &common.MessageGlobalPositionInt{Lat: 0, Lon: 0})
	c.add(100 * time.Millisecond)

	st := a.State()
	st.Header = &urpv1.Header{RobotId: "ugv-201", SourceTimeUnixNs: 1}
	if err := urp.ValidateState(st, "ugv-201"); err != nil {
		t.Fatalf("state fails URP validation: %v", err)
	}
	p := st.GetPosition()
	if !st.GetPositionValid() || math.Abs(p.GetLatitudeDeg()-21.0288) > 1e-9 || math.Abs(p.GetLongitudeDeg()-105.8525) > 1e-9 || p.GetAltitudeM() != 12.5 {
		t.Fatalf("position: %v valid=%v", p, st.GetPositionValid())
	}
	if p.GetHorizontalAccuracyM() != 0.02 || p.GetVerticalAccuracyM() != 0.04 {
		t.Errorf("accuracy h=%.3f v=%.3f", p.GetHorizontalAccuracyM(), p.GetVerticalAccuracyM())
	}
	if math.Abs(st.GetHeadingDeg()-45) > 1e-6 || math.Abs(st.GetCourseDeg()-45) > 1e-6 {
		t.Errorf("heading %.3f course %.3f, want 45", st.GetHeadingDeg(), st.GetCourseDeg())
	}
	if math.Abs(st.GetGroundSpeedMps()-math.Sqrt2) > 1e-9 {
		t.Errorf("ground speed %.3f", st.GetGroundSpeedMps())
	}
	// Moving along the heading: all forward, no lateral component.
	if v := st.GetLinearVelocityBodyMps(); math.Abs(v.GetX()-math.Sqrt2) > 1e-6 || math.Abs(v.GetY()) > 1e-6 {
		t.Errorf("body velocity %v, want forward √2", v)
	}
	// FRD yaw rate +0.2 (turning right) is FLU -0.2.
	if w := st.GetAngularVelocityBodyRadps().GetZ(); math.Abs(w+0.2) > 1e-6 {
		t.Errorf("yaw rate FLU %.3f, want -0.2", w)
	}
	// Quaternion yaw is ENU: heading 45° == ENU yaw 45°.
	if y := urp.QuaternionToYaw(st.GetAttitude()) * 180 / math.Pi; math.Abs(y-45) > 0.5 {
		t.Errorf("attitude ENU yaw %.2f, want 45", y)
	}
	b := st.GetBattery()
	if b.GetPercent() != 76 || b.GetVoltageV() != 16 || b.GetCurrentA() != 3.5 || b.GetAvailability() != urpv1.Availability_AVAILABILITY_AVAILABLE {
		t.Errorf("battery %v", b)
	}
	if st.GetMode().GetMode() != "POSCTL" || !st.GetMode().GetArmed() || st.GetControl().GetSource() != urpv1.ControlSource_CONTROL_SOURCE_LOCAL {
		t.Errorf("mode %v control %v", st.GetMode(), st.GetControl())
	}
	if st.GetQuality() != urpv1.DataQuality_DATA_QUALITY_MEASURED {
		t.Errorf("quality %v", st.GetQuality())
	}
}

func TestPositionInvalidWithoutFixOrWhenStale(t *testing.T) {
	a, c := newTestAdapter()
	a.Handle(1, 1, hb(px4Manual, false))
	a.Handle(1, 1, &common.MessageGlobalPositionInt{Lat: 210288000, Lon: 1058525000, Hdg: math.MaxUint16})
	a.Handle(1, 1, &common.MessageGpsRawInt{FixType: common.GPS_FIX_TYPE_2D_FIX})
	if a.State().GetPositionValid() {
		t.Fatal("2D fix reported as valid position")
	}
	a.Handle(1, 1, &common.MessageGpsRawInt{FixType: common.GPS_FIX_TYPE_3D_FIX})
	if !a.State().GetPositionValid() {
		t.Fatal("3D fix not valid")
	}
	c.add(positionTimeout + time.Millisecond)
	a.Handle(1, 1, hb(px4Manual, false)) // link alive, position stale
	if a.State().GetPositionValid() {
		t.Fatal("stale position reported as valid")
	}
	if b := a.State().GetBattery(); b.GetAvailability() == urpv1.Availability_AVAILABILITY_AVAILABLE {
		t.Fatalf("battery available without any battery message: %v", b)
	}
}

func TestHealthReportsHeartbeatAndBatterySensors(t *testing.T) {
	a, c := newTestAdapter()
	a.Handle(1, 1, hb(px4Manual, false))
	c.add(time.Second)
	a.Handle(1, 1, hb(px4Manual, false))
	a.Handle(1, 1, &common.MessageBatteryStatus{Id: 0, BatteryRemaining: -1, CurrentBattery: -1})
	c.add(250 * time.Millisecond)

	health := a.Health()
	sensors := make(map[string]*urpv1.SensorHealth, len(health.GetSensors()))
	for _, sensor := range health.GetSensors() {
		sensors[sensor.GetSensorId()] = sensor
	}
	heartbeat := sensors["autopilot_heartbeat"]
	if heartbeat == nil || heartbeat.GetAvailability() != urpv1.Availability_AVAILABILITY_AVAILABLE || heartbeat.GetLastUpdateAgeMs() != 250 || heartbeat.GetRateHz() != 1 {
		t.Fatalf("heartbeat health = %v", heartbeat)
	}
	if battery := sensors["battery"]; battery == nil || battery.GetAvailability() != urpv1.Availability_AVAILABILITY_TEMPORARILY_UNAVAILABLE {
		t.Fatalf("battery without valid percent or voltage = %v", battery)
	}

	a.Handle(1, 1, &common.MessageSysStatus{VoltageBattery: 24000, CurrentBattery: -1, BatteryRemaining: -1})
	if battery := a.Health().GetSensors()[2]; battery.GetAvailability() != urpv1.Availability_AVAILABILITY_AVAILABLE {
		t.Fatalf("battery with valid voltage = %v", battery)
	}
	c.add(linkTimeout)
	heartbeat = a.Health().GetSensors()[1]
	if heartbeat.GetAvailability() != urpv1.Availability_AVAILABILITY_TEMPORARILY_UNAVAILABLE {
		t.Fatalf("heartbeat at timeout boundary = %v", heartbeat)
	}
	if battery := a.Health().GetSensors()[2]; battery.GetAvailability() != urpv1.Availability_AVAILABILITY_TEMPORARILY_UNAVAILABLE {
		t.Fatalf("stale battery = %v", battery)
	}
}

func TestEventsModeArmLinkLoss(t *testing.T) {
	a, c := newTestAdapter()
	a.Handle(1, 1, hb(px4Loiter, false))
	a.Handle(1, 1, hb(px4Loiter, true))
	a.Handle(1, 1, hb(px4Mission, true))
	a.Handle(1, 1, &common.MessageStatustext{Severity: common.MAV_SEVERITY_CRITICAL, Text: "Failsafe enabled: no RC"})
	c.add(linkTimeout + time.Second)
	a.checkLink()
	a.checkLink() // reported once
	if a.State() != nil {
		t.Fatal("state still published after autopilot link loss (would look fresh)")
	}
	if h := a.Health().GetAdapters()[0]; h.GetHealthy() {
		t.Fatalf("health still healthy after link loss: %v", h)
	}
	a.Handle(1, 1, hb(px4Mission, true))
	got := drainCodes(a)
	want := []string{"armed", "mode.changed", "autopilot.statustext", "autopilot.link_lost", "autopilot.link_restored"}
	if len(got) != len(want) {
		t.Fatalf("events %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("events %v, want %v", got, want)
		}
	}
}

func TestVehicleMismatchWarns(t *testing.T) {
	a, _ := newTestAdapter()
	m := hb(px4Manual, false)
	m.Type = common.MAV_TYPE_QUADROTOR
	a.Handle(1, 1, m)
	if got := drainCodes(a); len(got) != 1 || got[0] != "autopilot.vehicle_mismatch" {
		t.Fatalf("events %v", got)
	}
}

func TestReadOnlyRefusesEveryControlPath(t *testing.T) {
	a, _ := newTestAdapter()
	if a.ApplySetpoint(&urpv1.VelocitySetpoint{}) == nil {
		t.Error("setpoint accepted")
	}
	if r := a.Execute(context.Background(), &urpv1.CommandEnvelope{Command: &urpv1.CommandEnvelope_StopMotion{StopMotion: &urpv1.StopMotionCommand{}}}); r.Status != urpv1.AckStatus_ACK_STATUS_REJECTED {
		t.Errorf("command not rejected: %v", r)
	}
	if _, err := a.StoreMission(&urpv1.Mission{}, "u"); err == nil {
		t.Error("mission accepted")
	}
	if c := a.Capabilities(); len(c.GetControls()) != 0 || c.GetMissions() != nil || len(c.GetModes()) != 0 {
		t.Errorf("read-only adapter advertises control: %v", c)
	}
	a.Hold("test") // must not panic or block
}

func TestParseEndpoint(t *testing.T) {
	ok := map[string]gomavlib.EndpointConf{
		"serial:///dev/ttyACM0":        gomavlib.EndpointSerial{Device: "/dev/ttyACM0", Baud: 57600},
		"serial:///dev/ttyUSB0:921600": gomavlib.EndpointSerial{Device: "/dev/ttyUSB0", Baud: 921600},
		"serial:///dev/serial/by-path/pci-0000:00:14.0-usb-0:1:1.0": gomavlib.EndpointSerial{
			Device: "/dev/serial/by-path/pci-0000:00:14.0-usb-0:1:1.0", Baud: 57600},
		"udp://:14550":            gomavlib.EndpointUDPServer{Address: ":14550"},
		"udp-client://1.2.3.4:14": gomavlib.EndpointUDPClient{Address: "1.2.3.4:14"},
		"tcp://127.0.0.1:5760":    gomavlib.EndpointTCPClient{Address: "127.0.0.1:5760"},
	}
	for in, want := range ok {
		got, err := ParseEndpoint(in)
		if err != nil || got != want {
			t.Errorf("ParseEndpoint(%q) = %#v, %v; want %#v", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "/dev/ttyACM0", "serial://ttyACM0", "serial:///dev/ttyACM0:0", "http://x"} {
		if _, err := ParseEndpoint(bad); err == nil {
			t.Errorf("ParseEndpoint(%q) accepted", bad)
		}
	}
}

// TestOverUDP runs the real Run loop against a fake PX4 sending real
// MAVLink v2 frames, and checks the adapter never transmits anything.
func TestOverUDP(t *testing.T) {
	l, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.LocalAddr().(*net.UDPAddr).Port
	_ = l.Close()

	a := New(Config{RobotID: "ugv-201", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV, Endpoint: "udp://127.0.0.1:" + strconv.Itoa(port)})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()

	px4 := &gomavlib.Node{
		Endpoints:        []gomavlib.EndpointConf{gomavlib.EndpointUDPClient{Address: "127.0.0.1:" + strconv.Itoa(port)}},
		Dialect:          common.Dialect,
		OutVersion:       gomavlib.V2,
		OutSystemID:      1,
		OutComponentID:   1,
		HeartbeatDisable: true,
	}
	if err := px4.Initialize(); err != nil {
		t.Fatal(err)
	}
	defer px4.Close()

	received := make(chan struct{}, 1)
	go func() {
		for evt := range px4.Events() {
			if _, ok := evt.(*gomavlib.EventFrame); ok {
				received <- struct{}{}
			}
		}
	}()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_ = px4.WriteMessageAll(hb(px4Loiter, false))
		_ = px4.WriteMessageAll(&common.MessageGlobalPositionInt{Lat: 210288000, Lon: 1058525000, Alt: 10000, Hdg: 9000})
		_ = px4.WriteMessageAll(&common.MessageGpsRawInt{FixType: common.GPS_FIX_TYPE_3D_FIX})
		if st := a.State(); st != nil && st.GetPositionValid() && st.GetMode().GetMode() == "HOLD" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	st := a.State()
	if st == nil || !st.GetPositionValid() || st.GetHeadingDeg() != 90 || st.GetMode().GetMode() != "HOLD" {
		t.Fatalf("state over UDP: %v", st)
	}
	select {
	case <-received:
		t.Fatal("read-only adapter transmitted a MAVLink frame")
	case <-time.After(300 * time.Millisecond):
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestNodeConfig(t *testing.T) {
	ep := gomavlib.EndpointUDPServer{Address: ":0"}
	if n := newNode(ep, false); !n.HeartbeatDisable || n.StreamRequestEnable {
		t.Fatal("listen-only node would transmit heartbeats or stream requests")
	}
	n := newNode(ep, true)
	if n.HeartbeatDisable || n.StreamRequestEnable ||
		n.HeartbeatSystemType != int(common.MAV_TYPE_ONBOARD_CONTROLLER) ||
		n.HeartbeatAutopilotType != int(common.MAV_AUTOPILOT_INVALID) {
		t.Fatalf("companion node misconfigured: %+v", n)
	}
}

// TestWireTransmissions checks on the wire what the adapter sends: nothing
// at all when the heartbeat is off, and only companion heartbeats when on.
// Never a GCS heartbeat (would arm PX4's data-link-loss failsafe), never a
// stream request or command.
func TestWireTransmissions(t *testing.T) {
	for _, on := range []bool{false, true} {
		t.Run(fmt.Sprintf("heartbeat=%v", on), func(t *testing.T) {
			// Free UDP port for the "autopilot" side.
			pc, err := net.ListenPacket("udp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			addr := pc.LocalAddr().String()
			pc.Close()
			// A gomavlib node on the autopilot side decodes what arrives.
			peer := &gomavlib.Node{
				Endpoints:        []gomavlib.EndpointConf{gomavlib.EndpointUDPServer{Address: addr}},
				Dialect:          common.Dialect,
				OutVersion:       gomavlib.V2,
				OutSystemID:      1,
				HeartbeatDisable: true,
			}
			if err := peer.Initialize(); err != nil {
				t.Fatal(err)
			}
			defer peer.Close()

			mode := HeartbeatOff
			if on {
				mode = HeartbeatOn
			}
			a := New(Config{RobotID: "ugv-t", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV,
				Endpoint: "udp-client://" + addr, Heartbeat: mode, Log: slog.New(slog.DiscardHandler)})
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- a.Run(ctx) }()

			deadline := time.After(2500 * time.Millisecond)
			heartbeats := 0
		loop:
			for {
				select {
				case <-deadline:
					break loop
				case e := <-peer.Events():
					f, ok := e.(*gomavlib.EventFrame)
					if !ok {
						continue
					}
					hb, isHB := f.Message().(*common.MessageHeartbeat)
					if !on {
						t.Fatalf("listen-only adapter transmitted %T", f.Message())
					}
					if !isHB {
						t.Fatalf("adapter transmitted %T; only HEARTBEAT is allowed", f.Message())
					}
					if hb.Type != common.MAV_TYPE_ONBOARD_CONTROLLER || hb.Autopilot != common.MAV_AUTOPILOT_INVALID ||
						f.ComponentID() != outComponentID {
						t.Fatalf("heartbeat must declare an onboard companion, got type=%v autopilot=%v comp=%d",
							hb.Type, hb.Autopilot, f.ComponentID())
					}
					heartbeats++
				}
			}
			cancel()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if on && heartbeats < 2 {
				t.Fatalf("expected ~1 Hz companion heartbeats, got %d in 2.5 s", heartbeats)
			}
		})
	}
}

func TestHeartbeatAuto(t *testing.T) {
	cases := map[string]bool{
		"serial:///dev/ttyACM0": true,
		"serial:///dev/serial/by-id/usb-Auterion_PX4_FMU_v6X.x_0-if00":                  true,
		"serial:///dev/serial/by-id/usb-FTDI_FT231X_USB_UART_D30EZFQW-if00-port0:57600": false, // SiK radio on TELEM1
		"serial:///dev/ttyUSB0:57600":                                                   false,
		"udp://:14550":                                                                  false,
		"tcp://127.0.0.1:5760":                                                          false,
	}
	for endpoint, want := range cases {
		ep, err := ParseEndpoint(endpoint)
		if err != nil {
			t.Fatal(err)
		}
		if got := heartbeatNeeded(HeartbeatAuto, ep); got != want {
			t.Errorf("%s: heartbeat=%v, want %v", endpoint, got, want)
		}
		if !heartbeatNeeded(HeartbeatOn, ep) || heartbeatNeeded(HeartbeatOff, ep) {
			t.Errorf("%s: explicit on/off ignored", endpoint)
		}
	}
	for in, want := range map[string]HeartbeatMode{"": HeartbeatAuto, "auto": HeartbeatAuto, "ON": HeartbeatOn, "off": HeartbeatOff} {
		if got, err := ParseHeartbeatMode(in); err != nil || got != want {
			t.Errorf("ParseHeartbeatMode(%q) = %v, %v", in, got, err)
		}
	}
	if _, err := ParseHeartbeatMode("gcs"); err == nil {
		t.Error("unknown heartbeat mode accepted")
	}
}

func TestSerialProblem(t *testing.T) {
	if msg := serialProblem("/dev/does-not-exist-orgcs"); msg == "" {
		t.Error("missing device not reported")
	}
	f := t.TempDir() + "/tty"
	if err := os.WriteFile(f, nil, 0o000); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 {
		if msg := serialProblem(f); msg == "" {
			t.Error("unreadable device not reported")
		}
	}
	if err := os.Chmod(f, 0o600); err != nil {
		t.Fatal(err)
	}
	if msg := serialProblem(f); msg != "" {
		t.Errorf("accessible device reported: %s", msg)
	}
}

func rcAdapter(t *testing.T, rule string) (*Adapter, *clock) {
	t.Helper()
	r, err := rcmode.Parse(rule)
	if err != nil {
		t.Fatal(err)
	}
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	a := New(Config{RobotID: "ugv-201", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV, Endpoint: "udp://:0", RCManual: r})
	a.now = c.now
	a.Handle(1, 1, &common.MessageHeartbeat{Type: common.MAV_TYPE_GROUND_ROVER, Autopilot: common.MAV_AUTOPILOT_PX4,
		BaseMode: common.MAV_MODE_FLAG_CUSTOM_MODE_ENABLED, CustomMode: px4Manual})
	return a, c
}

func rcFrame(ch5, ch8 uint16) *common.MessageRcChannels {
	return &common.MessageRcChannels{Chancount: 8, Chan1Raw: 1500, Chan2Raw: 1500, Chan3Raw: 1000, Chan4Raw: 1500,
		Chan5Raw: ch5, Chan6Raw: 1500, Chan7Raw: 1500, Chan8Raw: ch8, Rssi: 200}
}

func TestRCManualMode(t *testing.T) {
	a, c := rcAdapter(t, "ch5<1300&&ch8>1700")
	if m := a.State().GetMode(); m.GetOperatingMode() != urpv1.OperatingMode_OPERATING_MODE_IDLE || m.GetRc().GetPresent() {
		t.Fatalf("before RC: %v", m)
	}
	a.Handle(1, 1, rcFrame(1000, 1900))
	m := a.State().GetMode()
	if m.GetOperatingMode() != urpv1.OperatingMode_OPERATING_MODE_MANUAL || !m.GetRc().GetPresent() || m.GetRc().GetStale() {
		t.Fatalf("switches in manual position: %v", m)
	}
	if got := m.GetRc().GetChannelsUs(); len(got) != 8 || got[4] != 1000 || got[7] != 1900 {
		t.Fatalf("channels %v", got)
	}
	c.add(200 * time.Millisecond)
	a.Handle(1, 1, rcFrame(1000, 1500))
	if a.State().GetMode().GetOperatingMode() != urpv1.OperatingMode_OPERATING_MODE_IDLE {
		t.Fatal("ch8 off: not manual")
	}
}

func TestRCStaleIsNotManual(t *testing.T) {
	a, c := rcAdapter(t, "ch5<1300&&ch8>1700")
	a.Handle(1, 1, rcFrame(1000, 1900))
	c.add(1500 * time.Millisecond)
	// Keep the autopilot link alive; only RC_CHANNELS stopped.
	a.Handle(1, 1, &common.MessageHeartbeat{Type: common.MAV_TYPE_GROUND_ROVER, Autopilot: common.MAV_AUTOPILOT_PX4,
		BaseMode: common.MAV_MODE_FLAG_CUSTOM_MODE_ENABLED, CustomMode: px4Manual})
	m := a.State().GetMode()
	if m.GetOperatingMode() != urpv1.OperatingMode_OPERATING_MODE_IDLE || !m.GetRc().GetStale() {
		t.Fatalf("stale RC: %v", m)
	}
}

func TestRCRuleDisabledNeverManual(t *testing.T) {
	a, _ := rcAdapter(t, "")
	a.Handle(1, 1, rcFrame(1000, 1900))
	m := a.State().GetMode()
	if m.GetOperatingMode() != urpv1.OperatingMode_OPERATING_MODE_IDLE || !m.GetRc().GetPresent() {
		t.Fatalf("no rule: %v", m)
	}
}
