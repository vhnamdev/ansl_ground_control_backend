package mavlink

// Robot-side reverse (owner 2026-12-11): the onboard navigation backs the robot out of a dead end
// without the web. It rides the existing manual-v2 authority path (same PX4 MANUAL selection, signed
// frames, firmware receiver epoch and 0.25 m/s limit); only the lease/session identity is the edge's own.
import (
	"context"
	"errors"
	"sync"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/ansl/ground-control/backend/internal/urp"
	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
	"github.com/google/uuid"
)

const reverseOperator = "onboard-reverse"

type onboardReverse struct {
	mu         sync.Mutex
	active     bool
	began      bool
	lease      uuid.UUID
	input      uuid.UUID
	seq        uint64
	saved      urpv1.OperatingMode
	selectSeq  uint64
	ownLease   bool
	selectMode func(context.Context, urpv1.OperatingMode) adapter.Result // test seam
	forceHold  func(context.Context) error                               // test seam
}

func (a *Adapter) ReverseBegin(ctx context.Context) error {
	if !a.manualReverseEnabled() {
		return errors.New("reverse is not enabled on this robot")
	}
	r := &a.reverse
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active {
		return errors.New("reverse already running")
	}
	v := &a.velocity
	v.mu.Lock()
	busy := v.active || v.fault || v.suspended
	v.mu.Unlock()
	if busy {
		return errors.New("an operator manual session is active or latched")
	}
	a.mu.Lock()
	now := a.now()
	op, rc := a.operatingMode(now)
	switch {
	case op == urpv1.OperatingMode_OPERATING_MODE_MANUAL:
		a.mu.Unlock()
		return errors.New("operator selected MANUAL")
	case !a.v.armed || a.v.systemStatus != common.MAV_STATE_ACTIVE || a.v.lastHB.IsZero() || now.Sub(a.v.lastHB) > 1500*time.Millisecond:
		a.mu.Unlock()
		return errors.New("vehicle must be armed with a fresh autopilot heartbeat")
	case urp.CheckManualAuthority(urpv1.OperatingMode_OPERATING_MODE_MANUAL, rc, 0) != nil:
		a.mu.Unlock()
		return errors.New("RC link is on or unknown: a pilot may be at the transmitter")
	}
	r.saved = op
	r.lease = uuid.New()
	if id, err := uuid.Parse(a.manual.leaseID); err == nil && a.manual.operatorID != "" && now.Before(a.manual.leaseUntil) {
		r.lease = id // an operator lease already feeds the neutral source: use the same identity
	} else {
		a.manual.leaseID, a.manual.operatorID, a.manual.leaseUntil, a.manual.internalLease = r.lease.String(), reverseOperator, now.Add(15*time.Second), true
		r.ownLease = true
	}
	a.mu.Unlock()
	sel := r.selectMode
	if sel == nil {
		sel = a.selectWebOperatingMode
	}
	a.mu.Lock()
	before := a.v.selectSeq
	a.mu.Unlock()
	res := sel(ctx, urpv1.OperatingMode_OPERATING_MODE_MANUAL)
	// A STOP/command may cancel ctx during the (slow) switch: undo with a fresh context, never the cancelled one.
	failure := ""
	if res.Status != urpv1.AckStatus_ACK_STATUS_APPLIED {
		failure = "PX4 MANUAL selection failed: " + res.Message
	} else if err := ctx.Err(); err != nil {
		failure = "reverse cancelled during MANUAL selection: " + err.Error()
	}
	if failure != "" {
		a.reverseAbortBegin(ctx, before)
		return errors.New(failure)
	}
	a.mu.Lock()
	r.selectSeq = a.v.selectSeq
	if r.ownLease { // the lease must outlive a slow mode switch: begin + 12 s cap + margin
		a.manual.leaseUntil = a.now().Add(15 * time.Second)
	}
	a.mu.Unlock()
	r.active, r.began, r.input, r.seq = true, false, uuid.New(), 0
	return nil
}

func (a *Adapter) reverseSetpoint(x, yaw float64, end bool) error {
	r := &a.reverse
	now := a.now()
	a.mu.Lock()
	epoch := a.authorityEpoch(now)
	a.mu.Unlock()
	r.seq++
	sp := &urpv1.VelocitySetpoint{Frame: urpv1.Frame_FRAME_BODY_FLU, LinearMps: &urpv1.Vector3{X: x}, AngularRadps: &urpv1.Vector3{Z: yaw},
		InputSessionId: r.input.String(), AuthorityEpoch: epoch, InputSequence: r.seq,
		InputExpiresAtUnixNs: now.Add(velocityTTL).UnixNano(), InputBegin: !r.began, InputEnd: end}
	env := &urpv1.CommandEnvelope{RobotId: a.cfg.RobotID, OperatorId: reverseOperator, LeaseId: r.lease.String(), Sequence: r.seq,
		Command: &urpv1.CommandEnvelope_Velocity{Velocity: sp}}
	if err := a.ApplyAuthorizedSetpoint(env, now.Add(velocityTTL)); err != nil {
		return err
	}
	r.began = true
	return nil
}

func (a *Adapter) ReverseFrame(x, yaw float64) error {
	r := &a.reverse
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.active {
		return errors.New("no reverse in progress")
	}
	return a.reverseSetpoint(x, yaw, false)
}

// ReverseEnd always ends the authority session and clears the internal lease; it restores the mode that
// was selected before (HOLD in PX4) unless somebody else selected a mode in between.
func (a *Adapter) ReverseEnd(ctx context.Context) {
	r := &a.reverse
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.active {
		return
	}
	r.active = false
	if r.began {
		if err := a.reverseSetpoint(0, 0, true); err != nil {
			a.velocity.mu.Lock()
			if err := a.endManualAuthority(); err != nil {
				a.log.Error("reverse authority END failed", "err", err)
			}
			a.velocity.mu.Unlock()
		}
	}
	a.reverseRelease()
	a.mu.Lock()
	unchanged := a.v.selectSeq == r.selectSeq
	a.mu.Unlock()
	if unchanged {
		a.reverseRestore(ctx, r.saved, "")
	}
}

func (a *Adapter) reverseRelease() {
	r := &a.reverse
	a.mu.Lock()
	if r.ownLease && a.manual.internalLease {
		a.manual.leaseID, a.manual.operatorID, a.manual.leaseUntil, a.manual.internalLease = "", "", time.Time{}, false
	}
	r.ownLease = false
	a.mu.Unlock()
}

func (a *Adapter) reverseRestore(ctx context.Context, mode urpv1.OperatingMode, why string) {
	sel := a.reverse.selectMode
	if sel == nil {
		sel = a.selectWebOperatingMode
	}
	if res := sel(ctx, mode); res.Status != urpv1.AckStatus_ACK_STATUS_APPLIED {
		a.log.Warn("reverse: restoring the previous mode failed", "mode", mode.String(), "msg", res.Message, "after", why)
	}
}

// reverseAbortBegin undoes a failed Begin: lease released, previously selected mode back (unless another
// selection happened meanwhile) and PX4 forced to HOLD, all on a fresh context.
func (a *Adapter) reverseAbortBegin(ctx context.Context, selectSeqBefore uint64) {
	r := &a.reverse
	a.reverseRelease()
	fresh, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	a.mu.Lock()
	others := a.v.selectSeq-selectSeqBefore > 1
	a.mu.Unlock()
	if !others {
		a.reverseRestore(fresh, r.saved, "begin aborted")
	}
	hold := r.forceHold
	if hold == nil {
		hold = func(c context.Context) error { return a.prepareManualMode(c, "HOLD") }
	}
	if err := hold(fresh); err != nil {
		a.log.Warn("reverse: forcing HOLD after an aborted begin failed", "err", err)
	}
}
