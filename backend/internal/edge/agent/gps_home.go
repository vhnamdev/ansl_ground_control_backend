package agent

import (
	"context"
	"math"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
)

// gpsHome keeps the robot's home as lat/lon (GPS profile only) so a SLAM restart outdoors does not lose it.
// It mirrors nav: a home nav reports that the edge did not send itself is a new home and replaces the stored one.
type gpsHome struct {
	set      bool
	lat, lon float64
	session  uint32 // SLAM session of the stored home
	taskID   string
	homeX    float64 // last home nav reported (or the edge sent), SLAM frame
	homeY    float64
	sent     bool // homeX/homeY came from our set_home
	changeAt time.Time
	lastSess uint32 // newest session seen in progress; changeAt restarts whenever it moves
	sentAt   time.Time
}

type setHomeMsg struct {
	V       int     `json:"v"`
	Type    string  `json:"type"`
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	Session uint32  `json:"slam_session"`
}

// step runs on every nav progress datagram; it returns a set_home to send when a new SLAM session has no home
// while nav holds an active task (state "stalled") and the EV sample is newer than the session change.
func (h *gpsHome) step(p *urpv1.NavProgress, fix *urpv1.RobotState, s adapter.ExternalVisionSample, sampleAt, now time.Time, active bool) *setHomeMsg {
	sess := p.GetSlamSession()
	if sess != h.lastSess {
		h.lastSess, h.changeAt = sess, now
	}
	if p.TaskId != h.taskID {
		h.taskID = p.TaskId
		if p.GetHome() == nil {
			h.set = false // new task without a home: nothing stale may be restored
		}
	}
	if home := p.GetHome(); home != nil {
		h.changeAt = time.Time{}
		if h.sent && home.X == h.homeX && home.Y == h.homeY {
			h.session = sess // our set_home was adopted
			return nil
		}
		if !h.set || home.X != h.homeX || home.Y != h.homeY || sess != h.session {
			h.lat, h.lon = gpsGlobal(fix, s, home.X, home.Y)
			h.set, h.session, h.homeX, h.homeY, h.sent = true, sess, home.X, home.Y, false
		}
		return nil
	}
	if !h.set {
		return nil
	}
	if sess == h.session { // nav dropped its home without a session change: reset
		h.set = false
		return nil
	}
	if !active || p.State != "stalled" || !sampleAt.After(h.changeAt) || now.Sub(h.sentAt) < time.Second {
		return nil
	}
	h.sentAt = now
	x, y := gpsLocal(fix, s, h.lat, h.lon)
	h.homeX, h.homeY, h.sent = x, y, true
	return &setHomeMsg{V: 1, Type: "set_home", X: x, Y: y, Session: sess}
}

func (a *Agent) gpsHomeSync(p *urpv1.NavProgress, now time.Time) {
	if !a.gpsActive() {
		return
	}
	fix := a.adapter.State()
	a.ev.mu.Lock()
	s := a.ev.last
	fresh := s.Quality > 0 && len(a.ev.arrivals) > 0 && now.Sub(a.ev.arrivals[len(a.ev.arrivals)-1]) < evStale
	a.ev.mu.Unlock()
	if !fix.GetPositionValid() || fix.GetPosition() == nil || !fresh {
		return
	}
	a.ev.mu.Lock()
	sampleAt := a.ev.arrivals[len(a.ev.arrivals)-1]
	a.ev.mu.Unlock()
	a.nav.mu.Lock()
	msg := a.nav.home.step(p, fix, s, sampleAt, now, a.nav.taskID != "" && p.TaskId == a.nav.taskID)
	a.nav.mu.Unlock()
	if msg != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		if err := a.sendNav(ctx, msg); err != nil { // retried on the next progress datagram
			a.emit(urpv1.Severity_SEVERITY_ERROR, urpv1.EventCategory_EVENT_CATEGORY_MISSION, "nav.set_home_failed", err.Error(), nil)
		}
	}
}

// gpsLocal is the inverse of gpsGlobal: a lat/lon to SLAM x,y in the frame of sample s, anchored on the GPS fix.
func gpsLocal(st *urpv1.RobotState, s adapter.ExternalVisionSample, lat, lon float64) (float64, float64) {
	pos := st.GetPosition()
	lat0, lon0 := math.Round(pos.GetLatitudeDeg()*1e7)/1e7*math.Pi/180, math.Round(pos.GetLongitudeDeg()*1e7)/1e7*math.Pi/180
	la, dl := lat*math.Pi/180, math.Remainder(lon*math.Pi/180-lon0, 2*math.Pi)
	var north, east float64
	if c := math.Acos(math.Max(-1, math.Min(1, math.Sin(lat0)*math.Sin(la)+math.Cos(lat0)*math.Cos(la)*math.Cos(dl)))); c > 0 {
		k := 6371000 * c / math.Sin(c)
		north, east = k*(math.Cos(lat0)*math.Sin(la)-math.Sin(lat0)*math.Cos(la)*math.Cos(dl)), k*math.Cos(la)*math.Sin(dl)
	}
	h := st.GetHeadingDeg() * math.Pi / 180
	fwd, left := north*math.Cos(h)+east*math.Sin(h), north*math.Sin(h)-east*math.Cos(h)
	q := s.Quat
	yaw := math.Atan2(2*float64(q[0]*q[3]+q[1]*q[2]), 1-2*float64(q[2]*q[2]+q[3]*q[3]))
	return float64(s.Pos[0]) + math.Cos(yaw)*fwd - math.Sin(yaw)*left, float64(s.Pos[1]) + math.Sin(yaw)*fwd + math.Cos(yaw)*left
}
