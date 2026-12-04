package agent

import (
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
)

type recFwd struct {
	got []adapter.ExternalVisionSample
}

func (r *recFwd) SendExternalVision(s adapter.ExternalVisionSample) error {
	r.got = append(r.got, s)
	return nil
}

type armStub struct {
	adapter.Adapter
	armed bool
}

func (s *armStub) State() *urpv1.RobotState {
	return &urpv1.RobotState{Mode: &urpv1.ModeState{Armed: s.armed}}
}

func (s *armStub) Identity() *urpv1.RobotIdentity { return &urpv1.RobotIdentity{RobotId: "ugv-201"} }

func frameAgent(t *testing.T, stub *armStub) *Agent {
	a := New(Config{RobotID: "ugv-201", EVMode: EVModeSend}, slog.New(slog.DiscardHandler), stub)
	a.ev.mode = EVModeSend
	a.frame.path = filepath.Join(t.TempDir(), "sub", "frame.json")
	return a
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-4 }

// evDatagram has reset_counter 2 = session 3, pos (1,2,3), identity quaternion.
func TestFrameAlignmentTransformsStalesAndClears(t *testing.T) {
	stub := &armStub{}
	a := frameAgent(t, stub)
	f := &recFwd{}
	now := time.Now()
	a.handleEV(evDatagram(nil), f, now)
	if st := a.frame.status(a.ev.currentSession()); st.Message != "own" || !st.Healthy {
		t.Fatalf("%+v", st)
	}

	// Wrong session is refused and changes nothing.
	if err := a.frame.apply(&urpv1.SetFrameAlignmentCommand{XM: 10, ReferenceRobotId: "ugv-202", SlamSession: 4}, a.ev.currentSession()); err == nil {
		t.Fatal("alignment for another SLAM session accepted")
	}
	stub.armed = true
	if r := a.applyFrameAlignment(&urpv1.SetFrameAlignmentCommand{Clear: true}); r.Status != urpv1.AckStatus_ACK_STATUS_REJECTED {
		t.Fatalf("applied while armed: %+v", r)
	}
	stub.armed = false
	if r := a.applyFrameAlignment(&urpv1.SetFrameAlignmentCommand{XM: 10, YM: -1, YawRad: math.Pi / 2, ReferenceRobotId: "ugv-202", SlamSession: 3}); r.Status != urpv1.AckStatus_ACK_STATUS_APPLIED {
		t.Fatalf("%+v", r)
	}
	a.handleEV(evDatagram(nil), f, now)
	s := f.got[len(f.got)-1]
	// R(90°)·(1,2) + (10,-1) = (-2+10, 1-1).
	if !near(float64(s.Pos[0]), 8) || !near(float64(s.Pos[1]), 0) || s.Pos[2] != 3 {
		t.Fatalf("pos %v", s.Pos)
	}
	q := s.Quat
	if yaw := math.Atan2(2*float64(q[0]*q[3]+q[1]*q[2]), 1-2*float64(q[2]*q[2]+q[3]*q[3])); !near(yaw, math.Pi/2) {
		t.Fatalf("yaw %v", yaw)
	}
	if s.ResetCounter != 3 { // 2 + epoch 1: EKF2 resets to the jump
		t.Fatalf("reset counter %d", s.ResetCounter)
	}
	if st := a.frame.status(a.ev.currentSession()); st.Message != "aligned ref=ugv-202 session=3" || !st.Healthy {
		t.Fatalf("%+v", st)
	}

	// Persisted: a new agent (edge restart) loads it.
	b := &Agent{}
	b.frame.path = a.frame.path
	if err := b.frame.load(); err != nil || b.frame.a != a.frame.a {
		t.Fatalf("load %v %+v", err, b.frame.a)
	}

	// SLAM restart (reset_counter 3 = session 4): stale, nothing forwarded.
	n := len(f.got)
	a.handleEV(evDatagram(func(d []byte) { d[12] = 3 }), f, now)
	if len(f.got) != n {
		t.Fatal("forwarded a pose with a stale alignment")
	}
	if st := a.frame.status(a.ev.currentSession()); st.Healthy || st.Message != "stale ref=ugv-202 session=3 current=4" {
		t.Fatalf("%+v", st)
	}

	// Clear: own frame again, epoch bumped once more.
	if r := a.applyFrameAlignment(&urpv1.SetFrameAlignmentCommand{Clear: true}); r.Status != urpv1.AckStatus_ACK_STATUS_APPLIED {
		t.Fatalf("%+v", r)
	}
	a.handleEV(evDatagram(func(d []byte) { d[12] = 3 }), f, now)
	if s := f.got[len(f.got)-1]; s.Pos[0] != 1 || s.ResetCounter != 5 {
		t.Fatalf("after clear %+v", s)
	}
}

func TestFrameAlignmentUnreadableFileFailsClosed(t *testing.T) {
	p := filepath.Join(t.TempDir(), "frame.json")
	if err := os.WriteFile(p, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := &Agent{}
	a.frame.path = p
	if err := a.frame.load(); err == nil {
		t.Fatal("corrupt file loaded")
	}
	a.frame.a = frameAlignment{Active: true, Ref: "invalid-state-file"} // what Run does
	if _, ok := a.frame.transform(adapter.ExternalVisionSample{Quat: [4]float32{1}}, time.Now()); ok {
		t.Fatal("forwarding with an unreadable alignment")
	}
}

func TestFrameAlignmentNeedsSendModeAndValidFields(t *testing.T) {
	a := New(Config{RobotID: "ugv-201"}, slog.New(slog.DiscardHandler), &armStub{})
	if r := a.applyFrameAlignment(&urpv1.SetFrameAlignmentCommand{Clear: true}); r.Reason != urpv1.RejectReason_REJECT_REASON_NOT_SUPPORTED {
		t.Fatalf("%+v", r)
	}
	for _, c := range []*urpv1.SetFrameAlignmentCommand{
		{XM: math.NaN(), ReferenceRobotId: "r", SlamSession: 1},
		{XM: 1e5, ReferenceRobotId: "r", SlamSession: 1},
		{SlamSession: 1},
		{ReferenceRobotId: "r"},
	} {
		if validAlignment(c) == nil {
			t.Fatalf("accepted %+v", c)
		}
	}
}

// After a NUC reboot the reset counter restarts at 0, so the stored session can match by chance:
// a loaded alignment and one that saw an OOD1 pause are stale until re-applied.
func TestFrameAlignmentStaleAfterRestartOrGap(t *testing.T) {
	stub := &armStub{}
	a := frameAgent(t, stub)
	f := &recFwd{}
	now := time.Now()
	a.handleEV(evDatagram(nil), f, now) // session 3
	if r := a.applyFrameAlignment(&urpv1.SetFrameAlignmentCommand{XM: 1, ReferenceRobotId: "ugv-202", SlamSession: 3}); r.Status != urpv1.AckStatus_ACK_STATUS_APPLIED {
		t.Fatalf("%+v", r)
	}

	// Edge restart: same session number, still stale.
	b := frameAgent(t, stub)
	b.frame.path = a.frame.path
	if err := b.frame.load(); err != nil {
		t.Fatal(err)
	}
	fb := &recFwd{}
	b.handleEV(evDatagram(nil), fb, now)
	if len(fb.got) != 0 {
		t.Fatal("forwarded with an alignment loaded after an edge restart")
	}
	if st := b.frame.status(b.ev.currentSession()); st.Healthy || st.Message != "stale ref=ugv-202 session=3 current=3" {
		t.Fatalf("%+v", st)
	}

	// Stream gap > frameGap: stale; a new apply fixes it.
	n := len(f.got)
	a.handleEV(evDatagram(nil), f, now.Add(100*time.Millisecond))
	a.handleEV(evDatagram(nil), f, now.Add(3*time.Second))
	if len(f.got) != n+1 {
		t.Fatalf("forwarded %d after a gap, want %d", len(f.got), n+1)
	}
	if r := a.applyFrameAlignment(&urpv1.SetFrameAlignmentCommand{XM: 1, ReferenceRobotId: "ugv-202", SlamSession: 3}); r.Status != urpv1.AckStatus_ACK_STATUS_APPLIED {
		t.Fatalf("%+v", r)
	}
	a.handleEV(evDatagram(nil), f, now.Add(3100*time.Millisecond))
	if len(f.got) != n+2 {
		t.Fatal("not forwarding after re-align")
	}
}
