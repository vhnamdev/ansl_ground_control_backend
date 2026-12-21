package mavlink

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/urp"
	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
	"github.com/google/uuid"
)

const authorityPayloadType = 32768
const authoritySyncMaxAge = 500 * time.Millisecond

type manualAuthority struct {
	key                 [32]byte
	loaded              bool
	nonce               [16]byte
	sent, received      time.Time
	epoch, receiverUS   uint64
	leaseID, operatorID string
	leaseUntil          time.Time
	readinessInput      [16]byte
	readinessSequence   uint64
	preparingMode       bool
	internalLease       bool // set by a robot-side reverse (reverse.go)
}

// All sync fields are guarded by a.mu; session fields by velocity.mu.
func (a *Adapter) loadManualKey() error {
	if a.cfg.Control != ControlManualV2 {
		return nil
	}
	f, err := os.Open(a.cfg.ManualKeyFile)
	if err != nil {
		return fmt.Errorf("manual authority key: %w", err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() != 32 {
		return errors.New("manual authority key must be a private regular 32-byte file (0600)")
	}
	b := make([]byte, 32)
	_, err = io.ReadFull(f, b)
	if err != nil {
		return errors.New("cannot read manual authority key")
	}
	a.mu.Lock()
	copy(a.manual.key[:], b[:32])
	a.manual.loaded = true
	a.mu.Unlock()
	return nil
}

func authoritySign(p []byte, key [32]byte) {
	h := hmac.New(sha256.New, key[:])
	h.Write(p[:len(p)-32])
	copy(p[len(p)-32:], h.Sum(nil))
}
func authorityValid(p []byte, key [32]byte) bool {
	if len(p) < 37 || string(p[:4]) != "AMA1" {
		return false
	}
	h := hmac.New(sha256.New, key[:])
	h.Write(p[:len(p)-32])
	return hmac.Equal(p[len(p)-32:], h.Sum(nil))
}
func authorityTunnel(target uint8, p []byte) *common.MessageTunnel {
	m := &common.MessageTunnel{TargetSystem: target, TargetComponent: componentAutopilot, PayloadType: authorityPayloadType, PayloadLength: uint8(len(p))}
	copy(m.Payload[:], p)
	return m
}

func (a *Adapter) authoritySync() error {
	if a.cfg.Control != ControlManualV2 {
		return nil
	}
	a.mu.Lock()
	now := a.now()
	if !a.manual.loaded || a.v.sysID == 0 || (!a.manual.sent.IsZero() && now.Sub(a.manual.sent) < 100*time.Millisecond) {
		a.mu.Unlock()
		return nil
	}
	p := make([]byte, 53)
	copy(p, "AMA1")
	p[4] = 1
	if _, err := rand.Read(a.manual.nonce[:]); err != nil {
		a.manual.received = time.Time{}
		a.mu.Unlock()
		return err
	}
	copy(p[5:21], a.manual.nonce[:])
	authoritySign(p, a.manual.key)
	a.manual.sent = now
	target := a.v.sysID
	a.mu.Unlock()
	return a.send(authorityTunnel(target, p))
}

// Handle has already checked the autopilot system/component. A nonce makes old
// sync responses unusable after Edge restart or a later request.
func (a *Adapter) onAuthorityReply(m *common.MessageTunnel, now time.Time) {
	s := &a.manual
	if !s.loaded || m.TargetSystem != outSystemID || m.TargetComponent != outComponentID || m.PayloadType != authorityPayloadType || m.PayloadLength != 69 {
		return
	}
	p := m.Payload[:69]
	if p[4] != 2 || !authorityValid(p, s.key) || !hmac.Equal(p[5:21], s.nonce[:]) || s.sent.IsZero() || now.Before(s.sent) || now.Sub(s.sent) > 50*time.Millisecond {
		return
	}
	epoch := binary.LittleEndian.Uint64(p[21:29])
	clock := binary.LittleEndian.Uint64(p[29:37])
	if epoch == 0 || clock == 0 {
		s.received = time.Time{}
		return
	}
	// Retire a changed epoch locally before accepting further samples. The browser
	// must supply its captured epoch; sync never rebuilds a BEGIN.
	s.epoch, s.receiverUS, s.received = epoch, clock, now
	s.sent = time.Time{}
}

// Caller holds a.mu. The received clock is a lower bound on receiver time at
// receipt; adding elapsed local time expires early by the reply transit delay.
func (a *Adapter) authorityEpoch(now time.Time) uint64 {
	s := &a.manual
	if !s.loaded || s.received.IsZero() || now.Before(s.received) || now.Sub(s.received) > authoritySyncMaxAge {
		return 0
	}
	return s.epoch
}

func (a *Adapter) ApplyAuthorizedSetpoint(env *urpv1.CommandEnvelope, until time.Time) error {
	if a.cfg.Control != ControlManualV2 {
		return a.ApplyTimedSetpoint(env.GetVelocity(), until)
	}
	sp := env.GetVelocity()
	if err := urp.CheckManualInput(sp); err != nil {
		return err
	}
	if bad, msg := checkNominalSetpoint(sp, a.velocityCapability()); bad {
		return errors.New(msg)
	}
	lease, err := uuid.Parse(env.GetLeaseId())
	if err != nil || lease == uuid.Nil || lease.String() != env.GetLeaseId() {
		return errors.New("manual authority requires UUID lease")
	}
	input, err := uuid.Parse(sp.GetInputSessionId())
	if err != nil {
		return errors.New("manual authority requires UUID input")
	}
	if env.GetOperatorId() == "" || env.GetRobotId() != a.cfg.RobotID || env.GetSequence() == 0 {
		return errors.New("missing validated command identity")
	}
	v := &a.velocity
	v.mu.Lock()
	defer v.mu.Unlock()
	a.mu.Lock()
	now := a.now()
	epoch := a.authorityEpoch(now)
	ready := a.velocityReady(now)
	key, clock, received := a.manual.key, a.manual.receiverUS, a.manual.received
	a.mu.Unlock()
	if epoch == 0 || epoch != sp.GetAuthorityEpoch() || !ready || until.IsZero() || !until.After(now) || v.fault || v.suspended {
		return errors.New("manual authority/receiver epoch unavailable; Enable again after checking state")
	}
	if until.After(now.Add(velocityTTL)) {
		until = now.Add(velocityTTL)
	}
	if sp.GetInputBegin() {
		if v.active || (v.authorityInput == input && v.authorityEpoch == epoch) {
			return errors.New("input BEGIN already used")
		}
		v.id++
		if v.id == 0 {
			v.id = 1
		}
		v.authorityInput, v.authorityLease, v.authorityEpoch = input, lease, epoch
		v.authoritySequence = 0
	} else if !v.active || v.terminal || v.authorityInput != input || v.authorityLease != lease || v.authorityEpoch != epoch || !now.Before(v.until) {
		return errors.New("manual session interrupted; Enable again")
	}
	if env.GetSequence() <= v.authoritySequence {
		return errors.New("reordered manual authority sample")
	}
	// Bound the deadline in receiver time without resetting lifetime on delivery.
	remaining := until.Sub(received) - 2*time.Millisecond
	if remaining <= 0 || remaining > time.Second {
		return errors.New("invalid receiver clock binding")
	}
	expires := clock + uint64(remaining/time.Microsecond)
	if expires < clock {
		return errors.New("receiver deadline overflow")
	}
	flags, fsm := uint8(11), uint8(2)
	kind := byte(4)
	if sp.GetInputBegin() {
		kind = 3
	}
	if sp.GetInputEnd() {
		kind = 5
		flags, fsm = 17, 6
	}
	requested := sp.GetLinearMps().GetX()
	x := a.manualFrameSpeed(requested, now)
	frame, err := a.nominalFrame(v.seq, x, sp.GetAngularRadps().GetZ(), 0, fsm, flags, v.id, now)
	if err != nil {
		return err
	}
	p := make([]byte, 119)
	copy(p, "AMA1")
	p[4] = kind
	binary.LittleEndian.PutUint64(p[5:13], epoch)
	binary.LittleEndian.PutUint64(p[13:21], env.GetSequence())
	binary.LittleEndian.PutUint64(p[21:29], expires)
	copy(p[29:45], lease[:])
	copy(p[45:61], input[:])
	binary.LittleEndian.PutUint16(p[61:63], v.id)
	for i := 0; i < 24; i++ {
		p[63+i] = byte(frame.Data[i])
	}
	authoritySign(p, key)
	a.mu.Lock()
	target := a.v.sysID
	a.mu.Unlock()
	if err := a.sendAuthority(authorityTunnel(target, p)); err != nil {
		v.active = false
		v.terminal = true
		v.fault = true
		return err
	}
	a.manualFrameSent(requested, x, a.now())
	v.seq++
	v.authoritySequence = env.GetSequence()
	v.active = !sp.GetInputEnd()
	v.terminal = sp.GetInputEnd()
	v.used = true
	v.sampled = now
	v.until = until
	return nil
}

func (a *Adapter) sendAuthority(m *common.MessageTunnel) error {
	if a.velocity.commandWrite != nil {
		return a.velocity.commandWrite(m)
	}
	return a.send(m)
}

// Caller holds velocity.mu. END can only reduce authority and does not need
// fresh RC/mode evidence; firmware still verifies the same epoch and identity.
func (a *Adapter) endManualAuthority() error {
	v := &a.velocity
	if !v.active {
		return nil
	}
	a.mu.Lock()
	key, target := a.manual.key, a.v.sysID
	a.mu.Unlock()
	p := make([]byte, 119)
	copy(p, "AMA1")
	p[4] = 5
	binary.LittleEndian.PutUint64(p[5:13], v.authorityEpoch)
	binary.LittleEndian.PutUint64(p[13:21], v.authoritySequence+1)
	copy(p[29:45], v.authorityLease[:])
	copy(p[45:61], v.authorityInput[:])
	binary.LittleEndian.PutUint16(p[61:63], v.id)
	frame, err := a.nominalFrame(v.seq, 0, 0, 0, 6, 17, v.id, a.now())
	if err != nil {
		return err
	}
	for i := 0; i < 24; i++ {
		p[63+i] = byte(frame.Data[i])
	}
	v.seq++
	authoritySign(p, key)
	v.active = false
	v.terminal = true
	err = a.sendAuthority(authorityTunnel(target, p))
	if err == nil {
		a.manualFrameSent(0, 0, a.now())
	}
	return err
}

func (a *Adapter) manualAuthorityTick() error {
	v := &a.velocity
	v.mu.Lock()
	defer v.mu.Unlock()
	a.mu.Lock()
	now := a.now()
	ready := a.velocityReady(now)
	epoch := a.authorityEpoch(now)
	if !a.v.armed && !a.v.lastHB.IsZero() && now.Sub(a.v.lastHB) < 1500*time.Millisecond {
		v.fault = false
		v.used = false
		v.suspended = false
	}
	a.mu.Unlock()
	if v.active && (v.terminal || !ready || epoch != v.authorityEpoch || !now.Before(v.until)) {
		return a.endManualAuthority()
	}
	return nil
}

func (a *Adapter) SetManualLease(leaseID, operatorID string, until time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if leaseID == "" && a.manual.internalLease {
		return // robot-side reverse keeps its own neutral-source lease while no web lease exists
	}
	a.manual.leaseID, a.manual.operatorID, a.manual.leaseUntil = leaseID, operatorID, until
}

// Neutral source availability feeds normal PX4 arming checks, never the drive
// provider. It may follow a receiver epoch change; drive BEGIN never does.
func (a *Adapter) manualReadinessTick() (bool, error) {
	if a.cfg.Control != ControlManualV2 {
		return false, nil
	}
	a.mu.Lock()
	now := a.now()
	s := &a.manual
	op, rc := a.operatingMode(now)
	epoch := a.authorityEpoch(now)
	if epoch == 0 || (!s.preparingMode && op != urpv1.OperatingMode_OPERATING_MODE_MANUAL) ||
		s.operatorID == "" || !now.Before(s.leaseUntil) ||
		urp.CheckManualAuthority(urpv1.OperatingMode_OPERATING_MODE_MANUAL, rc, 0) != nil ||
		a.v.lastHB.IsZero() || now.Before(a.v.lastHB) || now.Sub(a.v.lastHB) > 1500*time.Millisecond ||
		(a.v.systemStatus != common.MAV_STATE_STANDBY && a.v.systemStatus != common.MAV_STATE_ACTIVE) {
		a.mu.Unlock()
		return false, nil
	}
	lease, err := uuid.Parse(s.leaseID)
	if err != nil || lease == uuid.Nil {
		a.mu.Unlock()
		return false, errors.New("neutral source requires verified UUID lease")
	}
	if s.readinessInput == [16]byte{} {
		if _, err := rand.Read(s.readinessInput[:]); err != nil {
			a.mu.Unlock()
			return false, err
		}
	}
	until := now.Add(velocityTTL)
	if s.leaseUntil.Before(until) {
		until = s.leaseUntil
	}
	remaining := until.Sub(s.received) - 2*time.Millisecond
	if remaining <= 0 || remaining > time.Second {
		a.mu.Unlock()
		return false, errors.New("neutral source clock unavailable")
	}
	expires := s.receiverUS + uint64(remaining/time.Microsecond)
	if expires < s.receiverUS {
		a.mu.Unlock()
		return false, errors.New("neutral source deadline overflow")
	}
	s.readinessSequence++
	if s.readinessSequence == 0 {
		a.mu.Unlock()
		return false, errors.New("neutral source sequence exhausted")
	}
	p := make([]byte, 119)
	copy(p, "AMA1")
	p[4] = 6
	binary.LittleEndian.PutUint64(p[5:13], epoch)
	binary.LittleEndian.PutUint64(p[13:21], s.readinessSequence)
	binary.LittleEndian.PutUint64(p[21:29], expires)
	copy(p[29:45], lease[:])
	copy(p[45:61], s.readinessInput[:])
	binary.LittleEndian.PutUint16(p[61:63], 1)
	frame, err := a.nominalFrame(byte(s.readinessSequence), 0, 0, 0, 2, 11, 1, now)
	if err != nil {
		a.mu.Unlock()
		return false, err
	}
	for i := 0; i < 24; i++ {
		p[63+i] = byte(frame.Data[i])
	}
	authoritySign(p, s.key)
	target := a.v.sysID
	a.mu.Unlock()
	return true, a.sendAuthority(authorityTunnel(target, p))
}
