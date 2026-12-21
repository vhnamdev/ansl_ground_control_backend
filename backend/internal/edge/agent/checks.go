package agent

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net"
	"regexp"
	"strings"
	"sync"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

// Robot self-checks reported by the NUC health service (orgcs-health): LiDAR link, SLAM, map, nav,
// collision avoidance and its serial link to the autopilot. Datagram: "OCK1" + JSON
// {"checks":[{"name":"lidar","ok":true,"msg":"enp88s0 up"}, ...]}. The edge only relays them in health.
const (
	checksMagic   = "OCK1"
	checksStale   = 5 * time.Second
	checksMax     = 16
	checksMsgMax  = 80
	checksMaxSize = 2048
)

var checkName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,23}$`)

type robotCheck struct {
	Name string `json:"name"`
	OK   bool   `json:"ok"`
	Msg  string `json:"msg"`
}

type checksState struct {
	mu     sync.Mutex
	checks []robotCheck
	at     time.Time
	motion motionCheck
}

func parseChecks(d []byte) ([]robotCheck, error) {
	if len(d) > checksMaxSize || !strings.HasPrefix(string(d), checksMagic) {
		return nil, errors.New("invalid checks datagram")
	}
	var w struct {
		Checks []robotCheck `json:"checks"`
	}
	if err := json.Unmarshal(d[len(checksMagic):], &w); err != nil {
		return nil, err
	}
	if len(w.Checks) == 0 || len(w.Checks) > checksMax {
		return nil, errors.New("invalid check count")
	}
	for i, c := range w.Checks {
		if !checkName.MatchString(c.Name) {
			return nil, errors.New("invalid check name")
		}
		msg := strings.Map(func(r rune) rune {
			if r == ';' || r == '=' || r < ' ' {
				return ' '
			}
			return r
		}, c.Msg)
		if len(msg) > checksMsgMax {
			msg = msg[:checksMsgMax]
		}
		w.Checks[i].Msg = msg
	}
	return w.Checks, nil
}

func (c *checksState) set(v []robotCheck, now time.Time) {
	c.mu.Lock()
	c.checks, c.at = v, now
	c.mu.Unlock()
}

// status: "name=ok|fail:msg;..." so the web can show each line; unhealthy when any check fails or none is fresh.
func (c *checksState) status(now time.Time) *urpv1.AdapterStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := &urpv1.AdapterStatus{Name: "robot_checks"}
	if c.at.IsZero() || now.Sub(c.at) > checksStale {
		s.Message = "stale"
		return s
	}
	parts := make([]string, 0, len(c.checks))
	s.Healthy = true
	for _, k := range c.checks {
		if k.OK {
			parts = append(parts, k.Name+"=ok:"+k.Msg)
		} else {
			s.Healthy = false
			parts = append(parts, k.Name+"=fail:"+k.Msg)
		}
	}
	parts = append(parts, c.motion.warnings(now)...)
	s.Message = strings.Join(parts, ";")
	return s
}

func (a *Agent) readChecks(ctx context.Context, conn *net.UDPConn) {
	buf := make([]byte, checksMaxSize+1)
	for ctx.Err() == nil {
		_ = conn.SetReadDeadline(time.Now().Add(time.Second))
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return
		}
		if v, err := parseChecks(buf[:n]); err == nil {
			a.checks.set(v, time.Now())
		}
	}
}

// Motion checks seen by the edge itself while PX4 drives a mission (warnings, never a Start block):
// circling = the same-direction turn keeps going past one full turn (2026-12-07: steering servo off the
// wheels made ugv-202 spin while PX4 commanded the opposite lock); stalled = AUTO armed but not moving.
const (
	circleRad    = 2 * math.Pi
	turnMinRadps = 0.15
	movingMps    = 0.08
	stallAfter   = 12 * time.Second
	warnHold     = 2 * time.Minute
)

type motionCheck struct {
	turned    float64 // signed yaw since the turn started (rad)
	last      time.Time
	stillFrom time.Time
	circling  time.Time // last time a circle was seen
	stalled   time.Time
}

// update feeds one state sample; armed AUTO only.
func (m *motionCheck) update(auto bool, speed, yawRate float64, now time.Time) {
	dt := 0.0
	if !m.last.IsZero() {
		dt = math.Min(now.Sub(m.last).Seconds(), 0.5)
	}
	m.last = now
	if !auto {
		m.turned, m.stillFrom = 0, time.Time{}
		return
	}
	if math.Abs(yawRate) < turnMinRadps || speed < movingMps || (m.turned != 0 && math.Signbit(yawRate) != math.Signbit(m.turned)) {
		m.turned = 0
	} else {
		m.turned += yawRate * dt
		if math.Abs(m.turned) >= circleRad {
			m.circling, m.turned = now, 0
		}
	}
	if speed >= movingMps {
		m.stillFrom = time.Time{}
	} else if m.stillFrom.IsZero() {
		m.stillFrom = now
	} else if now.Sub(m.stillFrom) >= stallAfter {
		m.stalled = now
	}
}

func (m *motionCheck) warnings(now time.Time) []string {
	var w []string
	if !m.circling.IsZero() && now.Sub(m.circling) < warnHold {
		w = append(w, "steering=warn:robot circled a full turn in AUTO (steering not following? check servo)")
	}
	if !m.stalled.IsZero() && now.Sub(m.stalled) < warnHold {
		w = append(w, "drive=warn:AUTO 12 s without moving (throttle/CA link?)")
	}
	return w
}

func (a *Agent) watchMotion(ctx context.Context) {
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			st := a.adapter.State()
			auto := st.GetMode().GetArmed() && st.GetMode().GetMode() == "AUTO"
			a.checks.mu.Lock()
			a.checks.motion.update(auto, st.GetGroundSpeedMps(), st.GetAngularVelocityBodyRadps().GetZ(), now)
			a.checks.mu.Unlock()
		}
	}
}
