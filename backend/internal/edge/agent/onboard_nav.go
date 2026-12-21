package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/ansl/ground-control/backend/internal/urp"
)

const navMaxDatagram = 8 << 10

type onboardNav struct {
	sendMu        sync.Mutex // tasks and STOP must retain their cancellation order
	mu            sync.Mutex
	progress      *urpv1.NavProgress
	received      time.Time
	taskID        string
	expires       int64
	seq           uint64
	uploadAt      time.Time
	cancel        context.CancelFunc
	missionActive bool
	returning     bool
	seen          bool
	rev           reverseState
	home          gpsHome
}

func (n *onboardNav) snapshot() *urpv1.NavProgress {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.progress // immutable after receipt
}

func (n *onboardNav) status(now time.Time) *urpv1.AdapterStatus {
	n.mu.Lock()
	defer n.mu.Unlock()
	s := &urpv1.AdapterStatus{Name: "onboard_nav", Message: "not installed"}
	if n.seen {
		s.Message = "stale"
		if n.progress != nil && now.Sub(n.received) < 3*time.Second {
			s.Healthy, s.Message = true, "ok "+n.progress.State
		}
	}
	return s
}

func navDestination(address string) (*net.UDPAddr, error) {
	addr, err := net.ResolveUDPAddr("udp", address)
	if err != nil {
		return nil, err
	}
	if addr.IP == nil || !addr.IP.IsLoopback() || addr.Port == 0 {
		return nil, errors.New("onboard nav UDP destination must be loopback with a nonzero port")
	}
	return addr, nil
}

func (a *Agent) sendNav(ctx context.Context, payload any) error {
	a.nav.sendMu.Lock()
	defer a.nav.sendMu.Unlock()
	return a.sendNavLocked(ctx, payload)
}

func (a *Agent) sendNavLocked(ctx context.Context, payload any) error {
	if a.cfg.NavUDPAddr == "" {
		return errors.New("onboard navigation is disabled")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	addr, err := navDestination(a.cfg.NavUDPAddr)
	if err != nil {
		return err
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if len(data) > navMaxDatagram {
		return errors.New("onboard nav datagram exceeds 8 KB")
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "udp", addr.String())
	if err != nil {
		return err
	}
	defer conn.Close()
	deadline := time.Now().Add(200 * time.Millisecond)
	if until, ok := ctx.Deadline(); ok && until.Before(deadline) {
		deadline = until
	}
	if err := conn.SetWriteDeadline(deadline); err != nil {
		return err
	}
	// STOP may have canceled this task while the socket was opening.
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err = conn.Write(data)
	return err
}

func (a *Agent) forwardNavTask(ctx context.Context, t *urpv1.NavTaskCommand) adapter.Result {
	if a.cfg.NavUDPAddr == "" {
		return adapter.Rejected(urpv1.RejectReason_REJECT_REASON_NOT_SUPPORTED, "onboard navigation is disabled")
	}
	if err := urp.ValidateNavTask(t, time.Now()); err != nil {
		return adapter.Rejected(urpv1.RejectReason_REJECT_REASON_INVALID, err.Error())
	}
	kinds := map[urpv1.NavTaskKind]string{
		urpv1.NavTaskKind_NAV_TASK_KIND_EXPLORE: "explore", urpv1.NavTaskKind_NAV_TASK_KIND_GOTO: "goto",
		urpv1.NavTaskKind_NAV_TASK_KIND_RETURN_HOME: "return_home", urpv1.NavTaskKind_NAV_TASK_KIND_HOLD: "hold",
	}
	payload := struct {
		V       int                `json:"v"`
		Type    string             `json:"type"`
		TaskID  string             `json:"task_id"`
		Kind    string             `json:"kind"`
		Speed   float64            `json:"speed_mps"`
		Expires int64              `json:"expires_unix_ms"`
		Goal    map[string]float64 `json:"goal,omitempty"`
		Sector  map[string]float64 `json:"sector,omitempty"`
		MaxTime *uint32            `json:"max_time_s,omitempty"`
		Outdoor bool               `json:"outdoor"` // GPS profile: nav may chain waypoints through unknown cells
	}{V: 1, Type: "task", TaskID: t.TaskId, Kind: kinds[t.Kind], Speed: t.SpeedMps, Expires: t.ExpiresUnixMs, MaxTime: t.MaxTimeS, Outdoor: a.gpsActive()}
	if g := t.Goal; g != nil {
		payload.Goal = map[string]float64{"x": g.X, "y": g.Y, "tol_m": g.TolM}
	}
	if s := t.Sector; s != nil {
		payload.Sector = map[string]float64{"x": s.X, "y": s.Y, "yaw": s.Yaw}
	}
	a.nav.sendMu.Lock()
	defer a.nav.sendMu.Unlock()
	if err := a.sendNavLocked(ctx, payload); err != nil {
		return adapter.Result{Status: urpv1.AckStatus_ACK_STATUS_FAILED, Message: err.Error()}
	}
	a.nav.mu.Lock()
	if a.nav.cancel != nil {
		a.nav.cancel()
	}
	a.nav.taskID, a.nav.expires, a.nav.seq = t.TaskId, t.ExpiresUnixMs, 0
	a.nav.returning, a.nav.missionActive, a.nav.cancel = false, false, nil
	if t.Kind == urpv1.NavTaskKind_NAV_TASK_KIND_HOLD {
		a.nav.taskID = ""
		a.adapter.Hold("nav hold task")
	}
	a.nav.mu.Unlock()
	return adapter.Accepted("task forwarded to onboard navigation")
}

func (a *Agent) stopNav(ctx context.Context) {
	a.cancelReverse("STOP")
	a.nav.sendMu.Lock()
	defer a.nav.sendMu.Unlock()
	a.nav.mu.Lock()
	a.nav.taskID, a.nav.missionActive = "", false
	if a.nav.cancel != nil {
		a.nav.cancel()
	}
	a.nav.mu.Unlock()
	if a.cfg.NavUDPAddr != "" {
		if err := a.sendNavLocked(ctx, map[string]any{"v": 1, "type": "stop"}); err != nil {
			a.log.Warn("onboard nav STOP forwarding failed", "err", err)
		}
	}
}

// Missing coordinates are malformed, rather than silently becoming (0,0).
func navObject(data []byte, required ...string) (map[string]json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil {
		return nil, err
	}
	for _, key := range required {
		if v, ok := obj[key]; !ok || string(v) == "null" {
			return nil, fmt.Errorf("missing nav field %s", key)
		}
	}
	return obj, nil
}

func parseNavDatagram(data []byte) (*urpv1.NavProgress, *urpv1.NavRequest, error) {
	if len(data) == 0 || len(data) > navMaxDatagram || !utf8.Valid(data) {
		return nil, nil, errors.New("invalid nav datagram size or UTF-8")
	}
	obj, err := navObject(data, "v", "type", "task_id", "pose")
	if err != nil {
		return nil, nil, err
	}
	var wire struct {
		V                int                  `json:"v"`
		Type             string               `json:"type"`
		TaskID           string               `json:"task_id"`
		State            string               `json:"state"`
		JunctionDecision *string              `json:"junction_decision"`
		Pose             *urpv1.NavPose       `json:"pose"`
		Goal             *urpv1.NavPoint      `json:"goal"`
		Path             [][]*float64         `json:"path"`
		DistLeft         float64              `json:"dist_left_m"`
		Recoveries       uint32               `json:"recoveries"`
		Home             *urpv1.NavPose       `json:"home"`
		Session          *uint32              `json:"slam_session"`
		Version          string               `json:"version"`
		UnixMS           int64                `json:"unix_ms"`
		RequestID        string               `json:"request_id"`
		Kind             string               `json:"kind"`
		Reason           string               `json:"reason"`
		Options          []*urpv1.NavOption   `json:"options"`
		Gaps             []*urpv1.NavGap      `json:"gaps"`
		Map              *urpv1.NavMapSummary `json:"map"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return nil, nil, err
	}
	if wire.V != 1 {
		return nil, nil, errors.New("unsupported nav datagram version")
	}
	if _, err := navObject(obj["pose"], "x", "y", "yaw"); err != nil {
		return nil, nil, err
	}
	switch wire.Type {
	case "progress":
		if _, err := navObject(data, "state", "path", "dist_left_m", "recoveries", "version", "unix_ms"); err != nil {
			return nil, nil, err
		}
		if _, ok := obj["junction_decision"]; ok && wire.JunctionDecision == nil {
			return nil, nil, errors.New("junction decision must be a string when present")
		}
		for _, field := range []string{"goal", "home"} {
			if raw, ok := obj[field]; ok {
				keys := []string{"x", "y"}
				if field == "home" {
					keys = append(keys, "yaw")
				}
				if _, err := navObject(raw, keys...); err != nil {
					return nil, nil, err
				}
			}
		}
		p := &urpv1.NavProgress{TaskId: wire.TaskID, State: wire.State, Pose: wire.Pose, Goal: wire.Goal, DistLeftM: wire.DistLeft, Recoveries: wire.Recoveries, Home: wire.Home, SlamSession: wire.Session, Version: wire.Version, UnixMs: wire.UnixMS}
		p.JunctionDecision = wire.JunctionDecision
		if len(wire.Path) > 50 {
			return nil, nil, errors.New("nav path exceeds 50 points")
		}
		for _, point := range wire.Path {
			if len(point) != 2 || point[0] == nil || point[1] == nil {
				return nil, nil, errors.New("nav path point must have two coordinates")
			}
			p.Path = append(p.Path, &urpv1.NavPoint{X: *point[0], Y: *point[1]})
		}
		return p, nil, urp.ValidateNavProgress(p)
	case "request":
		if _, err := navObject(data, "request_id", "kind", "reason", "options"); err != nil {
			return nil, nil, err
		}
		var options []json.RawMessage
		if err := json.Unmarshal(obj["options"], &options); err != nil {
			return nil, nil, err
		}
		for _, o := range options {
			if _, err := navObject(o, "id", "label", "cost"); err != nil {
				return nil, nil, err
			}
		}
		var gaps []json.RawMessage
		if raw, ok := obj["gaps"]; ok {
			if err := json.Unmarshal(raw, &gaps); err != nil {
				return nil, nil, err
			}
		}
		for _, g := range gaps {
			if _, err := navObject(g, "id", "x", "y", "width_m", "dist_m", "reason"); err != nil {
				return nil, nil, err
			}
		}
		if raw, ok := obj["map"]; ok {
			if _, err := navObject(raw, "free_m2", "frontier_m", "min_x", "min_y", "max_x", "max_y"); err != nil {
				return nil, nil, err
			}
		}
		r := &urpv1.NavRequest{RequestId: wire.RequestID, TaskId: wire.TaskID, Kind: wire.Kind, Reason: wire.Reason, Pose: wire.Pose, Options: wire.Options, Gaps: wire.Gaps, Map: wire.Map}
		return nil, r, urp.ValidateNavRequest(r)
	default:
		return nil, nil, errors.New("unknown nav datagram type")
	}
}

func (a *Agent) handleNav(data []byte, now time.Time) error {
	if len(data) == 0 || len(data) > navMaxDatagram || !utf8.Valid(data) {
		return errors.New("invalid nav datagram")
	}
	var header struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return err
	}
	if header.Type == "mission" {
		return a.uploadNavMission(data, now)
	}
	if header.Type == "reverse" {
		return a.startReverse(data)
	}
	p, r, err := parseNavDatagram(data)
	if err != nil {
		return err
	}
	a.nav.mu.Lock()
	a.nav.seen = true
	a.nav.mu.Unlock()
	if p != nil {
		a.nav.mu.Lock()
		a.nav.progress, a.nav.received = p, now
		hold := (a.nav.missionActive || a.nav.cancel != nil) && p.TaskId == a.nav.taskID && (p.State == "waiting" || p.State == "stalled" || p.State == "holding" || p.State == "idle")
		if hold {
			a.nav.missionActive = false
			if a.nav.cancel != nil {
				a.nav.cancel()
				a.nav.cancel = nil
			}
		}
		a.nav.mu.Unlock()
		if hold {
			a.adapter.Hold("onboard nav " + p.State)
		}
		a.gpsHomeSync(p, now)
	} else {
		if r.Kind == "link_lost_returning" {
			a.nav.mu.Lock()
			if r.TaskId == a.nav.taskID {
				a.nav.returning = true
			}
			a.nav.mu.Unlock()
		}
		// Stable across retransmission and edge restart; scoped to this robot.
		id := uuid.NewSHA1(uuid.NameSpaceOID, []byte(a.cfg.RobotID+":nav:"+r.RequestId)).String()
		a.emitEvent(&urpv1.RobotEvent{EventId: id, Header: a.header("event"), Severity: urpv1.Severity_SEVERITY_INFO, Category: urpv1.EventCategory_EVENT_CATEGORY_MISSION, Code: "nav.request." + r.Kind, Message: r.Reason, NavRequest: r})
	}
	return nil
}

func (a *Agent) navHeartbeat(now time.Time) error {
	a.nav.sendMu.Lock()
	defer a.nav.sendMu.Unlock()
	if a.nc == nil || !a.nc.IsConnected() {
		return nil
	}
	return a.sendNavLocked(context.Background(), map[string]any{"v": 1, "type": "heartbeat", "unix_ms": now.UnixMilli()})
}

func (a *Agent) runOnboardNav(ctx context.Context, conn *net.UDPConn) {
	// Upload/read-back can take seconds; sensor holds and requests must keep being consumed.
	missions := make(chan []byte, 1)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case data := <-missions:
				if err := a.handleNav(data, time.Now()); err != nil {
					a.log.Debug("nav mission rejected", "err", err)
				}
			}
		}
	}()
	defer func() {
		a.nav.mu.Lock()
		if a.nav.cancel != nil {
			a.nav.cancel()
		}
		a.nav.mu.Unlock()
	}()
	go func() {
		// One extra byte detects truncation of any oversized datagram.
		buf := make([]byte, navMaxDatagram+1)
		for ctx.Err() == nil {
			_ = conn.SetReadDeadline(time.Now().Add(time.Second))
			n, _, err := conn.ReadFromUDP(buf)
			if err != nil {
				if ne, ok := err.(net.Error); ok && ne.Timeout() {
					continue
				}
				return
			}
			var header struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(buf[:n], &header) == nil && header.Type == "mission" {
				data := append([]byte(nil), buf[:n]...)
				select {
				case missions <- data:
				default:
					select {
					case <-missions:
					default:
					}
					select {
					case missions <- data:
					default:
					}
				}
				continue
			}
			// Bad input is dropped; it never refreshes health.
			_ = a.handleNav(buf[:n], time.Now())
		}
	}()
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			a.nav.mu.Lock()
			stale := (a.nav.missionActive || a.nav.cancel != nil) && now.Sub(a.nav.received) > 3*time.Second
			if stale {
				a.nav.missionActive = false
				if a.nav.cancel != nil {
					a.nav.cancel()
				}
			}
			a.nav.mu.Unlock()
			if stale {
				a.adapter.Hold("onboard nav reports stale")
			}
			if err := a.navHeartbeat(now); err != nil {
				a.log.Debug("nav heartbeat failed", "err", err)
			}
		}
	}
}

// Keep protobuf telemetry independent of future adapter mutation.
func (a *Agent) navProgress() *urpv1.NavProgress {
	if p := a.nav.snapshot(); p != nil {
		return proto.Clone(p).(*urpv1.NavProgress)
	}
	return nil
}

// A queued pre-hold mission cannot restart PX4 after a stale/waiting report.
func (a *Agent) navBlockedLocked(taskID string) bool {
	p := a.nav.progress
	if p == nil || p.TaskId != taskID {
		return false
	}
	switch p.State {
	case "waiting", "stalled", "holding", "idle", "reversing":
		return true
	}
	return false
}

// The optional rolling path is deliberately unavailable to ordinary remote uploads.
type onboardMissionStore interface {
	StoreOnboardMission(context.Context, *urpv1.Mission, string) (string, error)
}

func (a *Agent) uploadNavMission(data []byte, now time.Time) error {
	obj, err := navObject(data, "v", "task_id", "seq", "waypoints", "speed_mps")
	if err != nil {
		return err
	}
	var w struct {
		V         int               `json:"v"`
		TaskID    string            `json:"task_id"`
		Seq       uint64            `json:"seq"`
		Waypoints []*urpv1.NavPoint `json:"waypoints"`
		Speed     float64           `json:"speed_mps"`
	}
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	if w.V != 1 || w.Seq == 0 || len(w.Waypoints) < 1 || len(w.Waypoints) > 5 || w.Speed <= 0 || w.Speed > 0.25 {
		return errors.New("invalid nav mission")
	}
	var points []json.RawMessage
	if err := json.Unmarshal(obj["waypoints"], &points); err != nil {
		return err
	}
	for _, raw := range points {
		if _, err := navObject(raw, "x", "y"); err != nil {
			return err
		}
	}
	store, ok := a.adapter.(onboardMissionStore)
	gps := a.gpsActive()
	if !ok || a.cfg.EVMode != EVModeSend || (!gps && (a.cfg.EVOrigin == nil || !a.slamActive())) {
		return errors.New("onboard missions require native missions and an EV origin or the GPS profile")
	}
	var fix *urpv1.RobotState
	if gps {
		if fix = a.adapter.State(); !fix.GetPositionValid() || fix.GetPosition() == nil {
			return errors.New("GPS profile without a valid position")
		}
	}
	view := a.vehicleView()
	a.nav.mu.Lock()
	if w.TaskID != a.nav.taskID || a.nav.taskID == "" || (now.UnixMilli() >= a.nav.expires && !a.nav.returning) || w.Seq <= a.nav.seq || a.navBlockedLocked(w.TaskID) || a.reverseRunning() || now.Sub(a.nav.uploadAt) < 800*time.Millisecond || !view.Armed || view.Estop {
		a.nav.mu.Unlock()
		return nil
	}
	// Use the raw EV pose for robot-relative bounds, and the exact EV alignment for PX4 coordinates.
	a.ev.mu.Lock()
	sample := a.ev.last
	fresh := sample.Quality > 0 && len(a.ev.arrivals) > 0 && now.Sub(a.ev.arrivals[len(a.ev.arrivals)-1]) < evStale
	a.ev.mu.Unlock()
	if !fresh {
		a.nav.mu.Unlock()
		return errors.New("no fresh SLAM pose")
	}
	m := &urpv1.Mission{MissionId: "onboard-" + w.TaskID, Version: 1, Name: "onboard navigation", VehicleType: a.adapter.Identity().VehicleType,
		Defaults: &urpv1.MissionDefaults{SpeedMps: w.Speed, AcceptanceRadiusM: 0.5}}
	for _, p := range w.Waypoints {
		if p == nil || math.IsNaN(p.X) || math.IsNaN(p.Y) || math.IsInf(p.X, 0) || math.IsInf(p.Y, 0) || math.Hypot(p.X-float64(sample.Pos[0]), p.Y-float64(sample.Pos[1])) > 12 {
			a.nav.mu.Unlock()
			return errors.New("nav waypoint non-finite or farther than 12 m")
		}
		var lat, lon float64
		if gps {
			lat, lon = gpsGlobal(fix, sample, p.X, p.Y)
		} else {
			point := sample
			point.Pos[0], point.Pos[1] = float32(p.X), float32(p.Y)
			aligned, valid := a.frame.transform(point, now)
			if !valid {
				a.nav.mu.Unlock()
				return errors.New("stale navigation frame alignment")
			}
			// PX4 map projection uses a spherical Earth of radius 6371000 m (not WGS84's equatorial radius).
			lat, lon = navGlobal(a.cfg.EVOrigin, float64(aligned.Pos[0]), -float64(aligned.Pos[1]))
		}
		m.Items = append(m.Items, &urpv1.MissionItem{Kind: urpv1.MissionItemKind_MISSION_ITEM_KIND_WAYPOINT, Position: &urpv1.GeoPosition{LatitudeDeg: lat, LongitudeDeg: lon}})
	}
	if reason := a.caRejectMessage(urpv1.CommandKind_COMMAND_KIND_MISSION_START, now); reason != "" {
		a.nav.mu.Unlock()
		return errors.New(reason)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	if a.nav.cancel != nil {
		a.nav.cancel()
	}
	a.nav.cancel, a.nav.uploadAt = cancel, now
	a.nav.mu.Unlock()
	defer func() {
		cancel()
		a.nav.mu.Lock()
		if a.nav.taskID == w.TaskID && a.nav.uploadAt.Equal(now) {
			a.nav.cancel = nil
		}
		a.nav.mu.Unlock()
	}()
	sum, err := store.StoreOnboardMission(ctx, m, fmt.Sprintf("onboard-%s-%d", w.TaskID, w.Seq))
	if err != nil {
		if ctx.Err() == nil {
			a.adapter.Hold("onboard upload failed")
		}
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if reason := a.caRejectMessage(urpv1.CommandKind_COMMAND_KIND_MISSION_START, time.Now()); reason != "" {
		a.adapter.Hold(reason)
		return errors.New(reason)
	}
	result := a.adapter.Execute(ctx, &urpv1.CommandEnvelope{ExpiresAtUnixNs: now.Add(12 * time.Second).UnixNano(), Command: &urpv1.CommandEnvelope_MissionStart{MissionStart: &urpv1.MissionStartCommand{MissionId: m.MissionId, Version: m.Version, Checksum: sum}}})
	if result.Status != urpv1.AckStatus_ACK_STATUS_APPLIED {
		if ctx.Err() == nil {
			a.adapter.Hold("onboard start failed")
		}
		return errors.New(result.Message)
	}
	a.nav.mu.Lock()
	if a.nav.taskID == w.TaskID && ctx.Err() == nil {
		a.nav.seq, a.nav.missionActive = w.Seq, true
	}
	a.nav.mu.Unlock()
	a.emit(urpv1.Severity_SEVERITY_INFO, urpv1.EventCategory_EVENT_CATEGORY_MISSION, "mission.onboard_upload", "rolling onboard mission started", map[string]string{"task_id": w.TaskID, "seq": fmt.Sprint(w.Seq), "waypoints": fmt.Sprint(len(m.Items))})
	return nil
}

// gpsGlobal places a SLAM waypoint relative to the robot's current GPS fix: the SLAM offset is turned into the
// body frame with the SLAM yaw (FLU, CCW) and then into north/east with PX4's heading (CW from north).
// Re-anchored on every upload, so SLAM drift never accumulates against GPS.
func gpsGlobal(st *urpv1.RobotState, s adapter.ExternalVisionSample, x, y float64) (float64, float64) {
	q := s.Quat
	yaw := math.Atan2(2*float64(q[0]*q[3]+q[1]*q[2]), 1-2*float64(q[2]*q[2]+q[3]*q[3]))
	dx, dy := x-float64(s.Pos[0]), y-float64(s.Pos[1])
	fwd, left := math.Cos(yaw)*dx+math.Sin(yaw)*dy, -math.Sin(yaw)*dx+math.Cos(yaw)*dy
	h := st.GetHeadingDeg() * math.Pi / 180
	pos := st.GetPosition()
	return navGlobal(&adapter.ExternalVisionOrigin{Lat: pos.GetLatitudeDeg(), Lon: pos.GetLongitudeDeg()},
		fwd*math.Cos(h)+left*math.Sin(h), fwd*math.Sin(h)-left*math.Cos(h))
}

// Inverse of PX4's azimuthal equidistant map projection: north=x_slam, east=-y_slam.
func navGlobal(o *adapter.ExternalVisionOrigin, north, east float64) (float64, float64) {
	lat0, lon0 := math.Round(o.Lat*1e7)/1e7*math.Pi/180, math.Round(o.Lon*1e7)/1e7*math.Pi/180
	x, y := north/6371000, east/6371000
	c := math.Hypot(x, y)
	if c == 0 {
		return lat0 * 180 / math.Pi, lon0 * 180 / math.Pi
	}
	sc, cc := math.Sin(c), math.Cos(c)
	lat := math.Asin(cc*math.Sin(lat0) + x*sc*math.Cos(lat0)/c)
	lon := lon0 + math.Atan2(y*sc, c*math.Cos(lat0)*cc-x*math.Sin(lat0)*sc)
	return lat * 180 / math.Pi, math.Remainder(lon*180/math.Pi, 360)
}
