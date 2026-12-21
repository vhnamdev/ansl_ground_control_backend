package agent

import (
	"context"
	"encoding/json"
	"math"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
)

// reverseAdapter records reverse frames and, like a moving robot, advances the EV pose per frame.
type reverseAdapter struct {
	*transitionAdapter
	a        *Agent
	armed    atomic.Bool
	mu       sync.Mutex
	frames   [][2]float64
	begun    int
	ended    int
	beginErr error
	noSpeed  bool
	speed    float64 // m/s ground speed reported in State
	move     float64 // metres of EV motion per frame (0 = stuck)
	x        float64
	noEV     bool
}

func (s *reverseAdapter) State() *urpv1.RobotState {
	st := s.transitionAdapter.State()
	st.Mode.Armed = s.armed.Load()
	st.Mode.OperatingMode = urpv1.OperatingMode_OPERATING_MODE_MISSION
	s.mu.Lock()
	speed := s.speed
	if !s.noSpeed {
		st.GroundSpeedMps = &speed
	}
	s.mu.Unlock()
	return st
}
func (s *reverseAdapter) ReverseBegin(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.begun++
	return s.beginErr
}
func (s *reverseAdapter) ReverseFrame(x, yaw float64) error {
	s.mu.Lock()
	s.frames = append(s.frames, [2]float64{x, yaw})
	s.x -= s.move
	x0, noEV := s.x, s.noEV
	s.mu.Unlock()
	if !noEV {
		s.a.ev.accept(adapter.ExternalVisionSample{Quality: 100, Pos: [3]float32{float32(x0), 0, 0}}, time.Now())
	}
	return nil
}
func (s *reverseAdapter) ReverseEnd(context.Context) { s.mu.Lock(); s.ended++; s.mu.Unlock() }
func (s *reverseAdapter) counts() (frames, begun, ended int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.frames), s.begun, s.ended
}

type reverseRig struct {
	a    *Agent
	s    *reverseAdapter
	nav  *net.UDPConn
	seen chan map[string]any
}

func newReverseRig(t *testing.T) *reverseRig {
	t.Helper()
	a, base, _ := transitionFixture(t)
	s := &reverseAdapter{transitionAdapter: base, a: a, move: 0.05}
	s.armed.Store(true)
	a.adapter = s
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	a.cfg.NavUDPAddr = conn.LocalAddr().String()
	a.nav.taskID = "t1"
	a.ev.accept(adapter.ExternalVisionSample{Quality: 100}, time.Now())
	r := &reverseRig{a: a, s: s, nav: conn, seen: make(chan map[string]any, 16)}
	go func() {
		buf := make([]byte, 4096)
		for {
			n, _, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			var m map[string]any
			if json.Unmarshal(buf[:n], &m) == nil && m["type"] != "stop" {
				r.seen <- m
			}
		}
	}()
	return r
}

func (r *reverseRig) send(t *testing.T, seq int, dist float64, steer int) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"v": 1, "type": "reverse", "task_id": "t1", "seq": seq, "distance_m": dist, "steer": steer})
	if err := r.a.handleNav(b, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func (r *reverseRig) result(t *testing.T) map[string]any {
	t.Helper()
	select {
	case m := <-r.seen:
		if m["type"] != "reverse_result" {
			t.Fatal("unexpected datagram", m)
		}
		return m
	case <-time.After(3 * time.Second):
		t.Fatal("no reverse_result")
		return nil
	}
}

func TestOnboardReverseStreamsUntilDistance(t *testing.T) {
	r := newReverseRig(t)
	r.send(t, 1, 0.5, 1)
	m := r.result(t)
	if m["status"] != "done" || m["seq"].(float64) != 1 || m["task_id"] != "t1" || math.Abs(m["travelled_m"].(float64)-0.5) > 0.06 {
		t.Fatal(m)
	}
	frames, begun, ended := r.s.counts()
	if begun != 1 || ended != 1 || frames < 9 || frames > 12 {
		t.Fatal("begin/end/frames", begun, ended, frames)
	}
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	for _, f := range r.s.frames {
		if f[0] != -0.25 || (f[1] != 0.29 && f[1] != 0) {
			t.Fatal("frame outside the manual-v2 reverse profile", f)
		}
	}
	if fs := r.s.frames; fs[0][1] != 0 || fs[len(fs)-1][1] != 0.29 {
		t.Fatal("first 0.3 m must be straight, then steer", fs)
	}
}

func TestOnboardReverseSteerSignAndNoEVFallsBackToGroundSpeed(t *testing.T) {
	r := newReverseRig(t)
	r.s.noEV, r.s.speed = true, 1.0 // PX4 ground speed: 1 m/s makes 0.3 m in ~0.3 s
	r.a.ev.mu.Lock()
	r.a.ev.arrivals = nil
	r.a.ev.mu.Unlock()
	r.send(t, 1, 0.6, -1)
	m := r.result(t)
	r.s.mu.Lock()
	lastF := r.s.frames[len(r.s.frames)-1]
	r.s.mu.Unlock()
	if m["status"] != "done" || lastF[1] != -0.29 {
		t.Fatal(m, lastF)
	}
}

func TestOnboardReverseStopCancelsAtOnce(t *testing.T) {
	r := newReverseRig(t)
	r.send(t, 1, 3, 0)
	time.Sleep(200 * time.Millisecond)
	r.a.stopNav(context.Background())
	m := r.result(t)
	if m["status"] != "failed" || m["reason"] == "" {
		t.Fatal(m)
	}
	frames, _, ended := r.s.counts()
	time.Sleep(200 * time.Millisecond)
	if again, _, _ := r.s.counts(); again != frames || ended != 1 {
		t.Fatal("frames kept streaming after STOP")
	}
}

func TestOnboardReverseCancelledByAnyOperatorTraffic(t *testing.T) {
	for name, poke := range map[string]func(*Agent, *reverseRig){
		"command":  func(a *Agent, r *reverseRig) { a.onCommand(&nats.Msg{Data: nil}) },
		"setpoint": func(a *Agent, r *reverseRig) { a.onSetpoint(&nats.Msg{Data: nil}) },
		"lease revoke": func(a *Agent, r *reverseRig) {
			a.onLease(sendLease(a, urpv1.LeaseAction_LEASE_ACTION_REVOKE))
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newReverseRig(t)
			r.send(t, 1, 3, 0)
			time.Sleep(150 * time.Millisecond)
			poke(r.a, r)
			if m := r.result(t); m["status"] != "failed" {
				t.Fatal(m)
			}
		})
	}
}

func TestOnboardReverseLeaseRenewalDoesNotCancel(t *testing.T) {
	r := newReverseRig(t)
	r.send(t, 1, 0.5, 0)
	r.a.onLease(sendLease(r.a, urpv1.LeaseAction_LEASE_ACTION_RENEW))
	if m := r.result(t); m["status"] != "done" {
		t.Fatal(m)
	}
}

func TestOnboardReverseStopsOnDisarmAndTimeout(t *testing.T) {
	r := newReverseRig(t)
	r.send(t, 1, 3, 0)
	time.Sleep(150 * time.Millisecond)
	r.s.armed.Store(false)
	if m := r.result(t); m["status"] != "failed" || m["reason"] != "vehicle disarmed" {
		t.Fatal(m)
	}
	if _, _, ended := r.s.counts(); ended != 1 {
		t.Fatal("no End")
	}

	r = newReverseRig(t)
	r.a.nav.rev.max = 300 * time.Millisecond
	r.s.move = 0 // wheels spin, robot does not move
	r.send(t, 1, 2, 0)
	m := r.result(t)
	if m["status"] != "failed" || m["travelled_m"].(float64) != 0 {
		t.Fatal(m)
	}
}

func TestOnboardReverseLinkLossStops(t *testing.T) {
	r := newReverseRig(t)
	r.a.nc = &nats.Conn{} // never connected
	r.send(t, 1, 2, 0)
	if m := r.result(t); m["status"] != "failed" {
		t.Fatal(m)
	}
	if frames, _, _ := r.s.counts(); frames != 0 {
		t.Fatal("moved without a link")
	}
}

func TestOnboardReverseRefusals(t *testing.T) {
	for name, tweak := range map[string]func(*reverseRig){
		"operator manual session":  func(r *reverseRig) { r.a.ctlMu.Lock(); r.a.remoteActive = true; r.a.ctlMu.Unlock() },
		"operator command pending": func(r *reverseRig) { r.a.ctlMu.Lock(); r.a.manualTransitions = 1; r.a.ctlMu.Unlock() },
		"disarmed":                 func(r *reverseRig) { r.s.armed.Store(false) },
		"no matching task":         func(r *reverseRig) { r.a.nav.taskID = "other" },
		"adapter refuses":          func(r *reverseRig) { r.s.beginErr = context.DeadlineExceeded },
	} {
		t.Run(name, func(t *testing.T) {
			r := newReverseRig(t)
			tweak(r)
			r.send(t, 1, 2, 0)
			m := r.result(t)
			if m["status"] != "failed" || m["reason"] == "" {
				t.Fatal(m)
			}
			if frames, _, _ := r.s.counts(); frames != 0 {
				t.Fatal("moved after refusal")
			}
		})
	}
}

func TestOnboardReverseRejectsInvalidAndDeduplicates(t *testing.T) {
	r := newReverseRig(t)
	for _, wire := range []string{`{"v":1,"type":"reverse","task_id":"t1","seq":1,"distance_m":9,"steer":0}`,
		`{"v":1,"type":"reverse","task_id":"t1","seq":1,"distance_m":2,"steer":2}`,
		`{"v":1,"type":"reverse","task_id":"t1","seq":0,"distance_m":2,"steer":0}`} {
		if r.a.handleNav([]byte(wire), time.Now()) == nil {
			t.Fatal("accepted", wire)
		}
	}
	r.send(t, 1, 0.5, 0)
	r.send(t, 1, 0.5, 0) // retransmission while running
	first := r.result(t)
	r.send(t, 1, 0.5, 0) // retransmission after the result: same answer, no second reverse
	again := r.result(t)
	if first["status"] != "done" || again["status"] != "done" {
		t.Fatal(first, again)
	}
	if _, begun, _ := r.s.counts(); begun != 1 {
		t.Fatal("reverse ran twice", begun)
	}
}

func TestOnboardReverseBlocksQueuedMissionUploads(t *testing.T) {
	r := newReverseRig(t)
	r.a.nav.mu.Lock()
	r.a.nav.progress = &urpv1.NavProgress{TaskId: "t1", State: "reversing"}
	blocked := r.a.navBlockedLocked("t1")
	r.a.nav.mu.Unlock()
	if !blocked {
		t.Fatal("a mission upload could restart AUTO during the reverse")
	}
}

func sendLease(a *Agent, action urpv1.LeaseAction) *nats.Msg {
	b, _ := proto.Marshal(&urpv1.ControlLease{RobotId: a.cfg.RobotID, LeaseId: "isolated-lease", OperatorId: "op", TtlMs: 3000,
		ExpiresAtUnixNs: time.Now().Add(3 * time.Second).UnixNano(), Action: action})
	return &nats.Msg{Data: b}
}

func TestOnboardReverseWithoutDistanceSourceFailsEarly(t *testing.T) {
	r := newReverseRig(t)
	r.s.noSpeed = true
	r.a.ev.mu.Lock()
	r.a.ev.arrivals = nil
	r.a.ev.mu.Unlock()
	r.send(t, 1, 2, 0)
	m := r.result(t)
	if m["status"] != "failed" {
		t.Fatal(m)
	}
	if frames, begun, _ := r.s.counts(); frames != 0 || begun != 0 {
		t.Fatal("started blind", frames, begun)
	}
}

func TestOnboardReverseDedupIsPerTask(t *testing.T) {
	r := newReverseRig(t)
	r.send(t, 5, 0.5, 0)
	if m := r.result(t); m["status"] != "done" {
		t.Fatal(m)
	}
	// nav restarted: new task, seq back to 1 -> must run, not be taken for an old/cached request
	r.a.nav.mu.Lock()
	r.a.nav.taskID = "t2"
	r.a.nav.mu.Unlock()
	b, _ := json.Marshal(map[string]any{"v": 1, "type": "reverse", "task_id": "t2", "seq": 1, "distance_m": 0.5, "steer": 0})
	if err := r.a.handleNav(b, time.Now()); err != nil {
		t.Fatal(err)
	}
	m := r.result(t)
	if m["status"] != "done" || m["task_id"] != "t2" || m["seq"].(float64) != 1 {
		t.Fatal(m)
	}
	if _, begun, _ := r.s.counts(); begun != 2 {
		t.Fatal("second task's reverse did not run", begun)
	}
}
