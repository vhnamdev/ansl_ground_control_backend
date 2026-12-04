package agent

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
)

// External-vision bridge: the NUC's SLAM node sends one 'OOD1' datagram per FAST-LIO
// /Odometry message (little-endian, 64 bytes, see edge/ros/orgcs_local_map/README.md):
//
//	0 magic "OOD1" | 4 u64 stamp_us | 12 u8 reset_counter | 13..15 zero
//	16 f32 px,py,pz | 28 f32 qw,qx,qy,qz | 44 f32 vx,vy,vz (world) | 56 f32 pos_var | 60 f32 quality
//
// EVModeObserve parses and reports only; the autopilot is never written. EVModeSend also
// forwards each sample to an adapter.ExternalVision. No datagram, nothing sent: PX4's EKF
// times out on its own once the stream stops (evStale is the health threshold).
const (
	evDatagramBytes = 64
	evStale         = 500 * time.Millisecond
	evQuatTolerance = 0.02
	evRateWindow    = 20
)

var evMagic = [4]byte{'O', 'O', 'D', '1'}

type EVMode int

const (
	EVModeOff EVMode = iota
	EVModeObserve
	EVModeSend
)

func ParseEVMode(s string) (EVMode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "off":
		return EVModeOff, nil
	case "observe":
		return EVModeObserve, nil
	case "send":
		return EVModeSend, nil
	}
	return 0, fmt.Errorf("ORGCS_EDGE_EV_MODE must be off, observe or send, got %q", s)
}

// ParseEVOrigin reads "lat,lon,alt_m"; empty means none.
func ParseEVOrigin(s string) (*adapter.ExternalVisionOrigin, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	parts := strings.Split(s, ",")
	var v [3]float64
	if len(parts) != 3 {
		return nil, fmt.Errorf("ORGCS_EDGE_EV_ORIGIN must be lat,lon,alt_m, got %q", s)
	}
	for i, p := range parts {
		f, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil {
			return nil, fmt.Errorf("ORGCS_EDGE_EV_ORIGIN must be lat,lon,alt_m, got %q", s)
		}
		v[i] = f
	}
	o := adapter.ExternalVisionOrigin{Lat: v[0], Lon: v[1], AltM: v[2]}
	if math.Abs(o.Lat) > 90 || math.Abs(o.Lon) > 180 || math.Abs(o.AltM) > 10000 || math.IsNaN(o.Lat+o.Lon+o.AltM) {
		return nil, fmt.Errorf("ORGCS_EDGE_EV_ORIGIN out of range: %q", s)
	}
	return &o, nil
}

func parseEVDatagram(d []byte) (adapter.ExternalVisionSample, error) {
	var s adapter.ExternalVisionSample
	if len(d) != evDatagramBytes || string(d[:4]) != string(evMagic[:]) {
		return s, errors.New("invalid OOD1 datagram size or magic")
	}
	s.StampUS = binary.LittleEndian.Uint64(d[4:])
	s.ResetCounter = d[12]
	for i := range s.Pos {
		s.Pos[i] = f32(d[16+4*i:])
	}
	for i := range s.Quat {
		s.Quat[i] = f32(d[28+4*i:])
	}
	for i := range s.Vel {
		s.Vel[i] = f32(d[44+4*i:])
	}
	s.PosVar, s.Quality = f32(d[56:]), f32(d[60:])
	if !finite32(s.Pos[:]...) || !finite32(s.Quat[:]...) || !finite32(s.Vel[:]...) || !finite32(s.Quality) {
		return s, errors.New("non-finite OOD1 field")
	}
	if math.IsInf(float64(s.PosVar), 0) {
		return s, errors.New("infinite OOD1 pos_var")
	}
	if s.Quality < 0 || s.Quality > 100 {
		return s, errors.New("OOD1 quality out of range")
	}
	var n2 float64
	for _, c := range s.Quat {
		n2 += float64(c) * float64(c)
	}
	if math.Abs(math.Sqrt(n2)-1) > evQuatTolerance {
		return s, errors.New("OOD1 quaternion is not unit length")
	}
	return s, nil
}

// evTracker keeps the stream statistics behind the health line.
type evTracker struct {
	mu        sync.Mutex
	mode      EVMode
	arrivals  []time.Time
	last      adapter.ExternalVisionSample
	goodSince time.Time
	malformed uint64
	sent      uint64
	sendErrs  uint64
	lastErr   string
}

func (t *evTracker) accept(s adapter.ExternalVisionSample, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if s.Quality <= 0 {
		t.goodSince = time.Time{}
	} else if len(t.arrivals) == 0 || now.Sub(t.arrivals[len(t.arrivals)-1]) > evStale || t.goodSince.IsZero() {
		t.goodSince = now
	}
	t.last = s
	t.arrivals = append(t.arrivals, now)
	if len(t.arrivals) > evRateWindow {
		t.arrivals = t.arrivals[1:]
	}
}

func (t *evTracker) reject() { t.mu.Lock(); t.malformed++; t.mu.Unlock() }

func (t *evTracker) sendResult(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err != nil {
		t.sendErrs++
		t.lastErr = err.Error()
		return
	}
	t.sent++
}

func (t *evTracker) status(now time.Time) *urpv1.AdapterStatus {
	t.mu.Lock()
	defer t.mu.Unlock()
	mode := map[EVMode]string{EVModeObserve: "observe", EVModeSend: "send"}[t.mode]
	st := &urpv1.AdapterStatus{Name: "external_vision"}
	if len(t.arrivals) == 0 {
		st.Message = mode + ": no OOD1 datagram yet"
	} else {
		ago := now.Sub(t.arrivals[len(t.arrivals)-1])
		hz := 0.0
		if n := len(t.arrivals); n > 1 {
			if span := t.arrivals[n-1].Sub(t.arrivals[0]).Seconds(); span > 0 {
				hz = float64(n-1) / span
			}
		}
		q := t.last.Quat
		yaw := math.Atan2(2*float64(q[0]*q[3]+q[1]*q[2]), 1-2*float64(q[2]*q[2]+q[3]*q[3]))
		st.Healthy = ago <= evStale
		st.Message = fmt.Sprintf("%s: %.1f Hz, last %.2f s ago, pose x=%.2f y=%.2f yaw=%.0f deg (FLU), reset=%d",
			mode, hz, ago.Seconds(), t.last.Pos[0], t.last.Pos[1], yaw*180/math.Pi, t.last.ResetCounter)
	}
	if t.mode == EVModeSend {
		st.Message += fmt.Sprintf(", sent=%d send_errors=%d", t.sent, t.sendErrs)
		if t.lastErr != "" {
			st.Message += " (" + t.lastErr + ")"
		}
	}
	if t.malformed > 0 {
		st.Message += fmt.Sprintf(", malformed=%d", t.malformed)
	}
	return st
}

// runEV reads datagrams until ctx ends. fwd is non-nil only in send mode.
func (a *Agent) runEV(ctx context.Context, conn *net.UDPConn, fwd adapter.ExternalVision) {
	buf := make([]byte, 2048)
	for ctx.Err() == nil {
		_ = conn.SetReadDeadline(time.Now().Add(time.Second))
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return
		}
		a.handleEV(buf[:n], fwd, time.Now())
	}
}

func (a *Agent) handleEV(d []byte, fwd adapter.ExternalVision, now time.Time) {
	s, err := parseEVDatagram(d)
	if err != nil {
		a.ev.reject()
		return
	}
	a.ev.accept(s, now)
	// Quality 0 = the NUC says SLAM is unhealthy (no LiDAR / diverged): send nothing, so EKF2
	// times the vision source out and PX4 drops position instead of following a bad pose.
	// A stale frame alignment (SLAM restarted since it was computed) is treated the same way.
	if fwd != nil && s.Quality > 0 && a.slamActive() {
		if t, ok := a.frame.transform(s, now); ok {
			a.ev.sendResult(fwd.SendExternalVision(t))
		}
	}
}

// currentSession is the SLAM session of the last OOD1 datagram, 0 before the first one.
func (t *evTracker) currentSession() uint32 {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.arrivals) == 0 {
		return 0
	}
	return slamSession(t.last.ResetCounter)
}
