package mavlink

import (
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"math"
	"testing"
	"time"

	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
	"github.com/bluenviron/gomavlib/v3/pkg/message"

	"github.com/ansl/ground-control/backend/internal/edge/adapter"
)

func rotate(q [4]float32, v [3]float32) [3]float64 {
	w, x, y, z := float64(q[0]), float64(q[1]), float64(q[2]), float64(q[3])
	vx, vy, vz := float64(v[0]), float64(v[1]), float64(v[2])
	return [3]float64{
		(1-2*(y*y+z*z))*vx + 2*(x*y-w*z)*vy + 2*(x*z+w*y)*vz,
		2*(x*y+w*z)*vx + (1-2*(x*x+z*z))*vy + 2*(y*z-w*x)*vz,
		2*(x*z-w*y)*vx + 2*(y*z+w*x)*vy + (1-2*(x*x+y*y))*vz,
	}
}

func yawOf(q [4]float32) float64 {
	w, x, y, z := float64(q[0]), float64(q[1]), float64(q[2]), float64(q[3])
	return math.Atan2(2*(w*z+x*y), 1-2*(y*y+z*z))
}

func TestFLUtoFRDQuaternion(t *testing.T) {
	s, c := float32(math.Sin(math.Pi/4)), float32(math.Cos(math.Pi/4))
	// FLU yaw +90 deg (turn left) is yaw -90 deg in FRD (clockwise positive from above, z down).
	if y := yawOf(flu2frdQuat([4]float32{c, 0, 0, s})); math.Abs(y+math.Pi/2) > 1e-6 {
		t.Fatalf("yaw %v", y)
	}
	// Roll about the forward axis is unchanged; pitch up (FLU +y rotation lowers the nose) flips sign.
	if q := flu2frdQuat([4]float32{c, s, 0, 0}); q != [4]float32{c, s, 0, 0} {
		t.Fatalf("roll %v", q)
	}
	if q := flu2frdQuat([4]float32{c, 0, s, 0}); q != [4]float32{c, 0, -s, 0} {
		t.Fatalf("pitch %v", q)
	}
	// Consistency: world-frame velocity seen from the FRD body, rotated by the FRD quaternion, is the FRD world velocity.
	q := [4]float32{0.5, 0.5, -0.5, 0.5}
	v := [3]float32{1, 2, 3}
	got := rotate(flu2frdQuat(q), worldToBodyFRD(q, v))
	want := [3]float64{1, -2, -3}
	for i := range got {
		if math.Abs(got[i]-want[i]) > 1e-5 {
			t.Fatalf("body velocity %v want %v", got, want)
		}
	}
}

func TestBuildOdometryFields(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := adapter.ExternalVisionSample{StampUS: uint64(now.UnixMicro()) - 50_000, ResetCounter: 3,
		Pos: [3]float32{1, 2, 3}, Quat: [4]float32{1, 0, 0, 0}, PosVar: 0.04, Quality: 100}
	m := buildOdometry(s, now)
	if m.GetID() != 331 || m.TimeUsec != s.StampUS || m.FrameId != common.MAV_FRAME_LOCAL_NED ||
		m.ChildFrameId != common.MAV_FRAME_BODY_FRD || m.EstimatorType != common.MAV_ESTIMATOR_TYPE_VISION ||
		m.ResetCounter != 3 || m.Quality != 100 {
		t.Fatalf("%+v", m)
	}
	if m.X != 1 || m.Y != -2 || m.Z != -3 || m.Q != [4]float32{1, 0, 0, 0} {
		t.Fatalf("pose %+v", m)
	}
	if !math.IsNaN(float64(m.Vx)) || !math.IsNaN(float64(m.VelocityCovariance[0])) {
		t.Fatalf("zero twist must be sent as unknown: %+v", m)
	}
	if m.PoseCovariance[0] != 0.04 || m.PoseCovariance[6] != 0.04 || m.PoseCovariance[11] != 0.04 || m.PoseCovariance[1] != 0 {
		t.Fatalf("cov %v", m.PoseCovariance)
	}
	s.PosVar = float32(math.NaN())
	s.Vel = [3]float32{1, 0, 0}
	m = buildOdometry(s, now)
	if !math.IsNaN(float64(m.PoseCovariance[0])) || m.Vx != 1 || m.Vy != 0 {
		t.Fatalf("%+v", m)
	}
	// Stamp far from the companion clock: arrival time instead.
	s.StampUS = 12345
	if m = buildOdometry(s, now); m.TimeUsec != uint64(now.UnixMicro()) {
		t.Fatalf("time_usec %d", m.TimeUsec)
	}
}

type evRig struct {
	a    *Adapter
	sent []message.Message
}

func newEVRig(send bool, origin *adapter.ExternalVisionOrigin) *evRig {
	a, _ := newTestAdapter()
	a.cfg.ExternalVisionSend, a.cfg.ExternalVisionOrigin = send, origin
	r := &evRig{a: a}
	a.ev.write = func(m message.Message) error { r.sent = append(r.sent, m); return nil }
	a.v.sysID = 1
	return r
}

func TestEVNeverSendsUnlessEnabled(t *testing.T) {
	r := newEVRig(false, &adapter.ExternalVisionOrigin{Lat: 21, Lon: 105})
	if err := r.a.SendExternalVision(adapter.ExternalVisionSample{Quat: [4]float32{1, 0, 0, 0}}); err == nil {
		t.Fatal("send must be refused")
	}
	r.a.replyTimesync(1, 1, &common.MessageTimesync{Ts1: 5})
	if len(r.sent) != 0 {
		t.Fatalf("transmitted %v", r.sent)
	}
}

func TestEVSendOriginOnceThenOdometry(t *testing.T) {
	r := newEVRig(true, &adapter.ExternalVisionOrigin{Lat: 21.0288, Lon: 105.8525, AltM: 12.5})
	s := adapter.ExternalVisionSample{Quat: [4]float32{1, 0, 0, 0}}
	for i := 0; i < 3; i++ {
		if err := r.a.SendExternalVision(s); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.sent) != 4 {
		t.Fatalf("want origin + 3 odometry, got %d", len(r.sent))
	}
	o, ok := r.sent[0].(*common.MessageSetGpsGlobalOrigin)
	if !ok || o.TargetSystem != 1 || o.Latitude != 210288000 || o.Longitude != 1058525000 || o.Altitude != 12500 {
		t.Fatalf("origin %#v", r.sent[0])
	}
	for _, m := range r.sent[1:] {
		if _, ok := m.(*common.MessageOdometry); !ok {
			t.Fatalf("%T", m)
		}
	}
	// Reconnect (new link) resends the origin.
	r.sent = nil
	r.a.ev = evState{write: func(m message.Message) error { r.sent = append(r.sent, m); return nil }}
	_ = r.a.SendExternalVision(s)
	if _, ok := r.sent[0].(*common.MessageSetGpsGlobalOrigin); !ok || len(r.sent) != 2 {
		t.Fatalf("%v", r.sent)
	}
}

func TestEVNoOriginConfigured(t *testing.T) {
	r := newEVRig(true, nil)
	_ = r.a.SendExternalVision(adapter.ExternalVisionSample{Quat: [4]float32{1, 0, 0, 0}})
	if len(r.sent) != 1 {
		t.Fatalf("%v", r.sent)
	}
}

func TestEVTimesyncReply(t *testing.T) {
	r := newEVRig(true, nil)
	r.a.replyTimesync(1, 1, &common.MessageTimesync{Ts1: 777})
	if len(r.sent) != 1 {
		t.Fatal("no reply")
	}
	ts := r.sent[0].(*common.MessageTimesync)
	if ts.Ts1 != 777 || ts.Tc1 != r.a.now().UnixNano() || ts.TargetSystem != 1 {
		t.Fatalf("%+v", ts)
	}
	r.sent = nil
	r.a.replyTimesync(1, 1, &common.MessageTimesync{Tc1: 5, Ts1: 777}) // a response, not a request
	r.a.replyTimesync(9, 1, &common.MessageTimesync{Ts1: 777})         // not our autopilot
	if len(r.sent) != 0 {
		t.Fatalf("%v", r.sent)
	}
}

func TestEVOriginRepeatsEverySecond(t *testing.T) {
	r := newEVRig(true, &adapter.ExternalVisionOrigin{Lat: 36.365227, Lon: 127.345838, AltM: 25.111})
	t0 := time.Unix(1_800_000_000, 0)
	clock := t0
	r.a.now = func() time.Time { return clock }
	s := adapter.ExternalVisionSample{Quat: [4]float32{1, 0, 0, 0}}
	origins := func() (n int) {
		for _, m := range r.sent {
			if _, ok := m.(*common.MessageSetGpsGlobalOrigin); ok {
				n++
			}
		}
		return
	}
	for _, dt := range []time.Duration{0, 300 * time.Millisecond, 900 * time.Millisecond, 1000 * time.Millisecond, 1500 * time.Millisecond, 2100 * time.Millisecond} {
		clock = t0.Add(dt)
		_ = r.a.SendExternalVision(s)
	}
	if n := origins(); n != 3 { // at 0 s, 1.0 s and 2.1 s
		t.Fatalf("origin sent %d times, want 3", n)
	}
}

func TestEVLiveMakesGlobalPositionValidWithoutGPS(t *testing.T) {
	a, _ := newTestAdapter()
	now := time.Unix(1_800_000_000, 0)
	a.now = func() time.Time { return now }
	a.cfg.ExternalVisionSend = true
	a.v.pos, a.v.posAt = &urpv1.GeoPosition{LatitudeDeg: 36.365227, LongitudeDeg: 127.345838}, now
	a.v.lastHB = now // a live link, else State() is nil
	if a.State().GetPositionValid() {
		t.Fatal("valid with neither GPS fix nor SLAM stream")
	}
	a.ev.sentAt = now.Add(-200 * time.Millisecond)
	if !a.State().GetPositionValid() {
		t.Fatal("SLAM-fed global position should be valid while the stream is live")
	}
	a.ev.sentAt = now.Add(-2 * time.Second)
	if a.State().GetPositionValid() {
		t.Fatal("stale SLAM stream must not keep the position valid")
	}
}

func TestEVOriginStopsOnceGlobalPositionExists(t *testing.T) {
	r := newEVRig(true, &adapter.ExternalVisionOrigin{Lat: 36.365227, Lon: 127.345838, AltM: 25.111})
	clock := time.Unix(1_800_000_000, 0)
	r.a.now = func() time.Time { return clock }
	s := adapter.ExternalVisionSample{Quat: [4]float32{1, 0, 0, 0}}
	count := func() (n int) {
		for _, m := range r.sent {
			if _, ok := m.(*common.MessageSetGpsGlobalOrigin); ok {
				n++
			}
		}
		return
	}
	_ = r.a.SendExternalVision(s)
	r.a.v.pos, r.a.v.posAt = &urpv1.GeoPosition{LatitudeDeg: 36.365227}, clock // PX4 now publishes a global position
	for i := 1; i <= 5; i++ {
		clock = clock.Add(time.Second)
		r.a.v.posAt = clock
		_ = r.a.SendExternalVision(s)
	}
	if n := count(); n != 1 {
		t.Fatalf("origin sent %d times after the global position appeared, want 1", n)
	}
	clock = clock.Add(5 * time.Second) // global position lost (PX4 reboot): origin again
	_ = r.a.SendExternalVision(s)
	if n := count(); n != 2 {
		t.Fatalf("origin not resent after losing global position: %d", n)
	}
}
