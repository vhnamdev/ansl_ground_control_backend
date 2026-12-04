package agent

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"sync"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

// Collision-avoidance status relayed by orgcs-lidar-bridge ('OCA1' datagrams on
// their own loopback port, so the LiDAR reader is untouched):
// magic[4] status u8 age_s f32le; trailing bytes are ignored (forward compatible).
const (
	caDatagramBytes = 9
	caStaleAfter    = 2 * time.Second
	caStatusInvalid = 4 // reactive_ca_node STATUS_INVALID
	caStatusUnknown = 255
)

var (
	caMagic = [4]byte{'O', 'C', 'A', '1'}
	caNames = map[uint8]string{0: "FORWARD", 1: "AVOID_LEFT", 2: "AVOID_RIGHT", 3: "BLOCKED", 4: "INVALID", caStatusUnknown: "UNKNOWN"}
)

type caState struct {
	mu     sync.Mutex
	status uint8
	ageS   float32
	at     time.Time
}

func parseCADatagram(data []byte) (status uint8, ageS float32, err error) {
	if len(data) < caDatagramBytes || string(data[:4]) != string(caMagic[:]) {
		return 0, 0, errors.New("invalid CA datagram header")
	}
	status = data[4]
	if status > caStatusInvalid {
		return 0, 0, fmt.Errorf("unknown CA status %d", status)
	}
	ageS = math.Float32frombits(binary.LittleEndian.Uint32(data[5:9]))
	if math.IsNaN(float64(ageS)) || math.IsInf(float64(ageS), 0) || ageS < 0 {
		return 0, 0, errors.New("invalid CA age")
	}
	return status, ageS, nil
}

func (c *caState) set(status uint8, ageS float32, now time.Time) {
	c.mu.Lock()
	c.status, c.ageS, c.at = status, ageS, now
	c.mu.Unlock()
}

// current returns the latest status; UNKNOWN when never seen or older than caStaleAfter.
func (c *caState) current(now time.Time) (uint8, float32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.at.IsZero() || now.Sub(c.at) > caStaleAfter {
		return caStatusUnknown, 0
	}
	return c.status, c.ageS
}

// caHealth is the operator-facing text, e.g. "INVALID (no LiDAR data)".
func caHealth(status uint8) (healthy bool, msg string) {
	switch status {
	case caStatusInvalid:
		return false, "INVALID (no LiDAR data)"
	case caStatusUnknown:
		return false, "UNKNOWN (no collision-avoidance status)"
	}
	return true, caNames[status]
}

// caRejectMessage is non-empty when CA is required but not ready. Only
// MISSION_START is gated; manual control, stop, hold and disarm are not.
func (a *Agent) caRejectMessage(kind urpv1.CommandKind, now time.Time) string {
	if a.cfg.CAUDPAddr == "" || kind != urpv1.CommandKind_COMMAND_KIND_MISSION_START {
		return ""
	}
	status, _ := a.ca.current(now)
	if status == caStatusInvalid {
		return "collision avoidance not ready: no LiDAR data"
	}
	if status == caStatusUnknown {
		return "collision avoidance not ready: no status from collision-avoidance node"
	}
	return ""
}

func (a *Agent) readCA(ctx context.Context, conn *net.UDPConn) {
	buf := make([]byte, 512)
	last := uint8(caStatusUnknown)
	for ctx.Err() == nil {
		_ = conn.SetReadDeadline(time.Now().Add(time.Second))
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return
		}
		status, ageS, err := parseCADatagram(buf[:n])
		if err != nil {
			continue
		}
		a.ca.set(status, ageS, time.Now())
		if status != last {
			last = status
			ok, msg := caHealth(status)
			sev := urpv1.Severity_SEVERITY_INFO
			if !ok {
				sev = urpv1.Severity_SEVERITY_WARNING
			}
			a.emit(sev, urpv1.EventCategory_EVENT_CATEGORY_SAFETY, "ca.status", "Collision avoidance: "+msg, nil)
		}
	}
}

func (a *Agent) caAdapterStatus() *urpv1.AdapterStatus {
	status, _ := a.ca.current(time.Now())
	ok, msg := caHealth(status)
	return &urpv1.AdapterStatus{Name: "collision_avoidance", Healthy: ok, Message: msg}
}
