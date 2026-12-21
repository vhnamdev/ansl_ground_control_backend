package agent

import (
	"context"
	"encoding/json"
	"math"
	"testing"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/ansl/ground-control/backend/internal/edge/adapters/mavlink/fakepx4"
	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
	"google.golang.org/protobuf/proto"
)

const onboardMissionJSON = `{"v":1,"type":"mission","task_id":"t1","seq":1,"waypoints":[{"x":2,"y":0},{"x":0,"y":2}],"speed_mps":0.25}`

type navMissionAdapter struct {
	*transitionAdapter
	mission *urpv1.Mission
	uploads int
	armed   bool
	block   bool
	entered chan struct{}
}

func (s *navMissionAdapter) State() *urpv1.RobotState {
	st := s.transitionAdapter.State()
	st.Mode.Armed = s.armed
	return st
}
func (s *navMissionAdapter) Identity() *urpv1.RobotIdentity {
	return &urpv1.RobotIdentity{RobotId: "isolated-manual-transition", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV}
}
func (s *navMissionAdapter) StoreOnboardMission(ctx context.Context, m *urpv1.Mission, _ string) (string, error) {
	if s.block {
		close(s.entered)
		<-ctx.Done()
		return "", ctx.Err()
	}
	s.mission = proto.Clone(m).(*urpv1.Mission)
	s.uploads++
	return "checksum", nil
}
func navMissionFixture(t *testing.T) (*Agent, *navMissionAdapter, time.Time) {
	t.Helper()
	a, base, _ := transitionFixture(t)
	s := &navMissionAdapter{transitionAdapter: base, armed: true}
	a.adapter = s
	a.cfg.EVMode, a.cfg.EVOrigin = EVModeSend, &adapter.ExternalVisionOrigin{Lat: 21.03, Lon: 105.85}
	now := time.Now()
	a.nav.taskID, a.nav.expires = "t1", now.Add(time.Minute).UnixMilli()
	a.ev.accept(adapter.ExternalVisionSample{Quality: 100}, now)
	return a, s, now
}
func TestOnboardMissionConversionAndGates(t *testing.T) {
	a, s, now := navMissionFixture(t)
	if err := a.handleNav([]byte(onboardMissionJSON), now); err != nil {
		t.Fatal(err)
	}
	if s.uploads != 1 || s.mission.Defaults.SpeedMps != .25 || s.mission.Defaults.AcceptanceRadiusM != .5 {
		t.Fatal(s.mission)
	}
	north, west := s.mission.Items[0].Position, s.mission.Items[1].Position
	if north.LatitudeDeg <= 21.03 || math.Abs(north.LongitudeDeg-105.85) > 1e-10 {
		t.Fatal("+x must move north", north)
	}
	if west.LongitudeDeg >= 105.85 || math.Abs(west.LatitudeDeg-21.03) > 1e-10 {
		t.Fatal("+y must move west", west)
	}
	for _, data := range []string{onboardMissionJSON, replaceMissionSeq(t, 0), replaceMissionSeq(t, 2)} {
		if err := a.handleNav([]byte(data), now.Add(100*time.Millisecond)); err != nil && data != replaceMissionSeq(t, 0) {
			t.Fatal(err)
		}
	}
	if s.uploads != 1 {
		t.Fatal("duplicate/old/rate-limited upload accepted")
	}
	later := now.Add(time.Second)
	a.ev.accept(adapter.ExternalVisionSample{Quality: 100}, later)
	if err := a.handleNav([]byte(replaceMissionSeq(t, 2)), later); err != nil {
		t.Fatal(err)
	}
	if s.uploads != 2 {
		t.Fatal("new sequence not accepted")
	}
	s.armed = false
	if err := a.handleNav([]byte(replaceMissionSeq(t, 3)), later.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if s.uploads != 2 {
		t.Fatal("disarmed upload accepted")
	}
	a.stopNav(context.Background())
	s.armed = true
	if err := a.handleNav([]byte(replaceMissionSeq(t, 4)), later.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if s.uploads != 2 {
		t.Fatal("STOP allowed later mission")
	}
}
func replaceMissionSeq(t *testing.T, seq uint64) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(onboardMissionJSON), &m); err != nil {
		t.Fatal(err)
	}
	m["seq"] = seq
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
func TestOnboardMissionWaypointLimit(t *testing.T) {
	for n, ok := range map[int]bool{5: true, 6: false} {
		a, _, now := navMissionFixture(t)
		var wire map[string]json.RawMessage
		_ = json.Unmarshal([]byte(onboardMissionJSON), &wire)
		pts := make([]map[string]float64, n)
		for i := range pts {
			pts[i] = map[string]float64{"x": float64(i + 1), "y": 0}
		}
		wire["waypoints"], _ = json.Marshal(pts)
		data, _ := json.Marshal(wire)
		if err := a.handleNav(data, now); (err == nil) != ok {
			t.Fatalf("%d waypoints: err=%v want ok=%v", n, err, ok)
		}
	}
}
func TestOnboardMissionRejectsInvalidWaypointsAndStaleFrame(t *testing.T) {
	for _, points := range []string{`[]`, `[{"x":13,"y":0}]`, `[{"x":1e400,"y":0}]`, `[{"x":null,"y":0}]`, `[{"x":0}]`, `[null]`} {
		t.Run(points, func(t *testing.T) {
			a, s, now := navMissionFixture(t)
			var wire map[string]json.RawMessage
			_ = json.Unmarshal([]byte(onboardMissionJSON), &wire)
			wire["waypoints"] = json.RawMessage(points)
			data, _ := json.Marshal(wire)
			if err := a.handleNav(data, now); err == nil {
				t.Fatal("invalid waypoint accepted")
			}
			if s.uploads != 0 {
				t.Fatal("invalid upload reached PX4")
			}
		})
	}
	a, s, now := navMissionFixture(t)
	a.frame.a = frameAlignment{Active: true, Session: 99}
	if err := a.handleNav([]byte(onboardMissionJSON), now); err == nil || s.uploads != 0 {
		t.Fatal("stale frame accepted")
	}
	a.frame.a = frameAlignment{Active: true, Session: 1, X: 1, Y: 2, Yaw: math.Pi / 2}
	if err := a.handleNav([]byte(onboardMissionJSON), now); err != nil {
		t.Fatal(err)
	}
	lat, lon := navGlobal(a.cfg.EVOrigin, 1, -4)
	got := s.mission.Items[0].Position
	if math.Abs(got.LatitudeDeg-lat) > 1e-9 || math.Abs(got.LongitudeDeg-lon) > 1e-9 {
		t.Fatal("alignment differs from EV", got)
	}
}
func TestOnboardMissionStopCancelsUploadBeforeStart(t *testing.T) {
	a, s, now := navMissionFixture(t)
	s.block, s.entered = true, make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- a.handleNav([]byte(onboardMissionJSON), now) }()
	<-s.entered
	a.stopNav(context.Background())
	if err := <-done; err == nil {
		t.Fatal("cancelled upload succeeded")
	}
	select {
	case <-s.started:
		t.Fatal("late mission start after STOP")
	default:
	}
}
func TestOnboardMissionWaitingProgressHolds(t *testing.T) {
	a, s, now := navMissionFixture(t)
	if err := a.handleNav([]byte(onboardMissionJSON), now); err != nil {
		t.Fatal(err)
	}
	data := []byte(`{"v":1,"type":"progress","task_id":"t1","state":"stalled","pose":{"x":0,"y":0,"yaw":0},"path":[],"dist_left_m":0,"recoveries":0,"version":"test","unix_ms":1}`)
	if err := a.handleNav(data, now); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.held:
	default:
		t.Fatal("stale-input grace failed to HOLD PX4")
	}
}
func TestOnboardMissionStaleReportCancelsPendingUpload(t *testing.T) {
	a, s, now := navMissionFixture(t)
	s.block, s.entered = true, make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- a.handleNav([]byte(onboardMissionJSON), now) }()
	<-s.entered
	progress := []byte(`{"v":1,"type":"progress","task_id":"t1","state":"stalled","pose":{"x":0,"y":0,"yaw":0},"path":[],"dist_left_m":0,"recoveries":0,"version":"test","unix_ms":1}`)
	if err := a.handleNav(progress, now); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Fatal("stale report did not cancel the upload")
	}
	select {
	case <-s.started:
		t.Fatal("mission started after stale report")
	default:
	}
	select {
	case <-s.held:
	default:
		t.Fatal("no HOLD on stale report")
	}
}

func TestOnboardMissionQueuedBeforeHoldCannotRestart(t *testing.T) {
	a, s, now := navMissionFixture(t)
	a.nav.progress = &urpv1.NavProgress{TaskId: "t1", State: "stalled"}
	if err := a.handleNav([]byte(onboardMissionJSON), now); err != nil {
		t.Fatal(err)
	}
	if s.uploads != 0 {
		t.Fatal("queued mission restarted a stale-input hold")
	}
	a.nav.progress.State = "driving"
	if err := a.handleNav([]byte(onboardMissionJSON), now); err != nil {
		t.Fatal(err)
	}
	if s.uploads != 1 {
		t.Fatal("fresh driving did not resume")
	}
}
func TestOnboardMissionCAAndTaskGuards(t *testing.T) {
	a, s, now := navMissionFixture(t)
	a.cfg.CAUDPAddr = "configured"
	if err := a.handleNav([]byte(onboardMissionJSON), now); err == nil || s.uploads != 0 {
		t.Fatal("upload bypassed CA readiness")
	}
	a.ca.set(0, 0, now)
	a.nav.taskID = "new-task"
	if err := a.handleNav([]byte(onboardMissionJSON), now); err != nil || s.uploads != 0 {
		t.Fatal("old task replaced a new one")
	}
	a.nav.taskID, a.nav.expires = "t1", now.Add(-time.Second).UnixMilli()
	if err := a.handleNav([]byte(onboardMissionJSON), now); err != nil || s.uploads != 0 {
		t.Fatal("expired explore accepted")
	}
	a.nav.returning = true
	if err := a.handleNav([]byte(onboardMissionJSON), now); err != nil || s.uploads != 1 {
		t.Fatal("link-loss return blocked by old explore expiry", err)
	}
}

func TestOnboardRollingMissionAgainstFakePX4(t *testing.T) {
	a, px4 := runningPX4Mission(t)
	a.adapter = a.adapter.(*missionHoldSpy).Adapter
	now := time.Now()
	a.cfg.EVMode, a.cfg.EVOrigin = EVModeSend, &adapter.ExternalVisionOrigin{Lat: 21.03, Lon: 105.85}
	a.nav.taskID, a.nav.expires = "t1", now.Add(time.Minute).UnixMilli()
	a.ev.accept(adapter.ExternalVisionSample{Quality: 100}, now)
	if err := a.handleNav([]byte(onboardMissionJSON), now); err != nil {
		t.Fatal(err)
	}
	items := px4.Items()
	if len(items) != 3 || items[0].Command != common.MAV_CMD_DO_CHANGE_SPEED || items[0].Param2 != .25 {
		t.Fatal(items)
	}
	for _, item := range items[1:] {
		if item.Param2 != .5 {
			t.Fatal("acceptance radius", item)
		}
	}
	if items[1].X <= 210300000 || items[1].Y != 1058500000 || items[2].Y >= 1058500000 {
		t.Fatal("SLAM north/west signs", items)
	}
	if px4.Mode() != fakepx4.ModeMission {
		t.Fatal("did not remain AUTO.MISSION")
	}
	later := time.Now().Add(time.Second)
	a.ev.accept(adapter.ExternalVisionSample{Quality: 100}, later)
	if err := a.handleNav([]byte(replaceMissionSeq(t, 2)), later); err != nil {
		t.Fatal(err)
	}
	if a.nav.seq != 2 {
		t.Fatal("rolling replacement not started")
	}
}

func TestGPSGlobalAnchorsOnFixAndHeading(t *testing.T) {
	st := &urpv1.RobotState{PositionValid: true, HeadingDeg: 90, Position: &urpv1.GeoPosition{LatitudeDeg: 36.36, LongitudeDeg: 127.34}}
	// SLAM yaw 90 deg CCW at (5, 5): SLAM +y is the robot's forward, which faces east.
	s := adapter.ExternalVisionSample{Pos: [3]float32{5, 5, 0}, Quat: [4]float32{float32(math.Cos(math.Pi / 4)), 0, 0, float32(math.Sin(math.Pi / 4))}}
	lat, lon := gpsGlobal(st, s, 5, 7)
	if math.Abs(lat-36.36) > 1e-8 || lon <= 127.34 {
		t.Fatal("forward must move east", lat, lon)
	}
	n, e := (lat-36.36)*111195, (lon-127.34)*111195*math.Cos(36.36*math.Pi/180)
	if math.Abs(n) > .01 || math.Abs(e-2) > .01 {
		t.Fatal("2 m east expected", n, e)
	}
	lat, lon = gpsGlobal(st, s, 3, 5) // SLAM -x = robot's left = north when facing east
	if lat <= 36.36 || math.Abs(lon-127.34) > 1e-8 {
		t.Fatal("left must move north", lat, lon)
	}
}

func u32(v uint32) *uint32 { return &v }

func TestGPSHomeRoundTripAndProfile(t *testing.T) {
	st := &urpv1.RobotState{PositionValid: true, HeadingDeg: 70, Position: &urpv1.GeoPosition{LatitudeDeg: 36.36, LongitudeDeg: 127.34}}
	yaw := 0.6 // rotated/shifted SLAM frame
	s1 := adapter.ExternalVisionSample{Pos: [3]float32{5, -3, 0}, Quat: [4]float32{float32(math.Cos(yaw / 2)), 0, 0, float32(math.Sin(yaw / 2))}}
	s2 := adapter.ExternalVisionSample{Pos: [3]float32{-2, 4, 0}, Quat: [4]float32{float32(math.Cos(-0.9 / 2)), 0, 0, float32(math.Sin(-0.9 / 2))}}
	var h gpsHome
	t0 := time.Now()
	prog := func(task string, sess uint32, state string, home *urpv1.NavPose) *urpv1.NavProgress {
		return &urpv1.NavProgress{TaskId: task, State: state, SlamSession: u32(sess), Home: home}
	}
	if h.step(prog("a", 1, "driving", &urpv1.NavPose{X: 1, Y: 2}), st, s1, t0, t0, true) != nil || !h.set {
		t.Fatal("home must be recorded silently")
	}
	lat1 := h.lat
	// Restart: no set_home before a sample newer than the change, nor without an active task.
	if h.step(prog("a", 2, "stalled", nil), st, s2, t0, t0.Add(time.Second), true) != nil {
		t.Fatal("stale EV sample must not be used")
	}
	if h.step(prog("a", 2, "stalled", nil), st, s2, t0.Add(2*time.Second), t0.Add(2*time.Second), false) != nil {
		t.Fatal("no set_home without an active task")
	}
	at := t0.Add(3 * time.Second)
	msg := h.step(prog("a", 2, "stalled", nil), st, s2, at, at, true)
	if msg == nil || msg.Session != 2 || msg.Type != "set_home" {
		t.Fatal("set_home expected", msg)
	}
	lat, lon := gpsGlobal(st, s2, msg.X, msg.Y)
	if d := math.Hypot((lat-h.lat)*111195, (lon-h.lon)*111195*math.Cos(h.lat*math.Pi/180)); d > 0.2 {
		t.Fatal("round trip off by", d)
	}
	if h.step(prog("a", 2, "stalled", nil), st, s2, at, at.Add(500*time.Millisecond), true) != nil {
		t.Fatal("set_home must be rate limited")
	}
	if h.step(prog("a", 2, "driving", &urpv1.NavPose{X: msg.X, Y: msg.Y}), st, s2, at, at.Add(2*time.Second), true) != nil || h.session != 2 || h.lat != lat1 {
		t.Fatal("adopted home must neither resend nor re-record")
	}
	// A new home in the same session replaces lat/lon.
	st3 := &urpv1.RobotState{PositionValid: true, HeadingDeg: 70, Position: &urpv1.GeoPosition{LatitudeDeg: 36.37, LongitudeDeg: 127.35}}
	h.step(prog("a", 2, "driving", &urpv1.NavPose{X: 9, Y: 9}), st3, s2, at, at, true)
	if h.lat == lat1 {
		t.Fatal("new home in the same session must replace")
	}
	// New task with a new home replaces it too.
	h.step(prog("b", 2, "driving", &urpv1.NavPose{X: 4, Y: 4}), st, s2, at, at, true)
	if lat2, _ := gpsGlobal(st, s2, 4, 4); h.lat != lat2 {
		t.Fatal("new task home must replace")
	}
	// Reset (home gone, same session): the old home is never sent after a later restart.
	h.step(prog("b", 2, "idle", nil), st, s2, at, at, true)
	if h.set {
		t.Fatal("reset must clear the GPS home")
	}
	later := at.Add(10 * time.Second)
	if h.step(prog("b", 3, "stalled", nil), st, s2, later, later, true) != nil {
		t.Fatal("old home must not be sent after a reset")
	}
	// Crash loop: restart to N+1 then N+2; a sample from before the N+2 change must not be used.
	h.step(prog("b", 3, "driving", &urpv1.NavPose{X: 1, Y: 1}), st, s2, later, later, true)
	h.step(prog("b", 4, "stalled", nil), st, s2, later.Add(time.Second), later.Add(time.Second), true)
	mid := later.Add(2 * time.Second)
	if h.step(prog("b", 5, "stalled", nil), st, s2, mid.Add(-500*time.Millisecond), mid, true) != nil {
		t.Fatal("intermediate-session sample must not be used")
	}
	// SLAM profile: gpsHomeSync never calls step (gpsActive false), so nothing is recorded.
	a := &Agent{}
	a.gpsHomeSync(prog("c", 3, "driving", &urpv1.NavPose{X: 1, Y: 1}), t0)
	if a.nav.home.set {
		t.Fatal("SLAM profile must not record a GPS home")
	}
}
