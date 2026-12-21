// The edge Guard: checks every incoming command against the lease, clock,
// sequence, mode, limits and robot state before the adapter sees it.

package agent

import (
	"fmt"
	"math"
	"slices"
	"sync"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/urp"
)

// Guard is the edge-side half of the control safety contract. It is
// deliberately independent from the server: even a fully compromised or
// buggy backend cannot make the robot accept a command that is expired,
// replayed, out of order, out of bounds, or not covered by a live lease.
//
// Time handling: lease validity is tracked on the local monotonic clock
// (receipt time + ttl), so wall-clock jumps cannot extend it. Wall-clock
// fields are only used to reject commands that are obviously stale or come
// from a server whose clock disagrees by more than maxSkew.
type Guard struct {
	robotID string
	maxSkew time.Duration

	mu            sync.Mutex
	lease         *heldLease
	lastSeq       uint64
	inputID       string
	inputEpoch    uint64
	inputSequence uint64
	inputLeaseID  string
	inputUntil    time.Time
	inputs        map[string]struct{}
	calUntil      time.Time // compass calibration running until (monotonic)
}

// CalibrationTimeout bounds how long a started compass calibration blocks ARM and MISSION_START.
const CalibrationTimeout = 180 * time.Second

// EndCalibration clears the calibration-in-progress flag (done, failed, cancelled).
func (g *Guard) EndCalibration() {
	g.mu.Lock()
	g.calUntil = time.Time{}
	g.mu.Unlock()
}

// Calibrating reports whether a compass calibration is believed to be running.
func (g *Guard) Calibrating(now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return now.Before(g.calUntil)
}

type heldLease struct {
	id         string
	operatorID string
	validUntil time.Time // monotonic
	expiresAt  int64     // server wall clock, ns (informational)
}

// LeaseView is a snapshot for telemetry.
type LeaseView struct {
	ID         string
	OperatorID string
	ExpiresAt  int64
	ValidUntil time.Time
}

// NewGuard returns a guard for robotID.
func NewGuard(robotID string, maxSkew time.Duration) *Guard {
	return &Guard{robotID: robotID, maxSkew: maxSkew}
}

// OnLease applies a lease message. It returns lost=true when a lease that
// was valid has just been revoked or replaced by a different operator's.
func (g *Guard) OnLease(l *urpv1.ControlLease, now time.Time) (lost bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if l.GetRobotId() != g.robotID || l.GetLeaseId() == "" {
		return false
	}
	cur := g.lease
	valid := cur != nil && now.Before(cur.validUntil)
	switch l.GetAction() {
	case urpv1.LeaseAction_LEASE_ACTION_REVOKE:
		if cur != nil && cur.id == l.GetLeaseId() {
			g.lease = nil
			g.invalidateManualInput()
			return valid
		}
		return false
	case urpv1.LeaseAction_LEASE_ACTION_GRANT, urpv1.LeaseAction_LEASE_ACTION_RENEW:
		if l.GetTtlMs() == 0 {
			return false
		}
		ttl := time.Duration(l.GetTtlMs()) * time.Millisecond
		// Delivery and rebroadcast must not restart the server's lease lifetime.
		if l.GetExpiresAtUnixNs() > 0 {
			remaining := time.Unix(0, l.GetExpiresAtUnixNs()).Sub(now)
			if remaining <= 0 {
				return false
			}
			if remaining < ttl {
				ttl = remaining
			}
		}
		next := &heldLease{
			id: l.GetLeaseId(), operatorID: l.GetOperatorId(),
			validUntil: now.Add(ttl), expiresAt: l.GetExpiresAtUnixNs(),
		}
		if cur == nil || cur.id != next.id {
			g.lastSeq = 0 // sequences are per lease
			g.invalidateManualInput()
			if g.inputLeaseID != next.id {
				g.inputs = nil
				g.inputLeaseID = next.id
			}
			lost = valid // a different lease superseded a live one
		}
		g.lease = next
		return lost
	}
	return false
}

// Expire drops the lease if it ran out; returns true if it just expired.
func (g *Guard) Expire(now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.lease != nil && !now.Before(g.lease.validUntil) {
		g.lease = nil
		g.invalidateManualInput()
		return true
	}
	return false
}

// InvalidateManualInput requires a fresh BEGIN after an interruption.
func (g *Guard) InvalidateManualInput() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.invalidateManualInput()
}

func (g *Guard) invalidateManualInput() {
	g.inputID = ""
	g.inputEpoch = 0
	g.inputSequence = 0
	g.inputUntil = time.Time{}
}

// Lease returns the current lease, if any.
func (g *Guard) Lease(now time.Time) (LeaseView, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.lease == nil || !now.Before(g.lease.validUntil) {
		return LeaseView{}, false
	}
	return LeaseView{ID: g.lease.id, OperatorID: g.lease.operatorID, ExpiresAt: g.lease.expiresAt, ValidUntil: g.lease.validUntil}, true
}

// VehicleView is the robot state the guard needs.
type VehicleView struct {
	Mode  string
	Estop bool
	Armed bool
	// Operating is who drives, as the adapter reports it (RC MANUAL wins).
	Operating urpv1.OperatingMode
	Rc        *urpv1.RcState
}

// Decision is the guard verdict.
type Decision struct {
	OK      bool
	Kind    urpv1.CommandKind
	Reason  urpv1.RejectReason
	Message string
	// For setpoints: how long the setpoint may be acted upon.
	ValidFor time.Duration
	// Deadline also bounds asynchronous discrete command execution.
	Deadline time.Time
}

func reject(kind urpv1.CommandKind, r urpv1.RejectReason, format string, args ...any) Decision {
	return Decision{Kind: kind, Reason: r, Message: fmt.Sprintf(format, args...)}
}

// KindOf returns the command kind of an envelope.
func KindOf(env *urpv1.CommandEnvelope) urpv1.CommandKind {
	switch env.GetCommand().(type) {
	case *urpv1.CommandEnvelope_Velocity:
		return urpv1.CommandKind_COMMAND_KIND_VELOCITY_SETPOINT
	case *urpv1.CommandEnvelope_Hold:
		return urpv1.CommandKind_COMMAND_KIND_HOLD
	case *urpv1.CommandEnvelope_StopMotion:
		return urpv1.CommandKind_COMMAND_KIND_STOP_MOTION
	case *urpv1.CommandEnvelope_SetMode:
		return urpv1.CommandKind_COMMAND_KIND_SET_MODE
	case *urpv1.CommandEnvelope_Arm:
		return urpv1.CommandKind_COMMAND_KIND_ARM
	case *urpv1.CommandEnvelope_Disarm:
		return urpv1.CommandKind_COMMAND_KIND_DISARM
	case *urpv1.CommandEnvelope_MissionStart:
		return urpv1.CommandKind_COMMAND_KIND_MISSION_START
	case *urpv1.CommandEnvelope_MissionPause:
		return urpv1.CommandKind_COMMAND_KIND_MISSION_PAUSE
	case *urpv1.CommandEnvelope_MissionResume:
		return urpv1.CommandKind_COMMAND_KIND_MISSION_RESUME
	case *urpv1.CommandEnvelope_MissionAbort:
		return urpv1.CommandKind_COMMAND_KIND_MISSION_ABORT
	case *urpv1.CommandEnvelope_ReturnHome:
		return urpv1.CommandKind_COMMAND_KIND_RETURN_HOME
	case *urpv1.CommandEnvelope_Takeoff:
		return urpv1.CommandKind_COMMAND_KIND_TAKEOFF
	case *urpv1.CommandEnvelope_Land:
		return urpv1.CommandKind_COMMAND_KIND_LAND
	case *urpv1.CommandEnvelope_SetOperatingMode:
		return urpv1.CommandKind_COMMAND_KIND_SET_OPERATING_MODE
	case *urpv1.CommandEnvelope_SetParameter:
		return urpv1.CommandKind_COMMAND_KIND_SET_PARAMETER
	case *urpv1.CommandEnvelope_CompassCalibration:
		return urpv1.CommandKind_COMMAND_KIND_COMPASS_CALIBRATION
	case *urpv1.CommandEnvelope_ResetLocalMap:
		return urpv1.CommandKind_COMMAND_KIND_RESET_LOCAL_MAP
	case *urpv1.CommandEnvelope_NavTask:
		return urpv1.CommandKind_COMMAND_KIND_NAV_TASK
	case *urpv1.CommandEnvelope_SetFrameAlignment:
		return urpv1.CommandKind_COMMAND_KIND_SET_FRAME_ALIGNMENT
	}
	return urpv1.CommandKind_COMMAND_KIND_UNSPECIFIED
}

// Check validates env against lease, time, sequence, mode and capability.
// On success the sequence is consumed (so a replay of the same envelope is
// rejected as STALE_SEQUENCE).
func (g *Guard) Check(env *urpv1.CommandEnvelope, now time.Time, caps *urpv1.CapabilitySet, v VehicleView) Decision {
	kind := KindOf(env)
	if kind == urpv1.CommandKind_COMMAND_KIND_UNSPECIFIED {
		return reject(kind, urpv1.RejectReason_REJECT_REASON_INVALID, "empty command")
	}
	if env.GetRobotId() != g.robotID {
		return reject(kind, urpv1.RejectReason_REJECT_REASON_INVALID, "command addressed to %q", env.GetRobotId())
	}
	issued := time.Unix(0, env.GetIssuedAtUnixNs())
	if skew := now.Sub(issued); skew > g.maxSkew || skew < -g.maxSkew {
		return reject(kind, urpv1.RejectReason_REJECT_REASON_EXPIRED, "issued_at differs from local clock by %s (> %s): delayed delivery or clock skew", skew.Round(time.Millisecond), g.maxSkew)
	}
	if env.GetExpiresAtUnixNs() <= 0 || !now.Before(time.Unix(0, env.GetExpiresAtUnixNs())) {
		return reject(kind, urpv1.RejectReason_REJECT_REASON_EXPIRED, "command expired")
	}

	isStop := kind == urpv1.CommandKind_COMMAND_KIND_STOP_MOTION
	var capability *urpv1.ControlCapability
	for _, c := range caps.GetControls() {
		if c.GetKind() == kind {
			capability = c
		}
	}
	if capability == nil && !isStop {
		return reject(kind, urpv1.RejectReason_REJECT_REASON_NOT_SUPPORTED, "%s not supported by this robot", kind)
	}
	// STOP_MOTION only ever reduces hazard: accepted without a lease, in any
	// mode, even with the e-stop engaged.
	if isStop {
		g.InvalidateManualInput()
		return Decision{OK: true, Kind: kind}
	}
	if v.Estop {
		g.InvalidateManualInput()
		return reject(kind, urpv1.RejectReason_REJECT_REASON_ESTOP_ENGAGED, "emergency stop engaged")
	}
	// The person at the transmitter drives: nothing remote may take over.
	if env.GetVelocity() != nil && caps.GetOperatingModePolicy() != urpv1.OperatingModePolicy_OPERATING_MODE_POLICY_UNSPECIFIED && !urp.WebSelectedModes(caps) {
		return reject(kind, urpv1.RejectReason_REJECT_REASON_NOT_SUPPORTED, "unknown manual authority policy")
	}
	if urp.WebSelectedModes(caps) {
		if env.GetVelocity() != nil {
			if !v.Armed {
				g.InvalidateManualInput()
				return reject(kind, urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED, "manual input requires an armed vehicle")
			}
			if err := urp.CheckManualAuthority(v.Operating, v.Rc, 0); err != nil {
				g.InvalidateManualInput()
				return reject(kind, urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED, "%s", err)
			}
			if err := urp.CheckManualInput(env.GetVelocity()); err != nil {
				return reject(kind, urpv1.RejectReason_REJECT_REASON_INVALID, "%s", err)
			}
		}
	} else if v.Operating == urpv1.OperatingMode_OPERATING_MODE_MANUAL && takesOver(env) {
		return reject(kind, urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED, "RC manual mode is active")
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case g.lease == nil || !now.Before(g.lease.validUntil):
		return reject(kind, urpv1.RejectReason_REJECT_REASON_NO_LEASE, "no live lease on robot")
	case env.GetLeaseId() != g.lease.id:
		return reject(kind, urpv1.RejectReason_REJECT_REASON_LEASE_MISMATCH, "lease %s is not the active lease", env.GetLeaseId())
	case env.GetOperatorId() != g.lease.operatorID:
		return reject(kind, urpv1.RejectReason_REJECT_REASON_LEASE_MISMATCH, "operator does not hold the lease")
	case env.GetSequence() <= g.lastSeq:
		return reject(kind, urpv1.RejectReason_REJECT_REASON_STALE_SEQUENCE, "sequence %d <= last %d (duplicate or reordered)", env.GetSequence(), g.lastSeq)
	}
	if now.Before(g.calUntil) && (kind == urpv1.CommandKind_COMMAND_KIND_ARM || kind == urpv1.CommandKind_COMMAND_KIND_MISSION_START || kind == urpv1.CommandKind_COMMAND_KIND_MISSION_RESUME) {
		return reject(kind, urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED, "compass calibration in progress")
	}
	// A mission runs only when the operator chose Mission mode.
	if (kind == urpv1.CommandKind_COMMAND_KIND_MISSION_START || kind == urpv1.CommandKind_COMMAND_KIND_MISSION_RESUME) &&
		v.Operating != urpv1.OperatingMode_OPERATING_MODE_MISSION {
		return reject(kind, urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED, "select Mission mode first")
	}
	// Tuning happens before a run, never while the vehicle can move.
	if kind == urpv1.CommandKind_COMMAND_KIND_SET_PARAMETER && v.Armed {
		return reject(kind, urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED, "disarm the vehicle before changing parameters")
	}
	// Moving the navigation frame makes PX4's position jump.
	if kind == urpv1.CommandKind_COMMAND_KIND_SET_FRAME_ALIGNMENT && v.Armed {
		return reject(kind, urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED, "disarm the vehicle before changing its navigation frame")
	}
	// Compass calibration needs a still, disarmed, idle vehicle; while it runs
	// nothing may arm it or start a mission (PX4 would also refuse, but the
	// edge does not rely on that).
	cal := env.GetCompassCalibration()
	startsCal := cal != nil && !cal.GetCancel()
	if startsCal {
		switch {
		case v.Armed:
			return reject(kind, urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED, "disarm the vehicle before calibrating the compass")
		case v.Operating != urpv1.OperatingMode_OPERATING_MODE_IDLE && v.Operating != urpv1.OperatingMode_OPERATING_MODE_UNSPECIFIED:
			return reject(kind, urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED, "compass calibration needs Idle operating mode (now %s)", v.Operating)
		case v.Mode == "AUTO":
			return reject(kind, urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED, "compass calibration not allowed in mode %s", v.Mode)
		}
	}
	if env.GetExpectedMode() != "" && env.GetExpectedMode() != v.Mode {
		return reject(kind, urpv1.RejectReason_REJECT_REASON_MODE_MISMATCH, "vehicle in %s, command expects %s", v.Mode, env.GetExpectedMode())
	}
	if kind == urpv1.CommandKind_COMMAND_KIND_NAV_TASK {
		if err := urp.ValidateNavTask(env.GetNavTask(), now); err != nil {
			return reject(kind, urpv1.RejectReason_REJECT_REASON_INVALID, "%s", err)
		}
	}
	if am := capability.GetAllowedModes(); len(am) > 0 && !slices.Contains(am, v.Mode) {
		if urp.WebSelectedModes(caps) {
			g.invalidateManualInput()
		}
		return reject(kind, urpv1.RejectReason_REJECT_REASON_MODE_MISMATCH, "%s not allowed in mode %s (allowed: %v)", kind, v.Mode, am)
	}
	d := Decision{OK: true, Kind: kind, Deadline: time.Unix(0, env.GetExpiresAtUnixNs())}
	if g.lease.validUntil.Before(d.Deadline) {
		d.Deadline = g.lease.validUntil
	}
	if sp := env.GetVelocity(); sp != nil {
		if r, msg := checkVelocity(sp, capability); r != urpv1.RejectReason_REJECT_REASON_UNSPECIFIED {
			return reject(kind, r, "%s", msg)
		}
		d.ValidFor = time.Duration(env.GetTtlMs()) * time.Millisecond
		if t := time.Duration(capability.GetSetpointTimeoutMs()) * time.Millisecond; t > 0 && (d.ValidFor == 0 || t < d.ValidFor) {
			d.ValidFor = t
		}
		if remaining := time.Unix(0, env.GetExpiresAtUnixNs()).Sub(now); remaining < d.ValidFor {
			d.ValidFor = remaining
		}
		if remaining := g.lease.validUntil.Sub(now); remaining < d.ValidFor {
			d.ValidFor = remaining
		}
		if d.ValidFor <= 0 {
			return reject(kind, urpv1.RejectReason_REJECT_REASON_INVALID, "setpoint without ttl")
		}
		if urp.WebSelectedModes(caps) {
			if sp.GetInputExpiresAtUnixNs() <= now.UnixNano() || sp.GetInputExpiresAtUnixNs() < env.GetExpiresAtUnixNs() {
				return reject(kind, urpv1.RejectReason_REJECT_REASON_EXPIRED, "manual input original deadline expired or extended")
			}
			if g.lease.expiresAt <= 0 {
				return reject(kind, urpv1.RejectReason_REJECT_REASON_NO_LEASE, "manual input requires an absolute lease expiry")
			}
			if !now.Before(g.inputUntil) {
				g.invalidateManualInput()
			}
			if sp.GetInputBegin() {
				_, seen := g.inputs[sp.GetInputSessionId()]
				if g.inputID != "" || seen || len(g.inputs) >= 4096 {
					return reject(kind, urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED, "input BEGIN is active or retired")
				}
				if g.inputs == nil {
					g.inputs = make(map[string]struct{})
				}
				g.inputs[sp.GetInputSessionId()] = struct{}{}
				g.inputID = sp.GetInputSessionId()
				g.inputEpoch = sp.GetAuthorityEpoch()
			} else if g.inputID == "" || g.inputID != sp.GetInputSessionId() || g.inputEpoch != sp.GetAuthorityEpoch() {
				return reject(kind, urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED, "input requires a fresh BEGIN")
			}
			if sp.GetInputSequence() <= g.inputSequence {
				return reject(kind, urpv1.RejectReason_REJECT_REASON_STALE_SEQUENCE, "input sample is duplicate or reordered")
			}
			g.inputSequence = sp.GetInputSequence()
			g.inputUntil = now.Add(d.ValidFor)
			if sp.GetInputEnd() {
				g.invalidateManualInput()
			}
		}
	}
	g.lastSeq = env.GetSequence()
	if startsCal {
		g.calUntil = now.Add(CalibrationTimeout)
	}
	return d
}

// takesOver reports commands that would hand the vehicle to a remote or
// autonomous driver.
func takesOver(env *urpv1.CommandEnvelope) bool {
	switch c := env.GetCommand().(type) {
	case *urpv1.CommandEnvelope_Velocity:
		return true
	case *urpv1.CommandEnvelope_MissionStart, *urpv1.CommandEnvelope_MissionResume:
		return true
	case *urpv1.CommandEnvelope_NavTask:
		return c.NavTask.GetKind() != urpv1.NavTaskKind_NAV_TASK_KIND_HOLD
	case *urpv1.CommandEnvelope_SetOperatingMode:
		m := c.SetOperatingMode.GetMode()
		return m == urpv1.OperatingMode_OPERATING_MODE_MISSION || m == urpv1.OperatingMode_OPERATING_MODE_AI
	}
	return false
}

func checkVelocity(sp *urpv1.VelocitySetpoint, c *urpv1.ControlCapability) (urpv1.RejectReason, string) {
	if sp.GetFrame() != c.GetFrame() {
		return urpv1.RejectReason_REJECT_REASON_INVALID, fmt.Sprintf("frame %s, expected %s", sp.GetFrame(), c.GetFrame())
	}
	l, a, lim := sp.GetLinearMps(), sp.GetAngularRadps(), c.GetLimits()
	pairs := []struct {
		v, max float64
		name   string
	}{
		{l.GetX(), lim.GetMaxLinearXMps(), "linear.x"}, {l.GetY(), lim.GetMaxLinearYMps(), "linear.y"},
		{l.GetZ(), lim.GetMaxLinearZMps(), "linear.z"}, {a.GetX(), 0, "angular.x"}, {a.GetY(), 0, "angular.y"},
		{a.GetZ(), lim.GetMaxAngularZRadps(), "angular.z"},
	}
	for _, p := range pairs {
		if math.IsNaN(p.v) || math.IsInf(p.v, 0) {
			return urpv1.RejectReason_REJECT_REASON_INVALID, p.name + " not finite"
		}
		if math.Abs(p.v) > p.max {
			return urpv1.RejectReason_REJECT_REASON_OUT_OF_BOUNDS, fmt.Sprintf("%s=%.3f exceeds %.3f", p.name, p.v, p.max)
		}
	}
	if err := urp.CheckVelocityDirection(sp, c); err != nil {
		return urpv1.RejectReason_REJECT_REASON_OUT_OF_BOUNDS, err.Error()
	}
	return urpv1.RejectReason_REJECT_REASON_UNSPECIFIED, ""
}
