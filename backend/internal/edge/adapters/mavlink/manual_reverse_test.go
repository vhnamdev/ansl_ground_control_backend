package mavlink

import (
	"encoding/binary"
	"math"
	"testing"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
)

func reverseFrameValue(p *common.MessageDebugFloatArray, offset int) float64 {
	var b [4]byte
	for i := range b {
		b[i] = byte(p.Data[offset+i])
	}
	return float64(math.Float32frombits(binary.LittleEndian.Uint32(b[:])))
}

func TestManualReverseProfile(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		a, now, packets := manualFixture(t)
		a.cfg.ManualReverse = enabled
		// Construct capabilities from the real configuration, rather than the fixture's old announcement.
		caps := New(a.cfg).Capabilities()
		for _, c := range caps.Controls {
			if c.Kind == urpv1.CommandKind_COMMAND_KIND_VELOCITY_SETPOINT {
				if c.Limits.ForwardOnly != !enabled || c.Limits.MaxLinearXMps != .25 || c.Limits.MaxAngularZRadps != .3 || c.Limits.MinTurnRadiusM != velocityRadius {
					t.Fatal("unexpected limits", c)
				}
			}
		}
		err := manualApply(a, nominalPoint(-.2, .1))
		if !enabled {
			if err == nil {
				t.Fatal("default accepted reverse")
			}
			if _, err := a.nominalFrame(0, -.2, 0, 0, 2, 11, 1, *now); err == nil {
				t.Fatal("default encoded reverse")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		p := manualMotion(t, (*packets)[0])
		if p.Data[16] != 1 || p.ArrayId != 0x4d41 || math.Abs(reverseFrameValue(p, 4)+.2) > 1e-7 {
			t.Fatal("incorrect reverse frame", p)
		}
		for _, sp := range []*urpv1.VelocitySetpoint{nominalPoint(-.251, 0), nominalPoint(-.2, .301), nominalPoint(-.1, .2)} {
			if manualApply(a, sp) == nil {
				t.Fatal("accepted out-of-profile reverse", sp)
			}
		}
		a.cfg.Control = ControlMissionV2Velocity
		if !a.velocityCapability().Limits.ForwardOnly {
			t.Fatal("reverse leaked into mission profile")
		}
		if _, err := a.nominalFrame(0, -.2, 0, 0, 2, 11, 1, *now); err == nil {
			t.Fatal("MV2 encoded reverse")
		}
	}
}

func TestManualReverseDirectionChangeDwell(t *testing.T) {
	for _, initial := range []float64{.2, -.2} {
		a, now, packets := manualFixture(t)
		a.cfg.ManualReverse = true
		send := func(x, want float64) {
			t.Helper()
			// Keep authority proof live while samples refresh the 250 ms input deadline.
			a.v.lastHB, a.v.rcLinkAt, a.manual.received = *now, *now, *now
			if err := manualApply(a, nominalPoint(x, .1)); err != nil {
				t.Fatal(err)
			}
			p := manualMotion(t, (*packets)[len(*packets)-1])
			if got := reverseFrameValue(p, 4); math.Abs(got-want) > 1e-7 {
				t.Fatalf("at %v speed=%v want=%v", *now, got, want)
			}
			if got := reverseFrameValue(p, 8); math.Abs(got+.1) > 1e-7 {
				t.Fatalf("yaw changed: %v", got)
			}
		}
		send(initial, initial)
		*now = now.Add(10 * time.Millisecond)
		send(-initial, 0)
		*now = now.Add(150 * time.Millisecond)
		send(-initial, 0)
		*now = now.Add(149 * time.Millisecond)
		send(-initial, 0)
		*now = now.Add(time.Millisecond)
		send(-initial, -initial)
		*now = now.Add(time.Millisecond)
		send(initial, 0)
	}
}

func TestMV2ReverseRejected(t *testing.T) {
	if _, err := mv2Frame(0, -.2, 0, 0, 2, 11, 1, time.Now()); err == nil {
		t.Fatal("MV2 accepted reverse")
	}
}
