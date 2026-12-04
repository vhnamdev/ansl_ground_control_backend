package mavlink

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/rcmode"
	"github.com/ansl/ground-control/backend/internal/urp"
	"github.com/bluenviron/gomavlib/v3"
	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
	"log/slog"
	"math"
	"sync/atomic"
	"testing"
	"time"
)

func nominalFixture(t *testing.T) (*Adapter, *time.Time, *[]*common.MessageDebugFloatArray) {
	t.Helper()
	man, _ := rcmode.Parse("ch7>1700&&ch8<1300")
	mission, _ := rcmode.Parse("ch7<1300&&ch8>1700")
	a := New(Config{RobotID: "isolated-velocity-unit", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV, Control: ControlMissionV2Velocity, RCManual: man, RCMission: mission})
	now := time.Unix(1800000000, 0)
	a.now = func() time.Time { return now }
	a.v.sysID = 1
	a.v.lastHB = now
	a.v.rcAt = now
	a.v.rc = []uint16{1500, 1500, 1000, 1500, 1000, 1000, 1000, 2000}
	a.v.mode = "HOLD"
	a.v.armed = true
	a.v.systemStatus = common.MAV_STATE_ACTIVE
	packets := []*common.MessageDebugFloatArray{}
	a.velocity.write = func(p *common.MessageDebugFloatArray) error { packets = append(packets, p); return nil }
	return a, &now, &packets
}
func nominalPoint(x, yaw float64) *urpv1.VelocitySetpoint {
	return &urpv1.VelocitySetpoint{Frame: urpv1.Frame_FRAME_BODY_FLU, LinearMps: &urpv1.Vector3{X: x}, AngularRadps: &urpv1.Vector3{Z: yaw}}
}
func TestMissionV2VelocityGoldenFrame(t *testing.T) {
	m, err := mv2Frame(7, .2, .1, .05, 2, 11, 123, time.Unix(1800000000, 0))
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 24)
	for i := range b {
		b[i] = byte(m.Data[i])
	}
	// Independent golden from existing Python Mission V2 encoder, not Go decoder.
	if got := hex.EncodeToString(b); got != "aa550207cdcc4c3ecdccccbdcdcc4c3d02020b007b00daf4" {
		t.Fatal(got)
	}
	if m.Name != "MV2" || m.ArrayId != 0x4d56 {
		t.Fatal(m)
	}
	for _, v := range m.Data[24:] {
		if v != 0 {
			t.Fatal("nonzero padding")
		}
	}
	for _, x := range []float64{-.1, .26, math.NaN(), math.Inf(1)} {
		if _, err := mv2Frame(1, x, 0, 0, 2, 11, 1, time.Now()); err == nil {
			t.Fatalf("accepted %v", x)
		}
	}
}
func TestNominalProfileAndInputLimits(t *testing.T) {
	a, _, _ := nominalFixture(t)
	if err := urp.ValidateCapabilities(a.Capabilities()); err != nil {
		t.Fatal(err)
	}
	cap := velocityCapability()
	if !cap.Limits.ForwardOnly || cap.Limits.MinTurnRadiusM != .86 {
		t.Fatal(cap)
	}
	if err := a.ApplySetpoint(nominalPoint(.2, .1)); err != nil {
		t.Fatal(err)
	}
	for _, sp := range []*urpv1.VelocitySetpoint{nominalPoint(-.1, 0), nominalPoint(0, .1), nominalPoint(.1, .3), nominalPoint(.3, 0), nominalPoint(math.NaN(), 0)} {
		if a.ApplySetpoint(sp) == nil {
			t.Fatalf("accepted %v", sp)
		}
	}
	off := New(Config{Control: ControlMission})
	if off.ApplySetpoint(nominalPoint(.1, 0)) == nil {
		t.Fatal("mission mode gained velocity")
	}
	if New(Config{Control: ControlMissionV2Velocity}).velocityConfigError() == nil {
		t.Fatal("missing explicit selector rules accepted")
	}
}
func TestNominalExpiryIsLatchedStopNotReleaseOrReplay(t *testing.T) {
	a, now, packets := nominalFixture(t)
	if err := a.ApplySetpoint(nominalPoint(.2, .1)); err != nil {
		t.Fatal(err)
	}
	if err := a.velocityTick(); err != nil {
		t.Fatal(err)
	}
	first := (*packets)[0]
	if byte(first.Data[18]) != 11 {
		t.Fatal("no explicit takeover")
	}
	*now = now.Add(250 * time.Millisecond)
	if err := a.velocityTick(); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(100 * time.Millisecond)
	if err := a.velocityTick(); err != nil {
		t.Fatal(err)
	}
	for _, p := range (*packets)[1:] {
		if p.Data[17] != 6 || byte(p.Data[18])&4 != 0 || p.Data[4] != 0 || p.Data[5] != 0 || p.Data[6] != 0 || p.Data[7] != 0 {
			t.Fatalf("not terminal latched: %v", p.Data[:24])
		}
	}
	// No last-motion refresh: subsequent ticks remain terminal until a new input.
	if a.velocity.active != true || !a.velocity.terminal {
		t.Fatal("lost stop ownership")
	}
}
func TestNominalRCAndLinkLossNeverTransmitOldInput(t *testing.T) {
	for _, which := range []string{"rc", "disarmed", "heartbeat", "mode", "stale-rc"} {
		t.Run(which, func(t *testing.T) {
			a, now, packets := nominalFixture(t)
			if err := a.ApplySetpoint(nominalPoint(.2, 0)); err != nil {
				t.Fatal(err)
			}
			switch which {
			case "rc":
				a.v.rc[6] = 2000
				a.v.rc[7] = 1000
			case "disarmed":
				a.v.armed = false
			case "heartbeat":
				a.v.lastHB = now.Add(-2 * time.Second)
			case "mode":
				a.v.mode = "AUTO"
			case "stale-rc":
				a.v.rcAt = now.Add(-2 * time.Second)
			}
			if err := a.velocityTick(); err != nil {
				t.Fatal(err)
			}
			if len(*packets) != 0 || a.velocity.active {
				t.Fatal("wrote through a lost gate")
			}
			if a.ApplySetpoint(nominalPoint(.2, 0)) == nil {
				t.Fatal("input accepted without live gates")
			}
		})
	}
}
func TestNominalWriteFaultRequiresDisarm(t *testing.T) {
	a, _, _ := nominalFixture(t)
	a.velocity.write = func(*common.MessageDebugFloatArray) error { return errors.New("isolated write failure") }
	if err := a.ApplySetpoint(nominalPoint(.2, 0)); err != nil {
		t.Fatal(err)
	}
	if a.velocityTick() == nil {
		t.Fatal("write failure hidden")
	}
	if a.ApplySetpoint(nominalPoint(.2, 0)) == nil {
		t.Fatal("held input retried after transport fault")
	}
	a.v.armed = false
	_ = a.velocityTick()
	a.v.armed = true
	a.velocity.write = func(*common.MessageDebugFloatArray) error { return nil }
	if err := a.ApplySetpoint(nominalPoint(.2, 0)); err != nil {
		t.Fatal(err)
	}
}

// A real, isolated MAVLink 2 UDP link, not NATS/dev stack or hardware.
func TestNominalVelocityMAVLinkWireAndRCReceive(t *testing.T) {
	addr := freeUDP(t)
	man, _ := rcmode.Parse("ch7>1700&&ch8<1300")
	mission, _ := rcmode.Parse("ch7<1300&&ch8>1700")
	a := New(Config{RobotID: "isolated-mv2-wire", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV, Control: ControlMissionV2Velocity, RCManual: man, RCMission: mission, Endpoint: "udp://" + addr, Heartbeat: HeartbeatOff, Log: slog.New(slog.DiscardHandler)})
	peer := &gomavlib.Node{Endpoints: []gomavlib.EndpointConf{gomavlib.EndpointUDPClient{Address: addr}}, Dialect: common.Dialect, OutVersion: gomavlib.V2, OutSystemID: 1, OutComponentID: 1, HeartbeatDisable: true}
	if err := peer.Initialize(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan error, 1)
	go func() { finished <- a.Run(ctx) }()
	frames := make(chan common.MessageDebugFloatArray, 100)
	unexpected := make(chan string, 10)
	var manual, allowHold atomic.Bool
	var peerMode atomic.Uint32
	peerMode.Store(1 << 16)
	peerCtx, peerCancel := context.WithCancel(context.Background())
	peerDone := make(chan struct{})
	go func() {
		defer close(peerDone)
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-peerCtx.Done():
				return
			case <-tick.C:
				_ = peer.WriteMessageAll(&common.MessageHeartbeat{Type: common.MAV_TYPE_GROUND_ROVER, Autopilot: common.MAV_AUTOPILOT_PX4, BaseMode: common.MAV_MODE_FLAG_CUSTOM_MODE_ENABLED | common.MAV_MODE_FLAG_SAFETY_ARMED, CustomMode: peerMode.Load(), SystemStatus: common.MAV_STATE_ACTIVE})
				ch7, ch8 := uint16(1000), uint16(2000)
				if manual.Load() {
					ch7, ch8 = 2000, 1000
				}
				_ = peer.WriteMessageAll(&common.MessageRcChannels{Chancount: 8, Chan7Raw: ch7, Chan8Raw: ch8})
			case event, ok := <-peer.Events():
				if !ok {
					return
				}
				if frame, ok := event.(*gomavlib.EventFrame); ok {
					switch m := frame.Message().(type) {
					case *common.MessageDebugFloatArray:
						select {
						case frames <- *m:
						default:
						}
					case *common.MessageCommandLong:
						if manual.Load() && m.Command == common.MAV_CMD_DO_SET_MODE && m.Param2 == 1 {
							peerMode.Store(1 << 16)
							_ = peer.WriteMessageAll(&common.MessageCommandAck{Command: m.Command, Result: common.MAV_RESULT_ACCEPTED})
						} else if allowHold.Load() && m.Command == common.MAV_CMD_DO_SET_MODE && m.Param2 == 4 && m.Param3 == 3 {
							peerMode.Store(4<<16 | 3<<24)
							_ = peer.WriteMessageAll(&common.MessageCommandAck{Command: m.Command, Result: common.MAV_RESULT_ACCEPTED})
						} else {
							select {
							case unexpected <- fmt.Sprintf("unexpected mode/command %v", m):
							default:
							}
						}
					case *common.MessageParamRequestRead:
					default:
						select {
						case unexpected <- fmt.Sprintf("unexpected MAVLink %T", m):
						default:
						}
					}
				}
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-finished:
		case <-time.After(3 * time.Second):
			t.Error("adapter shutdown blocked")
		}
		peerCancel()
		<-peerDone
		peer.Close()
	})
	waitFor(t, 3*time.Second, "fresh RC Mission in MANUAL", func() bool {
		st := a.State()
		return st != nil && st.GetMode().GetMode() == "MANUAL" && st.GetMode().GetOperatingMode() == urpv1.OperatingMode_OPERATING_MODE_MISSION
	})
	if a.ApplySetpoint(nominalPoint(.2, 0)) == nil {
		t.Fatal("velocity auto-entered HOLD")
	}
	allowHold.Store(true)
	result := a.Execute(context.Background(), &urpv1.CommandEnvelope{Command: &urpv1.CommandEnvelope_SetMode{SetMode: &urpv1.SetModeCommand{Mode: "HOLD"}}})
	if result.Status != urpv1.AckStatus_ACK_STATUS_APPLIED {
		t.Fatalf("explicit HOLD failed: %+v", result)
	}
	allowHold.Store(false)
	if len(frames) != 0 {
		t.Fatal("nominal frames sent before explicit input")
	}
	waitFor(t, 3*time.Second, "fresh armed HOLD and RC Mission", func() bool { a.mu.Lock(); defer a.mu.Unlock(); return a.velocityReady(a.now()) })
	if err := a.ApplySetpoint(nominalPoint(.2, .1)); err != nil {
		t.Fatal(err)
	}
	receive := func() common.MessageDebugFloatArray {
		t.Helper()
		select {
		case p := <-frames:
			return p
		case msg := <-unexpected:
			t.Fatal(msg)
		case <-time.After(time.Second):
			t.Fatal("no MAVLink nominal frame")
		}
		return common.MessageDebugFloatArray{}
	}
	p := receive()
	if p.ArrayId != 0x4d56 || p.Data[16] != 2 || p.Data[17] != 2 {
		t.Fatal("wrong nominal wire payload")
	}
	terminal := false
	for end := time.Now().Add(time.Second); time.Now().Before(end); {
		p = receive()
		if p.Data[17] == 6 {
			terminal = true
			break
		}
	}
	if !terminal {
		t.Fatal("no terminal frame after input expiry")
	}
	manual.Store(true)
	waitFor(t, time.Second, "RC priority while receive stays active", func() bool {
		st := a.State()
		return st != nil && st.GetMode().GetOperatingMode() == urpv1.OperatingMode_OPERATING_MODE_MANUAL
	})
	if a.ApplySetpoint(nominalPoint(.2, 0)) == nil {
		t.Fatal("accepted RC-overridden setpoint")
	}
	waitFor(t, time.Second, "existing RC takeover mode confirmation", func() bool { return a.State().GetMode().GetMode() == "MANUAL" })
	select {
	case msg := <-unexpected:
		t.Fatal(msg)
	default:
	}
}

func TestNominalCarriesRemainingGuardDeadlineToFirmware(t *testing.T) {
	a, now, packets := nominalFixture(t)
	if err := a.ApplyTimedSetpoint(nominalPoint(.2, 0), now.Add(20*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if err := a.velocityTick(); err != nil {
		t.Fatal(err)
	}
	var b [24]byte
	for i := range b {
		b[i] = byte((*packets)[0].Data[i])
	}
	age := math.Float32frombits(binary.LittleEndian.Uint32(b[12:16]))
	if age < .28 || age > .29 {
		t.Fatalf("extended short command: age=%v", age)
	}
	*now = now.Add(21 * time.Millisecond)
	_ = a.velocityTick()
	if (*packets)[1].Data[17] != 6 {
		t.Fatal("short-lived command replayed")
	}
}
