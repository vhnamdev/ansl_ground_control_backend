package mavlink

import (
	"context"
	"encoding/binary"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/bluenviron/gomavlib/v3"
	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// Localhost MAVLink only. No NATS subjects, dev stack data, serial or hardware.
func TestManualV2WireModeSelectionAndExclusiveRC(t *testing.T) {
	addr := freeUDP(t)
	keyFile := filepath.Join(t.TempDir(), "authority.key")
	if err := os.WriteFile(keyFile, manualTestKey[:], 0600); err != nil {
		t.Fatal(err)
	}
	a := New(Config{RobotID: "isolated-manual-wire", VehicleType: 1, Control: ControlManualV2, Endpoint: "udp://" + addr, Heartbeat: HeartbeatOff, ManualKeyFile: keyFile, Log: slog.New(slog.DiscardHandler)})
	peer := &gomavlib.Node{Endpoints: []gomavlib.EndpointConf{gomavlib.EndpointUDPClient{Address: addr}}, Dialect: common.Dialect, OutVersion: gomavlib.V2, OutSystemID: 1, OutComponentID: 1, HeartbeatDisable: true}
	if err := peer.Initialize(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = a.Run(ctx); close(done) }()
	var mode atomic.Uint32
	mode.Store(4<<16 | 3<<24)
	var link atomic.Int32
	link.Store(2)
	var streamRequests, modeCommands atomic.Int32
	frames := make(chan common.MessageTunnel, 64)
	unexpected := make(chan struct{}, 8)
	peerCtx, peerCancel := context.WithCancel(context.Background())
	peerDone := make(chan struct{})
	go func() {
		defer close(peerDone)
		timer := time.NewTicker(40 * time.Millisecond)
		defer timer.Stop()
		start := time.Now()
		for {
			select {
			case <-peerCtx.Done():
				return
			case <-timer.C:
				_ = peer.WriteMessageAll(&common.MessageHeartbeat{Type: common.MAV_TYPE_GROUND_ROVER, Autopilot: common.MAV_AUTOPILOT_PX4, BaseMode: common.MAV_MODE_FLAG_CUSTOM_MODE_ENABLED | common.MAV_MODE_FLAG_SAFETY_ARMED, CustomMode: mode.Load(), SystemStatus: common.MAV_STATE_ACTIVE})
				_ = peer.WriteMessageAll(&common.MessageNamedValueFloat{Name: rcLinkKey, Value: float32(link.Load()), TimeBootMs: uint32(time.Since(start).Milliseconds() + 1)})
				_ = peer.WriteMessageAll(&common.MessageRcChannels{Chancount: 8, Chan7Raw: 1494, Chan8Raw: 1494})
			case event, ok := <-peer.Events():
				if !ok {
					return
				}
				f, ok := event.(*gomavlib.EventFrame)
				if !ok {
					continue
				}
				switch m := f.Message().(type) {
				case *common.MessageCommandLong:
					if m.Command == common.MAV_CMD_SET_MESSAGE_INTERVAL && m.Param1 == 251 && m.Param2 == 100000 {
						streamRequests.Add(1)
					} else if m.Command == common.MAV_CMD_DO_SET_MODE && m.Param2 == px4MainManual && m.Param3 == 0 {
						modeCommands.Add(1)
						mode.Store(1 << 16)
					} else {
						unexpected <- struct{}{}
					}
					_ = peer.WriteMessageAll(&common.MessageCommandAck{Command: m.Command, Result: common.MAV_RESULT_ACCEPTED})
				case *common.MessageTunnel:
					if m.PayloadType != authorityPayloadType || !authorityValid(m.Payload[:m.PayloadLength], manualTestKey) {
						unexpected <- struct{}{}
						continue
					}
					if m.PayloadLength == 53 && m.Payload[4] == 1 {
						p := make([]byte, 69)
						copy(p, "AMA1")
						p[4] = 2
						copy(p[5:21], m.Payload[5:21])
						binary.LittleEndian.PutUint64(p[21:29], 42)
						binary.LittleEndian.PutUint64(p[29:37], uint64(time.Since(start).Microseconds()+1))
						authoritySign(p, manualTestKey)
						reply := authorityTunnel(outSystemID, p)
						reply.TargetComponent = outComponentID
						_ = peer.WriteMessageAll(reply)
					} else if m.PayloadLength == 119 {
						frames <- *m
					} else {
						unexpected <- struct{}{}
					}
				case *common.MessageDebugFloatArray:
					unexpected <- struct{}{}
				case *common.MessageParamRequestRead:
				default:
					unexpected <- struct{}{}
				}
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("manual adapter shutdown blocked")
		}
		peerCancel()
		<-peerDone
		peer.Close()
	})
	waitFor(t, 3*time.Second, "RC ON proof", func() bool { return a.State().GetMode().GetRc().GetLinkState() == 2 })
	if modeCommands.Load() != 0 {
		t.Fatal("connection changed native mode automatically")
	}
	if a.ApplySetpoint(nominalPoint(.1, 0)) == nil {
		t.Fatal("RC ON admitted manual input")
	}
	// Switching web mode is allowed even while RC is ON.
	requestCtx, requestCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer requestCancel()
	r := a.Execute(requestCtx, &urpv1.CommandEnvelope{Command: &urpv1.CommandEnvelope_SetOperatingMode{SetOperatingMode: &urpv1.SetOperatingModeCommand{Mode: 2}}})
	if r.Status != urpv1.AckStatus_ACK_STATUS_APPLIED || a.State().GetMode().GetOperatingMode() != 2 || a.State().GetMode().GetMode() != "MANUAL" {
		t.Fatal(r)
	}
	if a.ApplySetpoint(nominalPoint(.1, 0)) == nil {
		t.Fatal("selecting Manual bypassed RC exclusivity")
	}
	link.Store(1)
	waitFor(t, time.Second, "explicit RC OFF", func() bool { return a.State().GetMode().GetRc().GetLinkState() == 1 })
	if a.State().GetControl().GetSource() == urpv1.ControlSource_CONTROL_SOURCE_LOCAL {
		t.Fatal("RC OFF reported local authority")
	}
	waitFor(t, time.Second, "authenticated receiver epoch", func() bool { return a.State().GetControl().GetManualAuthorityEpoch() == 42 })
	env := manualEnvelope(a, nominalPoint(.2, .1))
	if err := a.ApplyAuthorizedSetpoint(env, time.Now().Add(150*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	select {
	case wire := <-frames:
		p := manualMotion(t, &wire)
		if p.ArrayId != 0x4d41 || p.Name != "MANV2" || p.Data[16] != 1 || p.Data[17] != 2 {
			t.Fatal("wrong manual wire", p)
		}
	case <-time.After(time.Second):
		t.Fatal("no manual packet")
	}
	terminal := false
	for !terminal {
		select {
		case p := <-frames:
			terminal = p.Payload[4] == 5
			if !authorityValid(p.Payload[:p.PayloadLength], manualTestKey) {
				t.Fatal("unauthenticated terminal END")
			}
		case <-time.After(time.Second):
			t.Fatal("no terminal stop after short deadline")
		}
	}
	link.Store(2)
	waitFor(t, time.Second, "RC returns", func() bool { return a.State().GetMode().GetRc().GetLinkState() == 2 })
	if a.ApplySetpoint(nominalPoint(.1, 0)) == nil {
		t.Fatal("RC return did not revoke keyboard authority")
	}
	r = a.Execute(requestCtx, &urpv1.CommandEnvelope{Command: &urpv1.CommandEnvelope_SetOperatingMode{SetOperatingMode: &urpv1.SetOperatingModeCommand{Mode: 3}}})
	if r.Status != urpv1.AckStatus_ACK_STATUS_APPLIED || a.State().GetMode().GetOperatingMode() != 3 {
		t.Fatal("RC blocked web Mission selection", r)
	}
	if modeCommands.Load() != 1 || streamRequests.Load() != 1 {
		t.Fatalf("unexpected mode/stream command counts %d/%d", modeCommands.Load(), streamRequests.Load())
	}
	select {
	case <-unexpected:
		t.Fatal("unexpected MAVLink command; no arming or native mission start is allowed in this test")
	default:
	}
}
