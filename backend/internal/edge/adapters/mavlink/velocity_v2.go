package mavlink

// Opt-in nominal velocity for the existing UGV Mission V2 receiver. The
// firmware's RC/Dock/CA arbitration remains downstream and unchanged.
import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/urp"
	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
	"github.com/bluenviron/gomavlib/v3/pkg/message"
)

const velocityTTL = 250 * time.Millisecond
const velocityRadius = .86

type nominalVelocity struct {
	authorityInput, authorityLease    [16]byte
	authorityEpoch, authoritySequence uint64
	stopEpoch                         atomic.Uint64
	nativeCancel                      context.CancelFunc
	motionMu                          sync.Mutex
	mu                                sync.Mutex
	active, terminal, used, fault     bool
	suspended, sawAuto                bool
	id                                uint16
	seq                               uint8
	started, sampled, until           time.Time
	x, yaw                            float64
	lastSentX                         float64
	reverseUntil                      time.Time
	// Optional test writer; production uses the adapter's existing USB node.
	write        func(*common.MessageDebugFloatArray) error
	commandWrite func(message.Message) error
}

func mv2Frame(seq uint8, speed, yaw, age float64, fsm, flags uint8, id uint16, now time.Time) (*common.MessageDebugFloatArray, error) {
	if id == 0 || speed < 0 || speed > .25 || math.Abs(yaw) > .3 || age < 0 || age > 1 || math.IsNaN(speed+yaw+age) || math.IsInf(speed+yaw+age, 0) {
		return nil, errors.New("invalid nominal Mission V2 frame")
	}
	return velocityV2Frame(seq, speed, yaw, age, fsm, flags, id, now, 2, 0x4d56, "MV2")
}

func velocityV2Frame(seq uint8, speed, yaw, age float64, fsm, flags uint8, id uint16, now time.Time, source uint8, arrayID uint16, name string) (*common.MessageDebugFloatArray, error) {
	var b [24]byte
	b[0], b[1], b[2], b[3] = 0xaa, 0x55, 2, seq
	binary.LittleEndian.PutUint32(b[4:8], math.Float32bits(float32(speed)))
	// FLU left-positive -> firmware right-positive exactly once.
	binary.LittleEndian.PutUint32(b[8:12], math.Float32bits(float32(-yaw)))
	binary.LittleEndian.PutUint32(b[12:16], math.Float32bits(float32(age)))
	b[16], b[17], b[18] = source, fsm, flags
	binary.LittleEndian.PutUint16(b[20:22], id)
	crc := uint16(0xffff)
	for _, v := range b[:22] {
		crc ^= uint16(v) << 8
		for range 8 {
			if crc&0x8000 != 0 {
				crc = (crc << 1) ^ 0x1021
			} else {
				crc <<= 1
			}
		}
	}
	binary.LittleEndian.PutUint16(b[22:], crc)
	m := &common.MessageDebugFloatArray{TimeUsec: uint64(now.UnixMicro()), Name: name, ArrayId: arrayID}
	for i, v := range b {
		m.Data[i] = float32(v)
	}
	return m, nil
}

func (a *Adapter) missionEnabled() bool {
	return a.cfg.Control == ControlMission || a.velocityEnabled()
}
func (a *Adapter) velocityEnabled() bool {
	return a.cfg.Control == ControlMissionV2Velocity || a.cfg.Control == ControlManualV2
}

func (a *Adapter) velocityConfigError() error {
	if a.cfg.Control == ControlManualV2 {
		if a.cfg.VehicleType != urpv1.VehicleType_VEHICLE_TYPE_UGV {
			return errors.New("manual-v2 requires UGV")
		}
		return nil
	}
	if a.cfg.Control != ControlMissionV2Velocity {
		return nil
	}
	if a.cfg.VehicleType != urpv1.VehicleType_VEHICLE_TYPE_UGV || !a.cfg.RCManual.Enabled() || !a.cfg.RCMission.Enabled() {
		return errors.New("mission-v2-velocity requires UGV and explicit RC manual + mission selector rules")
	}
	return nil
}
func velocityCapability() *urpv1.ControlCapability {
	return &urpv1.ControlCapability{
		Kind: urpv1.CommandKind_COMMAND_KIND_VELOCITY_SETPOINT, Frame: urpv1.Frame_FRAME_BODY_FLU,
		SetpointTimeoutMs: 250, AllowedModes: []string{"HOLD"}, Limits: &urpv1.VelocityLimits{MaxLinearXMps: .25, MaxAngularZRadps: .3, ForwardOnly: true, MinTurnRadiusM: velocityRadius},
	}
}

// Reverse is opt-in and never changes the Mission V2 profile.
func (a *Adapter) manualReverseEnabled() bool {
	return a.cfg.Control == ControlManualV2 && a.cfg.ManualReverse
}

func (a *Adapter) velocityCapability() *urpv1.ControlCapability {
	c := velocityCapability()
	if a.manualReverseEnabled() {
		c.Limits.ForwardOnly = false
	}
	return c
}

// Caller holds velocity.mu. Start the dwell only after the zero frame was sent.
func (a *Adapter) manualFrameSpeed(x float64, now time.Time) float64 {
	v := &a.velocity
	if a.manualReverseEnabled() && (now.Before(v.reverseUntil) || v.lastSentX*x < 0) {
		return 0
	}
	return x
}

func (a *Adapter) manualFrameSent(requested, sent float64, now time.Time) {
	v := &a.velocity
	if a.manualReverseEnabled() {
		if v.lastSentX*requested < 0 {
			v.reverseUntil = now.Add(300 * time.Millisecond)
		}
		v.lastSentX = sent
	}
}

// Caller holds a.mu. No mode change, arming, parameter write or CA override.
func (a *Adapter) velocityReady(now time.Time) bool {
	op, rc := a.operatingMode(now)
	if a.cfg.Control == ControlManualV2 {
		return a.manualVelocityReady(now, op, rc)
	}
	return a.v.sysID != 0 && !a.v.lastHB.IsZero() && now.Sub(a.v.lastHB) >= 0 && now.Sub(a.v.lastHB) <= 1500*time.Millisecond && a.v.systemStatus == common.MAV_STATE_ACTIVE && a.v.armed && a.v.mode == "HOLD" && rc.Present && !rc.Stale && op == urpv1.OperatingMode_OPERATING_MODE_MISSION
}
func (a *Adapter) ApplySetpoint(sp *urpv1.VelocitySetpoint) error {
	return a.ApplyTimedSetpoint(sp, time.Time{})
}
func (a *Adapter) ApplyTimedSetpoint(sp *urpv1.VelocitySetpoint, validUntil time.Time) error {
	if !a.velocityEnabled() {
		return ErrReadOnly
	}
	if a.cfg.Control == ControlManualV2 {
		return errors.New("manual-v2 requires validated authority envelope")
	}
	c := velocityCapability()
	if sp == nil {
		return errors.New("missing velocity")
	}
	if reason, msg := checkNominalSetpoint(sp, c); reason {
		return errors.New(msg)
	}
	v := &a.velocity
	v.mu.Lock()
	defer v.mu.Unlock()
	a.mu.Lock()
	now := a.now()
	ready := a.velocityReady(now)
	a.mu.Unlock()
	if validUntil.IsZero() || validUntil.After(now.Add(velocityTTL)) {
		validUntil = now.Add(velocityTTL)
	}
	if !validUntil.After(now) {
		v.terminal = true
		return errors.New("nominal setpoint already expired")
	}
	if v.fault {
		return errors.New("nominal transport fault; disarm and recheck the link before retrying")
	}
	if v.suspended {
		return errors.New("native mission handoff is latched; return from AUTO to HOLD or disarm before manual input")
	}
	if !ready {
		v.terminal = true
		return errors.New("nominal velocity requires armed HOLD, fresh RC Mission selection and a live autopilot")
	}
	if !v.active {
		id := uint16(now.Unix())
		if id == 0 {
			id = 1
		}
		if v.id != 0 && (uint16(id-v.id) == 0 || uint16(id-v.id) > 32767) {
			id = v.id + 1
			if id == 0 {
				id = 1
			}
		}
		v.id, v.started, v.active = id, now, true
	}
	v.used = true
	v.x, v.yaw, v.sampled, v.terminal = sp.GetLinearMps().GetX(), sp.GetAngularRadps().GetZ(), now, false
	v.until = validUntil
	return nil
}
func checkNominalSetpoint(sp *urpv1.VelocitySetpoint, c *urpv1.ControlCapability) (bool, string) {
	if sp.GetFrame() != c.GetFrame() {
		return true, "nominal velocity requires BODY_FLU"
	}
	if err := urp.CheckFinite(sp); err != nil {
		return true, err.Error()
	}
	l, r := sp.GetLinearMps(), sp.GetAngularRadps()
	if (c.GetLimits().GetForwardOnly() && l.GetX() < 0) || math.Abs(l.GetX()) > .25 || l.GetY() != 0 || l.GetZ() != 0 || r.GetX() != 0 || r.GetY() != 0 || math.Abs(r.GetZ()) > .3 {
		return true, "nominal velocity exceeds forward-only profile"
	}
	if err := urp.CheckVelocityDirection(sp, c); err != nil {
		return true, err.Error()
	}
	return false, ""
}
func (a *Adapter) stopVelocity() bool {
	if !a.velocityEnabled() {
		return false
	}
	v := &a.velocity
	v.mu.Lock()
	defer v.mu.Unlock()
	if a.cfg.Control == ControlManualV2 {
		was := v.active
		if err := a.endManualAuthority(); err != nil {
			a.log.Error("manual authority revoke failed", "err", err)
		}
		return was
	}
	v.terminal = true
	return v.active
}

// Terminal STOP is retained: auto-release could restore an older PF controller.
func (a *Adapter) velocityTick() error {
	if !a.velocityEnabled() {
		return nil
	}
	if a.cfg.Control == ControlManualV2 {
		return a.manualAuthorityTick()
	}
	v := &a.velocity
	v.mu.Lock()
	defer v.mu.Unlock()
	a.mu.Lock()
	now := a.now()
	ready := a.velocityReady(now)
	disarmed := !a.v.armed && !a.v.lastHB.IsZero() && !now.Before(a.v.lastHB) && now.Sub(a.v.lastHB) <= 1500*time.Millisecond
	mode := a.v.mode
	unhealthy := a.v.systemStatus != common.MAV_STATE_ACTIVE && a.v.armed
	stale := a.v.lastHB.IsZero() || now.Sub(a.v.lastHB) > 1500*time.Millisecond || a.v.rcAt.IsZero() || now.Sub(a.v.rcAt) > rcTimeout
	if a.cfg.Control == ControlManualV2 {
		stale = a.v.lastHB.IsZero() || now.Sub(a.v.lastHB) > 1500*time.Millisecond
	}
	a.mu.Unlock()
	if disarmed {
		v.fault = false
		v.used = false
		v.suspended, v.sawAuto = false, false
	}
	if v.suspended && mode == "AUTO" {
		v.sawAuto = true
	}
	if v.suspended && v.sawAuto && mode == "HOLD" && ready {
		v.suspended, v.sawAuto = false, false
	}
	if !v.active {
		return nil
	}
	if !ready {
		if unhealthy || stale {
			v.fault = true
		}
		v.active = false
		v.terminal = true
		return nil
	}
	age := now.Sub(v.sampled)
	if age < 0 || age >= velocityTTL || !now.Before(v.until) {
		v.terminal = true
	}
	x, yaw, fsm, flags := v.x, v.yaw, uint8(2), uint8(1|8)
	if v.terminal {
		x, yaw, fsm, flags = 0, 0, 6, 1|16
	} else if now.Sub(v.started) < 500*time.Millisecond {
		flags |= 2
	}
	packet, err := a.nominalFrame(v.seq, x, yaw, 0, fsm, flags, v.id, now)
	// Packet age is age since the latest accepted input, not a new command timestamp.
	if !v.terminal {
		// Existing firmware expires age+time-since-frame at 0.30 s. Carry the
		// remaining Guard lifetime, with one 4 ms model tick of margin.
		wireAge := math.Max(0, .30-v.until.Sub(now).Seconds()+.004)
		packet, err = a.nominalFrame(v.seq, x, yaw, wireAge, fsm, flags, v.id, now)
	}
	if err != nil {
		v.terminal = true
		return err
	}
	v.seq++
	if v.write != nil {
		err = v.write(packet)
	} else {
		err = a.send(packet)
	}
	if err == nil && v.terminal && a.cfg.Control == ControlManualV2 {
		v.active = false
	}
	if err != nil {
		v.active = false
		v.terminal = true
		v.fault = true
		return fmt.Errorf("nominal Mission V2 write: %w", err)
	}
	return nil
}

// interruptVelocity linearizes cancellation with actual motion-enabling writes.
func (a *Adapter) interruptVelocity() bool { pending, _ := a.interruptVelocityEpoch(); return pending }
func (a *Adapter) interruptVelocityEpoch() (bool, uint64) {
	a.velocity.motionMu.Lock()
	defer a.velocity.motionMu.Unlock()
	epoch := a.velocity.stopEpoch.Add(1)
	pending := a.velocity.nativeCancel != nil
	if pending {
		a.velocity.nativeCancel()
	}
	return pending, epoch
}

// Only the first cancellation queues HOLD. interruptVelocity already queues it
// via its caller, so cancellation of that same context must not queue it again.
func (a *Adapter) expireNativeMission(epoch uint64) {
	v := &a.velocity
	v.motionMu.Lock()
	if v.stopEpoch.Load() != epoch {
		v.motionMu.Unlock()
		return
	}
	epoch = v.stopEpoch.Add(1)
	if v.nativeCancel != nil {
		v.nativeCancel()
	}
	v.motionMu.Unlock()
	go a.nominalStopMode(epoch)
}

func (a *Adapter) beginNativeMission(parent context.Context, epoch uint64) (context.Context, func(), uint64, error) {
	v := &a.velocity
	v.motionMu.Lock()
	defer v.motionMu.Unlock()
	if v.nativeCancel != nil || epoch != v.stopEpoch.Load() {
		return nil, nil, 0, errors.New("mission interrupted or already pending")
	}
	epoch = v.stopEpoch.Add(1)
	ctx, cancel := context.WithCancel(parent)
	v.nativeCancel = cancel
	return ctx, func() { v.motionMu.Lock(); v.nativeCancel = nil; cancel(); v.motionMu.Unlock() }, epoch, nil
}

func (a *Adapter) checkNativeMission(ctx context.Context, env *urpv1.CommandEnvelope, epoch uint64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if epoch != a.velocity.stopEpoch.Load() {
		return errors.New("mission interrupted by stop/lease loss")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	op, rc := a.operatingMode(now)
	if (a.cfg.Control == ControlMissionV2Velocity || env.GetExpiresAtUnixNs() > 0) && !now.Before(time.Unix(0, env.GetExpiresAtUnixNs())) {
		return errors.New("mission command expired")
	}
	if a.v.lastHB.IsZero() || now.Before(a.v.lastHB) || now.Sub(a.v.lastHB) > 1500*time.Millisecond || !a.v.armed || a.v.systemStatus != common.MAV_STATE_ACTIVE || (a.cfg.Control != ControlManualV2 && op == urpv1.OperatingMode_OPERATING_MODE_MANUAL) || (a.cfg.Control == ControlManualV2 && op != urpv1.OperatingMode_OPERATING_MODE_MISSION) || (a.cfg.Control == ControlMissionV2Velocity && (!rc.Present || rc.Stale || op != urpv1.OperatingMode_OPERATING_MODE_MISSION)) {
		return errors.New("mission requires fresh armed autopilot and RC Mission selection")
	}
	return nil
}

func (a *Adapter) nativeMissionWriter(ctx context.Context, env *urpv1.CommandEnvelope, epoch uint64) func(message.Message) error {
	return func(msg message.Message) error {
		a.velocity.motionMu.Lock()
		defer a.velocity.motionMu.Unlock()
		if err := a.checkNativeMission(ctx, env, epoch); err != nil {
			return err
		}
		if a.velocity.commandWrite != nil {
			return a.velocity.commandWrite(msg)
		}
		return a.send(msg)
	}
}

// Always queue HOLD after cancellation, even if the cached mode still says HOLD:
// an earlier AUTO write may be awaiting its ACK/heartbeat behind txMu.
func (a *Adapter) nominalStopMode(epoch uint64) {
	a.velocity.motionMu.Lock()
	if epoch != a.velocity.stopEpoch.Load() {
		a.velocity.motionMu.Unlock()
		return
	}
	if a.stopVelocity() {
		if err := a.velocityTick(); err != nil {
			a.log.Error("nominal stop failed", "err", err)
		}
	}
	a.velocity.motionMu.Unlock()
	write := func(msg message.Message) error {
		a.velocity.motionMu.Lock()
		defer a.velocity.motionMu.Unlock()
		if epoch != a.velocity.stopEpoch.Load() {
			return errors.New("superseded hold request")
		}
		a.mu.Lock()
		now := a.now()
		op, rc := a.operatingMode(now)
		fresh := !a.v.lastHB.IsZero() && !now.Before(a.v.lastHB) && now.Sub(a.v.lastHB) <= 1500*time.Millisecond && (a.cfg.Control == ControlManualV2 || op != urpv1.OperatingMode_OPERATING_MODE_MANUAL) && (a.cfg.Control != ControlMissionV2Velocity || (rc.Present && !rc.Stale))
		if a.cfg.Control == ControlManualV2 && a.v.rcLink == urpv1.RcLinkState_RC_LINK_STATE_ON {
			fresh = false
		}
		a.mu.Unlock()
		if !fresh {
			return errors.New("hold mode write withheld: autopilot/RC unavailable or RC manual")
		}
		if a.velocity.commandWrite != nil {
			return a.velocity.commandWrite(msg)
		}
		return a.send(msg)
	}
	if err := a.setPX4ModeWithWriter(context.Background(), px4MainAuto, px4SubLoiter, "HOLD", write); err != nil {
		a.log.Error("nominal HOLD mode failed", "err", err)
	}
}

// Separate from MAVLink receive: an explicit release must never stall RC updates.
func (a *Adapter) startVelocityLoop(parent context.Context) func() {
	if !a.velocityEnabled() {
		return func() {}
	}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		timer := time.NewTicker(50 * time.Millisecond)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				if ctx.Err() != nil {
					return
				}
				if _, err := a.manualReadinessTick(); err != nil {
					a.log.Error("neutral manual source", "err", err)
				}
				if err := a.authoritySync(); err != nil {
					a.log.Error("manual authority sync", "err", err)
				}
				if err := a.velocityTick(); err != nil {
					a.log.Error("nominal velocity tick", "err", err)
				}
			}
		}
	}()
	return func() {
		cancel()
		<-done
		v := &a.velocity
		v.mu.Lock()
		if a.cfg.Control == ControlManualV2 {
			if err := a.endManualAuthority(); err != nil {
				a.log.Error("manual authority shutdown", "err", err)
			}
			a.mu.Lock()
			a.manual.received = time.Time{}
			a.manual.sent = time.Time{}
			a.mu.Unlock()
		}
		if v.active {
			v.fault = true
		}
		v.active = false
		v.terminal = true
		v.mu.Unlock()
	}
}

// Explicit, confirmed SetMode(HOLD) prepares the profile after an RC takeover.
// Never automatically selects a mode in response to a velocity sample.
func (a *Adapter) nominalHoldMode() error {
	a.mu.Lock()
	now := a.now()
	op, rc := a.operatingMode(now)
	valid := !a.v.lastHB.IsZero() && !now.Before(a.v.lastHB) && now.Sub(a.v.lastHB) <= 1500*time.Millisecond && rc.Present && !rc.Stale && op == urpv1.OperatingMode_OPERATING_MODE_MISSION && (a.v.mode == "MANUAL" || a.v.mode == "HOLD") && (a.v.systemStatus == common.MAV_STATE_ACTIVE || a.v.systemStatus == common.MAV_STATE_STANDBY)
	a.mu.Unlock()
	if !valid {
		return errors.New("select HOLD only from healthy MANUAL/HOLD with fresh RC Mission selection")
	}
	a.interruptVelocity()
	if a.stopVelocity() {
		if err := a.velocityTick(); err != nil {
			return err
		}
	}
	return a.setMode(px4SubLoiter, "HOLD")
}
