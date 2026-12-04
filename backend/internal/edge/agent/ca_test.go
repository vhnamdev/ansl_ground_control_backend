package agent

import (
	"encoding/binary"
	"math"
	"testing"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

func caPacket(status byte, age float32) []byte {
	d := make([]byte, 9)
	copy(d, "OCA1")
	d[4] = status
	binary.LittleEndian.PutUint32(d[5:9], math.Float32bits(age))
	return d
}

func TestParseCADatagram(t *testing.T) {
	s, age, err := parseCADatagram(append(caPacket(4, 3.5), 1, 2))
	if err != nil || s != 4 || age != 3.5 {
		t.Fatalf("got %d %v %v", s, age, err)
	}
	bad := caPacket(0, 0)
	bad[0] = 'X'
	for name, d := range map[string][]byte{
		"short": caPacket(0, 0)[:8], "magic": bad, "status": caPacket(9, 0),
		"nan": caPacket(0, float32(math.NaN())), "neg": caPacket(0, -1), "inf": caPacket(0, float32(math.Inf(1))),
	} {
		if _, _, err := parseCADatagram(d); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestCAStaleness(t *testing.T) {
	var c caState
	now := time.Now()
	if s, _ := c.current(now); s != caStatusUnknown {
		t.Fatal("never seen must be UNKNOWN")
	}
	c.set(0, 0.1, now)
	if s, _ := c.current(now.Add(time.Second)); s != 0 {
		t.Fatal("fresh must be FORWARD")
	}
	if s, _ := c.current(now.Add(3 * time.Second)); s != caStatusUnknown {
		t.Fatal("stale must be UNKNOWN")
	}
}

func TestCAMissionGate(t *testing.T) {
	start, hold := urpv1.CommandKind_COMMAND_KIND_MISSION_START, urpv1.CommandKind_COMMAND_KIND_HOLD
	now := time.Now()
	off := &Agent{}
	if off.caRejectMessage(start, now) != "" {
		t.Fatal("CA not required must not gate")
	}
	a := &Agent{cfg: Config{CAUDPAddr: "127.0.0.1:1"}}
	if a.caRejectMessage(start, now) == "" {
		t.Fatal("UNKNOWN must reject")
	}
	for status, reject := range map[uint8]bool{0: false, 1: false, 2: false, 3: false, 4: true} {
		a.ca.set(status, 0, now)
		if got := a.caRejectMessage(start, now) != ""; got != reject {
			t.Errorf("status %d: reject=%v want %v", status, got, reject)
		}
	}
	a.ca.set(4, 0, now)
	if a.caRejectMessage(start, now) != "collision avoidance not ready: no LiDAR data" {
		t.Fatal("message")
	}
	if a.caRejectMessage(hold, now) != "" {
		t.Fatal("only MISSION_START is gated")
	}
}
