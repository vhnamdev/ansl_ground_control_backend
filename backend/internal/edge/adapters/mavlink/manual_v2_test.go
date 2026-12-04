package mavlink

import (
	"context"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/urp"
	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
	"github.com/bluenviron/gomavlib/v3/pkg/message"
	"math"
	"testing"
	"time"
)

func manualFixture(t *testing.T) (*Adapter, *time.Time, *[]*common.MessageTunnel) {
	t.Helper()
	a := New(Config{RobotID: "isolated-manual-authority", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV, Control: ControlManualV2})
	now := time.Unix(1800000000, 0)
	a.now = func() time.Time { return now }
	a.v.sysID = 1
	a.v.lastHB = now
	a.v.systemStatus = common.MAV_STATE_ACTIVE
	a.v.armed = true
	a.v.mode = "MANUAL"
	a.v.selected = urpv1.OperatingMode_OPERATING_MODE_MANUAL
	a.onRCLink(&common.MessageNamedValueFloat{Name: rcLinkKey, Value: 1, TimeBootMs: 1000}, now)
	a.manual = manualAuthority{loaded: true, key: manualTestKey, epoch: 42, receiverUS: 1000000, received: now}
	packets := []*common.MessageTunnel{}
	a.velocity.commandWrite = func(m message.Message) error { packets = append(packets, m.(*common.MessageTunnel)); return nil }
	return a, &now, &packets
}

func TestManualV2UsesManualWireAndRCOffWithoutRCChannels(t *testing.T) {
	a, _, packets := manualFixture(t)
	if err := a.velocityConfigError(); err != nil {
		t.Fatal(err)
	}
	if err := urp.ValidateCapabilities(a.Capabilities()); err != nil {
		t.Fatal(err)
	}
	if a.State().GetControl().GetSource() == urpv1.ControlSource_CONTROL_SOURCE_LOCAL {
		t.Fatal("native PX4 MANUAL was mistaken for RC authority while RC is OFF")
	}
	if a.State().GetMode().GetRc().GetPresent() {
		t.Fatal("fixture unexpectedly has RC channels")
	}
	if err := manualApply(a, nominalPoint(.1, 0)); err != nil {
		t.Fatal(err)
	}
	if err := a.velocityTick(); err != nil {
		t.Fatal(err)
	}
	if len(*packets) != 1 {
		t.Fatal("no manual packet")
	}
	p := manualMotion(t, (*packets)[0])
	if p.Name != "MANV2" || p.ArrayId != 0x4d41 || p.Data[16] != 1 || p.Data[17] != 2 {
		t.Fatal("keyboard entered mission wire", p)
	}
	a.mu.Lock()
	a.onRCLink(&common.MessageNamedValueFloat{Name: rcLinkKey, Value: 2, TimeBootMs: 1100}, a.now())
	a.mu.Unlock()
	if manualApply(a, nominalPoint(.1, 0)) == nil {
		t.Fatal("RC on accepted keyboard")
	}
	if err := a.velocityTick(); err != nil {
		t.Fatal(err)
	}
	if len(*packets) != 2 || (*packets)[1].Payload[4] != 5 {
		t.Fatal("RC takeover did not send authority END")
	}
	if a.State().GetMode().GetOperatingMode() != urpv1.OperatingMode_OPERATING_MODE_MANUAL || a.State().GetControl().GetSource() != urpv1.ControlSource_CONTROL_SOURCE_LOCAL {
		t.Fatal("RC on changed selected mode or did not claim local source")
	}
}

func TestManualV2NeverUsesRCChannelPositionsForModeOrLink(t *testing.T) {
	a, now, _ := manualFixture(t)
	for _, channels := range [][]uint16{{1500, 1500, 1000, 1500, 1500, 1500, 982, 2005}, {1500, 1500, 1000, 1500, 1500, 1500, 2005, 982}} {
		a.v.rc = channels
		a.v.rcAt = *now
		if a.State().GetMode().GetOperatingMode() != urpv1.OperatingMode_OPERATING_MODE_MANUAL {
			t.Fatal("switch selected mode")
		}
		if a.State().GetMode().GetRc().GetLinkState() != urpv1.RcLinkState_RC_LINK_STATE_OFF {
			t.Fatal("channels selected link state")
		}
	}
	a.v.rcLinkAt = time.Time{}
	if manualApply(a, nominalPoint(.1, 0)) == nil {
		t.Fatal("RC_CHANNELS fabricated OFF proof")
	}
}

func TestManualV2WebModesIndependentOfRC(t *testing.T) {
	for _, link := range []urpv1.RcLinkState{0, 1, 2} {
		for _, mode := range []urpv1.OperatingMode{urpv1.OperatingMode_OPERATING_MODE_MANUAL, urpv1.OperatingMode_OPERATING_MODE_MISSION, urpv1.OperatingMode_OPERATING_MODE_AI} {
			a, _, _ := manualFixture(t)
			a.v.rcLink = link
			e := &urpv1.CommandEnvelope{Command: &urpv1.CommandEnvelope_SetOperatingMode{SetOperatingMode: &urpv1.SetOperatingModeCommand{Mode: mode}}}
			r := a.Execute(context.Background(), e)
			if r.Status != urpv1.AckStatus_ACK_STATUS_APPLIED || a.State().GetMode().GetOperatingMode() != mode {
				t.Fatalf("link=%v mode=%v result=%+v", link, mode, r)
			}
			if mode != urpv1.OperatingMode_OPERATING_MODE_MANUAL && manualApply(a, nominalPoint(.1, 0)) == nil {
				t.Fatal("mission/AI received keyboard")
			}
		}
	}
}

func TestManualV2RCProofExpiresAndDoesNotReplay(t *testing.T) {
	a, now, packets := manualFixture(t)
	if err := manualApply(a, nominalPoint(.1, 0)); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Second)
	a.v.lastHB = *now
	if a.State().GetMode().GetRc().GetLinkStateFresh() {
		t.Fatal("expired link marked fresh")
	}
	if manualApply(a, nominalPoint(.1, 0)) == nil {
		t.Fatal("stale link proof accepted")
	}
	_ = a.velocityTick()
	if len(*packets) != 2 || (*packets)[1].Payload[4] != 5 {
		t.Fatal("stale keyboard authority did not end")
	}
}

// Exercise the real nominal-frame validation without a transport or robot.
func TestManualV2NominalFrameAgeContract(t *testing.T) {
	a, now, _ := manualFixture(t)
	cases := []struct {
		name   string
		age    float64
		wantOK bool
	}{
		{"zero", 0, true},
		{"below", 0.299, true},
		{"boundary", 0.30, true},
		{"above", math.Nextafter(0.30, math.Inf(1)), false},
		{"previously_accepted", 0.31, false},
		{"one_second", 1.0, false},
		{"negative", -0.001, false},
		{"nan", math.NaN(), false},
		{"positive_inf", math.Inf(1), false},
		{"negative_inf", math.Inf(-1), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, err := a.nominalFrame(0, .1, 0, tc.age, 2, 11, 123, *now)
			if tc.wantOK {
				if err != nil || p == nil {
					t.Fatalf("valid age %v rejected: %v", tc.age, err)
				}
				if p.Name != "MANV2" || p.ArrayId != 0x4d41 {
					t.Fatal("unexpected wire format")
				}
			} else if err == nil || p != nil {
				t.Fatalf("invalid age %v accepted", tc.age)
			}
		})
	}
}
