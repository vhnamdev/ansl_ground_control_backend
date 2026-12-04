package agent

import (
	"encoding/binary"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/ansl/ground-control/backend/internal/edge/adapter"
)

func evDatagram(mut func(b []byte)) []byte {
	b := make([]byte, evDatagramBytes)
	copy(b, "OOD1")
	binary.LittleEndian.PutUint64(b[4:], 1_800_000_000_000_000)
	b[12] = 2
	put := func(off int, vs ...float32) {
		for i, v := range vs {
			binary.LittleEndian.PutUint32(b[off+4*i:], math.Float32bits(v))
		}
	}
	put(16, 1, 2, 3)
	put(28, 1, 0, 0, 0)
	put(44, 0.1, 0, 0)
	put(56, float32(math.NaN()), 100)
	if mut != nil {
		mut(b)
	}
	return b
}

func TestParseEVDatagram(t *testing.T) {
	s, err := parseEVDatagram(evDatagram(nil))
	if err != nil || s.StampUS != 1_800_000_000_000_000 || s.ResetCounter != 2 || s.Pos != [3]float32{1, 2, 3} ||
		s.Quat != [4]float32{1, 0, 0, 0} || s.Vel[0] != 0.1 || !math.IsNaN(float64(s.PosVar)) || s.Quality != 100 {
		t.Fatalf("%+v %v", s, err)
	}
	nan := math.Float32bits(float32(math.NaN()))
	bad := map[string]func(b []byte){
		"magic":    func(b []byte) { b[3] = '2' },
		"nan pos":  func(b []byte) { binary.LittleEndian.PutUint32(b[16:], nan) },
		"inf vel":  func(b []byte) { binary.LittleEndian.PutUint32(b[48:], math.Float32bits(float32(math.Inf(1)))) },
		"quat":     func(b []byte) { binary.LittleEndian.PutUint32(b[28:], math.Float32bits(1.2)) },
		"quality":  func(b []byte) { binary.LittleEndian.PutUint32(b[60:], math.Float32bits(101)) },
		"var inf":  func(b []byte) { binary.LittleEndian.PutUint32(b[56:], math.Float32bits(float32(math.Inf(1)))) },
		"quat nan": func(b []byte) { binary.LittleEndian.PutUint32(b[32:], nan) },
	}
	for name, mut := range bad {
		if _, err := parseEVDatagram(evDatagram(mut)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	for _, n := range []int{0, 63, 65} {
		d := append(evDatagram(nil), make([]byte, 8)...)[:n]
		if _, err := parseEVDatagram(d); err == nil {
			t.Errorf("len %d accepted", n)
		}
	}
}

func TestEVModesAndOrigin(t *testing.T) {
	for in, want := range map[string]EVMode{"": EVModeOff, "off": EVModeOff, "Observe": EVModeObserve, "send": EVModeSend} {
		if m, err := ParseEVMode(in); err != nil || m != want {
			t.Errorf("%q -> %v %v", in, m, err)
		}
	}
	if _, err := ParseEVMode("on"); err == nil {
		t.Error("on accepted")
	}
	o, err := ParseEVOrigin("21.0288, 105.8525, 12.5")
	if err != nil || o.Lat != 21.0288 || o.Lon != 105.8525 || o.AltM != 12.5 {
		t.Fatalf("%+v %v", o, err)
	}
	if o, err := ParseEVOrigin(""); o != nil || err != nil {
		t.Fatal("empty origin")
	}
	for _, s := range []string{"1,2", "a,b,c", "91,0,0", "0,181,0", "1,2,3,4", "NaN,0,0"} {
		if _, err := ParseEVOrigin(s); err == nil {
			t.Errorf("%q accepted", s)
		}
	}
}

type fakeFwd struct {
	n   int
	err error
}

func (f *fakeFwd) SendExternalVision(adapter.ExternalVisionSample) error { f.n++; return f.err }

func TestEVObserveNeverForwardsAndReports(t *testing.T) {
	a := &Agent{}
	a.ev.mode = EVModeObserve
	t0 := time.Unix(1_800_000_000, 0)
	for i := 0; i < 11; i++ {
		a.handleEV(evDatagram(nil), nil, t0.Add(time.Duration(i)*100*time.Millisecond))
	}
	a.handleEV([]byte("junk"), nil, t0)
	st := a.ev.status(t0.Add(time.Second + 50*time.Millisecond))
	if !st.Healthy || st.Name != "external_vision" || !strings.HasPrefix(st.Message, "observe: 10.0 Hz, last 0.05 s ago") ||
		!strings.Contains(st.Message, "malformed=1") || strings.Contains(st.Message, "sent=") {
		t.Fatalf("%+v", st)
	}
	// Stale after 0.5 s without datagrams.
	if st := a.ev.status(t0.Add(2 * time.Second)); st.Healthy {
		t.Fatalf("healthy while stale: %+v", st)
	}
}

func TestEVSendForwardsOnlyValidAndNothingWhenSilent(t *testing.T) {
	a := &Agent{}
	a.ev.mode = EVModeSend
	f := &fakeFwd{}
	now := time.Now()
	a.handleEV(evDatagram(nil), f, now)
	a.handleEV(evDatagram(func(b []byte) { b[0] = 'X' }), f, now)
	if f.n != 1 {
		t.Fatalf("forwarded %d", f.n)
	}
	// No datagram, no send: the forwarder is only ever called from handleEV.
	time.Sleep(600 * time.Millisecond)
	if f.n != 1 {
		t.Fatal("sent without a datagram")
	}
	f.err = errors.New("no link")
	a.handleEV(evDatagram(nil), f, now)
	if m := a.ev.status(now).Message; !strings.Contains(m, "sent=1 send_errors=1 (no link)") {
		t.Fatal(m)
	}
}

func TestEVSendSkipsQualityZero(t *testing.T) {
	a := &Agent{}
	a.ev.mode = EVModeSend
	f := &fakeFwd{}
	now := time.Now()
	a.handleEV(evDatagram(func(b []byte) { binary.LittleEndian.PutUint32(b[60:], math.Float32bits(0)) }), f, now)
	if f.n != 0 {
		t.Fatalf("forwarded an unhealthy (quality 0) SLAM sample")
	}
	a.handleEV(evDatagram(nil), f, now)
	if f.n != 1 {
		t.Fatalf("healthy sample not forwarded: %d", f.n)
	}
}
