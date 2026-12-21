package agent

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"net"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/ansl/ground-control/backend/internal/urp"
)

const (
	localMapHeaderBytes = 40
	localMapMaxCells    = 4_000_000
	localMapMaxZlib     = 64 << 10
	localMapFullEvery   = time.Second
)

var localMapMagic = [4]byte{'O', 'L', 'M', '2'}

// Agent-owned controls must be identical in announcements and local guard checks.
func (a *Agent) capabilities() *urpv1.CapabilitySet {
	caps := a.adapter.Capabilities()
	if caps == nil {
		return caps
	}
	caps = proto.Clone(caps).(*urpv1.CapabilitySet)
	// These capabilities belong to the agent, never to an adapter declaration.
	controls := caps.Controls[:0]
	for _, c := range caps.Controls {
		if c.Kind != urpv1.CommandKind_COMMAND_KIND_NAV_TASK && c.Kind != urpv1.CommandKind_COMMAND_KIND_RESET_LOCAL_MAP {
			controls = append(controls, c)
		}
	}
	caps.Controls = controls
	if a.cfg.LocalMapUDPAddr != "" && a.cfg.LocalMapResetUDPAddr != "" {
		caps.Controls = append(caps.Controls, &urpv1.ControlCapability{Kind: urpv1.CommandKind_COMMAND_KIND_RESET_LOCAL_MAP})
	}
	if a.cfg.NavUDPAddr != "" {
		caps.Controls = append(caps.Controls, &urpv1.ControlCapability{Kind: urpv1.CommandKind_COMMAND_KIND_NAV_TASK})
	}
	return caps
}

func (a *Agent) resetLocalMap(ctx context.Context) adapter.Result {
	if a.cfg.LocalMapUDPAddr == "" || a.cfg.LocalMapResetUDPAddr == "" {
		return adapter.Rejected(urpv1.RejectReason_REJECT_REASON_NOT_SUPPORTED, "local map reset is disabled")
	}
	fail := func(err error) adapter.Result {
		return adapter.Result{Status: urpv1.AckStatus_ACK_STATUS_FAILED, Message: err.Error()}
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "udp", a.cfg.LocalMapResetUDPAddr)
	if err != nil {
		return fail(err)
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetWriteDeadline(deadline); err != nil {
			return fail(err)
		}
	}
	if _, err := conn.Write([]byte("OLMR")); err != nil {
		return fail(err)
	}
	return adapter.Applied("local map cleared")
}

func f32(b []byte) float32 { return math.Float32frombits(binary.LittleEndian.Uint32(b)) }

func finite32(vs ...float32) bool {
	for _, v := range vs {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return false
		}
	}
	return true
}

// parseLocalMapDatagram decodes an OLM2 datagram. cells_zlib is passed through undecompressed.
func parseLocalMapDatagram(data []byte) (*urpv1.LocalMap2D, error) {
	if len(data) < localMapHeaderBytes || string(data[:4]) != string(localMapMagic[:]) {
		return nil, errors.New("invalid local map datagram header")
	}
	m := &urpv1.LocalMap2D{
		MapSeq:      binary.LittleEndian.Uint32(data[4:8]),
		ResolutionM: f32(data[8:]), OriginXM: f32(data[12:]), OriginYM: f32(data[16:]),
		Width: binary.LittleEndian.Uint32(data[20:]), Height: binary.LittleEndian.Uint32(data[24:]),
		Pose: &urpv1.Pose2D{XM: f32(data[28:]), YM: f32(data[32:]), YawRad: f32(data[36:])},
	}
	if !finite32(m.ResolutionM, m.OriginXM, m.OriginYM, m.Pose.XM, m.Pose.YM, m.Pose.YawRad) {
		return nil, errors.New("non-finite local map field")
	}
	cells := data[localMapHeaderBytes:]
	w, h := uint64(m.Width), uint64(m.Height)
	switch {
	case (w == 0) != (h == 0):
		return nil, errors.New("local map width and height must both be zero or non-zero")
	case w*h > localMapMaxCells:
		return nil, errors.New("local map too large")
	case w == 0 && len(cells) != 0:
		return nil, errors.New("pose-only local map frame carries cells")
	case w > 0 && (len(cells) == 0 || len(cells) > localMapMaxZlib):
		return nil, errors.New("invalid local map cells payload length")
	case w > 0 && (m.ResolutionM < 0.02 || m.ResolutionM > 5):
		return nil, errors.New("invalid local map resolution")
	}
	m.CellsZlib = append([]byte(nil), cells...)
	return m, nil
}

// localMapGate keeps the newest full grid and newest pose; next() releases at most
// one grid per second and otherwise a pose-only frame (the caller ticks at 5 Hz).
type localMapGate struct {
	mu       sync.Mutex
	full     *urpv1.LocalMap2D
	pose     *urpv1.LocalMap2D
	lastFull time.Time
}

func (g *localMapGate) offer(m *urpv1.LocalMap2D) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if m.GetWidth() > 0 {
		g.full = m
		m = &urpv1.LocalMap2D{ResolutionM: m.ResolutionM, MapSeq: m.MapSeq, Pose: m.Pose}
	}
	g.pose = m
}

func (g *localMapGate) next(now time.Time) *urpv1.LocalMap2D {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.full != nil && now.Sub(g.lastFull) >= localMapFullEvery {
		m := g.full
		g.full, g.pose, g.lastFull = nil, nil, now
		return m
	}
	m := g.pose
	g.pose = nil
	return m
}

func (a *Agent) runLocalMap(ctx context.Context, conn *net.UDPConn) {
	var gate localMapGate
	go a.readLocalMap(ctx, conn, &gate)
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if m := gate.next(now); m != nil {
				m.Header = a.header("localmap")
				m.SlamSession = a.ev.currentSession() // for SetFrameAlignmentCommand; 0 without EV
				a.publish(urp.SuffixLocalMap, m)
			}
		}
	}
}

func (a *Agent) readLocalMap(ctx context.Context, conn *net.UDPConn, gate *localMapGate) {
	buf := make([]byte, 65535)
	var malformed uint64
	var lastDebug time.Time
	for ctx.Err() == nil {
		_ = conn.SetReadDeadline(time.Now().Add(time.Second))
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			if ctx.Err() == nil {
				a.log.Debug("local map UDP read failed", "err", err)
			}
			return
		}
		m, err := parseLocalMapDatagram(buf[:n])
		if err != nil {
			malformed++
			if now := time.Now(); lastDebug.IsZero() || now.Sub(lastDebug) >= 10*time.Second {
				a.log.Debug("malformed local map datagrams dropped", "count", malformed)
				malformed, lastDebug = 0, now
			}
			continue
		}
		gate.offer(m)
	}
}
