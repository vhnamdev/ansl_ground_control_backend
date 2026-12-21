package mavlink

import (
	"context"
	"errors"
	"math"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/ansl/ground-control/backend/internal/urp"
	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
	"github.com/bluenviron/gomavlib/v3/pkg/message"
)

// Firmware publishes this key from input_rc loss/failsafe evidence, not stick
// positions or the continued presence of RC_CHANNELS. Old firmware stays unknown.
const rcLinkKey = "ANSL_RC"

// Match ManualV2Core::TIMEOUT in firmware/manual_v2/ManualV2Core.hpp.
// This is the maximum age encoded in a Manual V2 frame (seconds).
const manualV2MaxAgeSeconds = 0.30

// Caller holds a.mu. No write or mode change from an RC telemetry callback.
func (a *Adapter) onRCLink(m *common.MessageNamedValueFloat, now time.Time) {
	if m.Name != rcLinkKey {
		return
	}
	v := &a.v
	if !v.rcLinkAt.IsZero() && int32(m.TimeBootMs-v.rcLinkBootMs) <= 0 {
		if m.TimeBootMs != v.rcLinkBootMs {
			v.rcLink = 0
			v.rcLinkAt = time.Time{}
			v.rcLinkBootMs = m.TimeBootMs
		}
		return
	}
	v.rcLinkBootMs = m.TimeBootMs
	if m.Value != 1 && m.Value != 2 {
		v.rcLink = 0
		v.rcLinkAt = time.Time{}
		return
	}
	v.rcLink = urpv1.RcLinkState(m.Value)
	v.rcLinkAt = now
}

// Caller holds a.mu.
func (a *Adapter) manualVelocityReady(now time.Time, op urpv1.OperatingMode, rc *urpv1.RcState) bool {
	return a.v.sysID != 0 && !a.v.lastHB.IsZero() && !now.Before(a.v.lastHB) && now.Sub(a.v.lastHB) <= 1500*time.Millisecond && a.v.systemStatus == common.MAV_STATE_ACTIVE && a.v.armed && a.v.mode == "MANUAL" && urp.CheckManualAuthority(op, rc, 0) == nil
}

func (a *Adapter) nominalFrame(seq uint8, x, yaw, age float64, fsm, flags uint8, id uint16, now time.Time) (*common.MessageDebugFloatArray, error) {
	// Keep the old Mission V2 source unchanged. A separate array/source makes old
	// receivers fail closed instead of treating keyboard input as a mission.
	if a.cfg.Control == ControlManualV2 {
		if id == 0 || (!a.manualReverseEnabled() && x < 0) || math.Abs(x) > .25 || math.Abs(yaw) > .3 || age < 0 || age > manualV2MaxAgeSeconds || math.IsNaN(x+yaw+age) || math.IsInf(x+yaw+age, 0) {
			return nil, errors.New("invalid manual velocity frame")
		}
		return velocityV2Frame(seq, x, yaw, age, fsm, flags, id, now, 1, 0x4d41, "MANV2")
	}
	return mv2Frame(seq, x, yaw, age, fsm, flags, id, now)
}

func (a *Adapter) selectWebOperatingMode(ctx context.Context, mode urpv1.OperatingMode) adapter.Result {
	switch mode {
	case urpv1.OperatingMode_OPERATING_MODE_MANUAL, urpv1.OperatingMode_OPERATING_MODE_MISSION, urpv1.OperatingMode_OPERATING_MODE_AI, urpv1.OperatingMode_OPERATING_MODE_IDLE:
	default:
		return adapter.Rejected(urpv1.RejectReason_REJECT_REASON_INVALID, "unknown operating mode")
	}
	// Leaving web Manual while armed in PX4 MANUAL (or a failsafe HOLD whose intent is still
	// MANUAL) with no RC pilot: after revoking the manual
	// grant, put PX4 in HOLD at once (well inside COM_RC_LOSS_T). Otherwise PX4
	// keeps MANUAL as the intended mode with no input source, trips the
	// manual-control-loss failsafe and refuses AUTO (ugv-202, 2026-11-27).
	a.mu.Lock()
	leavingManual := a.cfg.Control == ControlManualV2 && mode != urpv1.OperatingMode_OPERATING_MODE_MANUAL && a.v.armed && (a.v.mode == "MANUAL" || a.v.mode == "HOLD") && a.v.rcLink != urpv1.RcLinkState_RC_LINK_STATE_ON
	a.mu.Unlock()
	pending := a.interruptVelocity()
	v := &a.velocity
	v.mu.Lock()
	wasActive := v.active
	if a.cfg.Control == ControlManualV2 {
		if err := a.endManualAuthority(); err != nil {
			v.mu.Unlock()
			return adapter.Result{Status: urpv1.AckStatus_ACK_STATUS_FAILED, Message: err.Error()}
		}
	}
	v.terminal = true
	v.x, v.yaw = 0, 0
	a.mu.Lock()
	old := a.v.selected
	activeAuto := a.v.armed && a.v.mode == "AUTO"
	a.mu.Unlock()
	v.mu.Unlock()
	if wasActive {
		if err := a.velocityTick(); err != nil {
			return adapter.Result{Status: urpv1.AckStatus_ACK_STATUS_FAILED, Message: err.Error()}
		}
	}
	if pending || (old != mode && activeAuto && mode != urpv1.OperatingMode_OPERATING_MODE_MISSION) {
		if err := a.setPX4ModeWithWriter(ctx, px4MainAuto, px4SubLoiter, "HOLD", a.send); err != nil {
			return adapter.Result{Status: urpv1.AckStatus_ACK_STATUS_FAILED, Message: err.Error()}
		}
	} else if leavingManual {
		// Best effort: the manual grant is already revoked, so a failed HOLD
		// leaves the previous behaviour (PX4 failsafe holds) rather than a new risk.
		if err := a.setPX4ModeWithWriter(ctx, px4MainAuto, px4SubLoiter, "HOLD", a.send); err != nil {
			a.log.Warn("HOLD after leaving web Manual failed; PX4 failsafe may engage", "err", err)
		}
	}
	if mode == urpv1.OperatingMode_OPERATING_MODE_MANUAL {
		a.mu.Lock()
		a.manual.preparingMode = true
		a.mu.Unlock()
		defer func() { a.mu.Lock(); a.manual.preparingMode = false; a.mu.Unlock() }()
		a.mu.Lock()
		nativeManual := a.v.mode == "MANUAL"
		a.mu.Unlock()
		if !nativeManual {
			ready, err := a.manualReadinessTick()
			if err != nil {
				return adapter.Result{Status: urpv1.AckStatus_ACK_STATUS_FAILED, Message: err.Error()}
			}
			if ready {
				select {
				case <-ctx.Done():
					return adapter.Result{Status: urpv1.AckStatus_ACK_STATUS_FAILED, Message: ctx.Err().Error()}
				case <-time.After(120 * time.Millisecond):
				}
			}
			if err := a.prepareManualMode(ctx, "MANUAL"); err != nil {
				return adapter.Result{Status: urpv1.AckStatus_ACK_STATUS_FAILED, Message: err.Error()}
			}
		}
	}
	// Serialize the selected mode with the nominal writer. An old sample cannot
	// be resent after the new operating mode has been acknowledged.
	v.mu.Lock()
	if err := ctx.Err(); err != nil {
		v.mu.Unlock()
		return adapter.Result{Status: urpv1.AckStatus_ACK_STATUS_FAILED, Message: err.Error()}
	}
	a.mu.Lock()
	a.v.selected = mode
	a.v.selectSeq++
	a.mu.Unlock()
	v.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return adapter.Result{Status: urpv1.AckStatus_ACK_STATUS_FAILED, Message: err.Error()}
	}
	return adapter.Applied("operating mode selected on web; RC power does not select the mode")
}

func (a *Adapter) prepareManualMode(ctx context.Context, want string) error {
	if want != "MANUAL" && want != "HOLD" {
		return errors.New("manual-v2 exposes PX4 MANUAL or HOLD preparation only")
	}
	a.mu.Lock()
	now := a.now()
	fresh := !a.v.lastHB.IsZero() && !now.Before(a.v.lastHB) && now.Sub(a.v.lastHB) <= 1500*time.Millisecond && (a.v.systemStatus == common.MAV_STATE_ACTIVE || a.v.systemStatus == common.MAV_STATE_STANDBY)
	a.mu.Unlock()
	if !fresh {
		return errors.New("PX4 heartbeat/health unavailable")
	}
	a.interruptVelocity()
	a.stopVelocity()
	if want == "MANUAL" {
		return a.setPX4ModeWithWriter(ctx, px4MainManual, 0, want, a.send)
	}
	return a.setPX4ModeWithWriter(ctx, px4MainAuto, px4SubLoiter, want, a.send)
}

// PX4 keeps all normal arming checks; param2 remains zero (never force).
func (a *Adapter) setManualArmed(ctx context.Context, env *urpv1.CommandEnvelope, want bool) adapter.Result {
	if a.cfg.Control != ControlManualV2 {
		return adapter.Rejected(urpv1.RejectReason_REJECT_REASON_NOT_SUPPORTED, "arming is not exposed by this profile")
	}
	_, epoch := a.interruptVelocityEpoch()
	a.stopVelocity()
	check := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if a.velocity.stopEpoch.Load() != epoch {
			return errors.New("arming interrupted by STOP or authority loss")
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		now := a.now()
		if env.GetExpiresAtUnixNs() <= 0 || !now.Before(time.Unix(0, env.GetExpiresAtUnixNs())) {
			return errors.New("arming command expired")
		}
		if a.v.lastHB.IsZero() || now.Before(a.v.lastHB) || now.Sub(a.v.lastHB) > 1500*time.Millisecond {
			return errors.New("fresh autopilot heartbeat required")
		}
		if want {
			op, rc := a.operatingMode(now)
			if a.v.mode != "MANUAL" || (a.v.systemStatus != common.MAV_STATE_STANDBY && a.v.systemStatus != common.MAV_STATE_ACTIVE) {
				return errors.New("ARM requires healthy native MANUAL")
			}
			if err := urp.CheckManualAuthority(op, rc, 0); err != nil {
				return err
			}
		}
		return nil
	}
	if err := check(); err != nil {
		return adapter.Rejected(urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED, err.Error())
	}
	write := func(msg message.Message) error {
		a.velocity.motionMu.Lock()
		defer a.velocity.motionMu.Unlock()
		if err := check(); err != nil {
			return err
		}
		if a.velocity.commandWrite != nil {
			return a.velocity.commandWrite(msg)
		}
		return a.send(msg)
	}
	value := float32(0)
	if want {
		value = 1
	}
	if err := a.commandWithWriter(ctx, common.MAV_CMD_COMPONENT_ARM_DISARM, value, 0, 0, write); err != nil {
		return adapter.Result{Status: urpv1.AckStatus_ACK_STATUS_FAILED, Message: err.Error()}
	}
	timer := time.NewTimer(modeTimeout)
	defer timer.Stop()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		if err := check(); err != nil {
			return adapter.Result{Status: urpv1.AckStatus_ACK_STATUS_FAILED, Message: err.Error()}
		}
		a.mu.Lock()
		observed := a.v.armed == want
		a.mu.Unlock()
		if observed {
			return adapter.Applied("PX4 arming state observed; normal safety checks retained")
		}
		select {
		case <-ctx.Done():
			return adapter.Result{Status: urpv1.AckStatus_ACK_STATUS_FAILED, Message: ctx.Err().Error()}
		case <-timer.C:
			return adapter.Result{Status: urpv1.AckStatus_ACK_STATUS_FAILED, Message: "PX4 acknowledged but arming state was not observed"}
		case <-tick.C:
		}
	}
}
