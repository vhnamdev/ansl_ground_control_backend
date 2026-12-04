package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
)

// Shared team frame (docs/superpowers/specs/2026-12-04-shared-frame-team.md): the SLAM pose is
// moved into the reference robot's SLAM frame before it reaches PX4, so robots with the same EV
// origin report lat/lon in one frame. The alignment is valid only for the SLAM session it was
// computed in; after a SLAM restart it is stale and no pose is forwarded (PX4 then loses
// position and leaves AUTO), until a new alignment or a clear.

// frameAlignment is persisted as JSON; zero value = the robot's own frame.
type frameAlignment struct {
	Active  bool    `json:"active"`
	X       float64 `json:"x_m"`
	Y       float64 `json:"y_m"`
	Yaw     float64 `json:"yaw_rad"`
	Ref     string  `json:"reference_robot_id"`
	Session uint32  `json:"slam_session"`
	// Epoch changes on every apply/clear and is added to the EV reset counter, so EKF2 resets
	// to the pose jump instead of rejecting it as an outlier.
	Epoch uint8 `json:"epoch"`
}

// frameGap: an OOD1 pause this long means SLAM (or the NUC) may have restarted, and the reset
// counter restarts from 0 then, so a session number alone can match by chance.
const frameGap = 2 * time.Second

type frameState struct {
	mu   sync.Mutex
	path string // empty = memory only
	a    frameAlignment
	// broken: why the alignment is stale whatever the session says (edge restart, stream gap);
	// cleared only by a new apply or clear.
	broken string
	last   time.Time
}

// slamSession is the 1-based session id the edge publishes (0 = unknown).
func slamSession(resetCounter uint8) uint32 { return uint32(resetCounter) + 1 }

func (f *frameState) load() error {
	if f.path == "" {
		return nil
	}
	b, err := os.ReadFile(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var a frameAlignment
	if err := json.Unmarshal(b, &a); err != nil {
		return fmt.Errorf("frame alignment file %s: %w", f.path, err)
	}
	f.mu.Lock()
	f.a = a
	if a.Active { // the SLAM frame it was computed in may be gone (NUC reboot, SLAM restart)
		f.broken = "edge restarted"
	}
	f.mu.Unlock()
	return nil
}

func validAlignment(c *urpv1.SetFrameAlignmentCommand) error {
	if c.GetClear() {
		return nil
	}
	for _, v := range []float64{c.GetXM(), c.GetYM(), c.GetYawRad()} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return errors.New("non-finite transform")
		}
	}
	switch {
	case math.Abs(c.GetXM()) > 10000 || math.Abs(c.GetYM()) > 10000:
		return errors.New("transform offset out of range")
	case c.GetReferenceRobotId() == "":
		return errors.New("reference_robot_id is required")
	case c.GetSlamSession() == 0:
		return errors.New("slam_session is required")
	}
	return nil
}

// apply stores c; current is the live SLAM session (0 = no stream yet). The file is written
// before the in-memory state changes, so a failed write leaves the old alignment in force.
func (f *frameState) apply(c *urpv1.SetFrameAlignmentCommand, current uint32) error {
	if err := validAlignment(c); err != nil {
		return err
	}
	if !c.GetClear() && c.GetSlamSession() != current {
		return fmt.Errorf("computed for SLAM session %d, robot is in session %d: merge the maps again", c.GetSlamSession(), current)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	next := frameAlignment{Epoch: f.a.Epoch + 1}
	if !c.GetClear() {
		next.Active, next.X, next.Y, next.Yaw = true, c.GetXM(), c.GetYM(), c.GetYawRad()
		next.Ref, next.Session = c.GetReferenceRobotId(), c.GetSlamSession()
	}
	if f.path != "" {
		b, _ := json.Marshal(next)
		if err := os.MkdirAll(filepath.Dir(f.path), 0o755); err != nil {
			return err
		}
		tmp := f.path + ".tmp"
		if err := os.WriteFile(tmp, b, 0o600); err != nil {
			return err
		}
		if err := os.Rename(tmp, f.path); err != nil {
			return err
		}
	}
	f.a, f.broken = next, ""
	return nil
}

// transform maps a sample into the shared frame. ok=false: stale, do not forward.
func (f *frameState) transform(s adapter.ExternalVisionSample, now time.Time) (adapter.ExternalVisionSample, bool) {
	f.mu.Lock()
	if f.a.Active && f.broken == "" && !f.last.IsZero() && now.Sub(f.last) > frameGap {
		f.broken = "SLAM stream paused"
	}
	f.last = now
	a, broken := f.a, f.broken
	f.mu.Unlock()
	sess := slamSession(s.ResetCounter)
	s.ResetCounter += a.Epoch
	if !a.Active {
		return s, true
	}
	if sess != a.Session || broken != "" {
		return s, false
	}
	c, sn := math.Cos(a.Yaw), math.Sin(a.Yaw)
	rot := func(x, y float32) (float32, float32) {
		return float32(c*float64(x) - sn*float64(y)), float32(sn*float64(x) + c*float64(y))
	}
	px, py := rot(s.Pos[0], s.Pos[1])
	s.Pos[0], s.Pos[1] = px+float32(a.X), py+float32(a.Y)
	s.Vel[0], s.Vel[1] = rot(s.Vel[0], s.Vel[1])
	// q' = qz(yaw) ⊗ q (world-frame rotation about z).
	hw, hz := math.Cos(a.Yaw/2), math.Sin(a.Yaw/2)
	w, x, y, z := float64(s.Quat[0]), float64(s.Quat[1]), float64(s.Quat[2]), float64(s.Quat[3])
	s.Quat = [4]float32{float32(hw*w - hz*z), float32(hw*x - hz*y), float32(hw*y + hz*x), float32(hw*z + hz*w)}
	return s, true
}

// status is the machine-readable health line (see the spec); current 0 = no stream yet.
func (f *frameState) status(current uint32) *urpv1.AdapterStatus {
	f.mu.Lock()
	a, broken := f.a, f.broken
	f.mu.Unlock()
	st := &urpv1.AdapterStatus{Name: "frame_alignment", Healthy: true, Message: "own"}
	switch {
	case !a.Active:
	case broken != "" || (current != 0 && current != a.Session):
		st.Healthy = false
		st.Message = fmt.Sprintf("stale ref=%s session=%d current=%d", a.Ref, a.Session, current)
	default:
		st.Message = fmt.Sprintf("aligned ref=%s session=%d", a.Ref, a.Session)
	}
	return st
}

// applyFrameAlignment runs after the guard (lease, disarmed); armed is re-checked here because
// the vehicle may have armed while the command waited.
func (a *Agent) applyFrameAlignment(c *urpv1.SetFrameAlignmentCommand) adapter.Result {
	pre := func(msg string) adapter.Result {
		return adapter.Rejected(urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED, msg)
	}
	if a.cfg.EVMode != EVModeSend {
		return adapter.Rejected(urpv1.RejectReason_REJECT_REASON_NOT_SUPPORTED, "external vision is not sent to the autopilot on this robot")
	}
	if !a.slamActive() {
		return pre("frame alignment requires the active SLAM navigation source")
	}
	if a.vehicleView().Armed {
		return pre("disarm the vehicle before changing its navigation frame")
	}
	if err := a.frame.apply(c, a.ev.currentSession()); err != nil {
		return pre(err.Error())
	}
	st := a.frame.status(a.ev.currentSession())
	a.emit(urpv1.Severity_SEVERITY_WARNING, urpv1.EventCategory_EVENT_CATEGORY_CONTROL, "frame.alignment", st.Message, map[string]string{"reference_robot_id": c.GetReferenceRobotId()})
	return adapter.Applied("navigation frame: " + st.Message + "; PX4 position jumps to the new frame")
}
