// Mission control on PX4: upload with read-back, start/pause/resume/abort,
// operating modes and the RC manual takeover.

package mavlink

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
	"github.com/bluenviron/gomavlib/v3/pkg/message"
	"google.golang.org/protobuf/proto"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/ansl/ground-control/backend/internal/urp"
)

// PX4-native missions. Gated: only with
// Config.Control = ControlMission (ORGCS_EDGE_MAVLINK_CONTROL=mission) is
// anything but the companion heartbeat ever written. Even then: no arming,
// no velocity, no parameter writes; the only mode changes are AUTO.MISSION
// (start/resume) and AUTO.LOITER (pause/abort/hold), and never while the RC
// pilot drives. See docs/safety/HAZARD_ANALYSIS.md (8b).

// ControlMode selects what the adapter may command.
type ControlMode int

const (
	// ControlOff (default): telemetry only.
	ControlOff ControlMode = iota
	// ControlMission: upload and run PX4 missions.
	ControlMission
	ControlMissionV2Velocity
	ControlManualV2
)

// ParseControlMode reads ORGCS_EDGE_MAVLINK_CONTROL ("", "off", "mission").
func ParseControlMode(s string) (ControlMode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "off":
		return ControlOff, nil
	case "mission":
		return ControlMission, nil
	case "manual-v2":
		return ControlManualV2, nil
	case "mission-v2-velocity":
		return ControlMissionV2Velocity, nil
	}
	return ControlOff, fmt.Errorf("mavlink control %q: want off, mission, mission-v2-velocity or manual-v2", s)
}

func (c ControlMode) String() string {
	if c == ControlManualV2 {
		return "manual-v2"
	}
	if c == ControlMissionV2Velocity {
		return "mission-v2-velocity"
	}
	if c == ControlMission {
		return "mission"
	}
	return "off"
}

const (
	maxMissionItems = 200
	itemTimeout     = 1500 * time.Millisecond
	uploadTimeout   = 10 * time.Second
	modeTimeout     = 2 * time.Second
	// PX4 AUTO sub-modes (main mode 4).
	px4MainAuto   = 4
	px4SubLoiter  = 3
	px4SubMission = 4
)

// missionState is the stored mission. Guarded by Adapter.mu.
type missionState struct {
	m        *urpv1.Mission
	uploadID string
	sum      string
	// toItem maps a MAVLink seq to the URP item index (-1: speed item).
	toItem  []int
	lastNav int // seq of the last navigation item
	current uint16
	run     urpv1.MissionRunState
}

// missionCaps declares the mission commands; SET_OPERATING_MODE only when
// the web may choose the mode (not when the RC selector does).
func missionCaps(base *urpv1.CapabilitySet, rcSelects bool) *urpv1.CapabilitySet {
	c := proto.Clone(base).(*urpv1.CapabilitySet)
	kinds := []urpv1.CommandKind{
		urpv1.CommandKind_COMMAND_KIND_MISSION_START, urpv1.CommandKind_COMMAND_KIND_MISSION_PAUSE,
		urpv1.CommandKind_COMMAND_KIND_MISSION_RESUME, urpv1.CommandKind_COMMAND_KIND_MISSION_ABORT,
		urpv1.CommandKind_COMMAND_KIND_HOLD, urpv1.CommandKind_COMMAND_KIND_SET_PARAMETER,
		urpv1.CommandKind_COMMAND_KIND_COMPASS_CALIBRATION,
	}
	if !rcSelects {
		kinds = append(kinds, urpv1.CommandKind_COMMAND_KIND_SET_OPERATING_MODE)
	}
	for _, k := range kinds {
		c.Controls = append(c.Controls, &urpv1.ControlCapability{Kind: k})
	}
	c.Missions = &urpv1.MissionCapability{Supported: true, MaxItems: maxMissionItems,
		ItemKinds: []urpv1.MissionItemKind{urpv1.MissionItemKind_MISSION_ITEM_KIND_WAYPOINT, urpv1.MissionItemKind_MISSION_ITEM_KIND_RETURN_HOME}}
	return c
}

// toMAV converts a URP mission to PX4 mission items. Speeds become
// DO_CHANGE_SPEED items in front of the leg they apply to.
func toMAV(m *urpv1.Mission, sys uint8) ([]common.MessageMissionItemInt, []int, error) {
	var out []common.MessageMissionItemInt
	var toItem []int
	add := func(it common.MessageMissionItemInt, idx int) {
		it.TargetSystem, it.TargetComponent = sys, componentAutopilot
		it.Seq = uint16(len(out))
		it.Autocontinue, it.MissionType = 1, common.MAV_MISSION_TYPE_MISSION
		out = append(out, it)
		toItem = append(toItem, idx)
	}
	speed := func(v float64) common.MessageMissionItemInt {
		return common.MessageMissionItemInt{Frame: common.MAV_FRAME_MISSION, Command: common.MAV_CMD_DO_CHANGE_SPEED,
			Param1: 1 /* ground speed */, Param2: float32(v), Param3: -1}
	}
	if s := m.GetDefaults().GetSpeedMps(); s > 0 {
		add(speed(s), -1)
	}
	for i, it := range m.GetItems() {
		if it.GetSpeedMps() > 0 {
			add(speed(it.GetSpeedMps()), -1)
		}
		switch it.GetKind() {
		case urpv1.MissionItemKind_MISSION_ITEM_KIND_WAYPOINT:
			acc := it.GetAcceptanceRadiusM()
			if acc <= 0 {
				acc = m.GetDefaults().GetAcceptanceRadiusM()
			}
			p := it.GetPosition()
			if p == nil || math.IsNaN(p.GetLatitudeDeg()) || math.IsNaN(p.GetLongitudeDeg()) {
				return nil, nil, fmt.Errorf("item %d: waypoint without position", i)
			}
			z := float32(0)
			if m.GetVehicleType() == urpv1.VehicleType_VEHICLE_TYPE_UAV {
				z = float32(p.GetAltitudeM())
			}
			add(common.MessageMissionItemInt{Frame: common.MAV_FRAME_GLOBAL_RELATIVE_ALT_INT, Command: common.MAV_CMD_NAV_WAYPOINT,
				Param1: float32(it.GetHoldS()), Param2: float32(acc), Param4: float32(math.NaN()),
				X: int32(math.Round(p.GetLatitudeDeg() * 1e7)), Y: int32(math.Round(p.GetLongitudeDeg() * 1e7)), Z: z}, i)
		case urpv1.MissionItemKind_MISSION_ITEM_KIND_RETURN_HOME:
			add(common.MessageMissionItemInt{Frame: common.MAV_FRAME_MISSION, Command: common.MAV_CMD_NAV_RETURN_TO_LAUNCH}, i)
		default:
			return nil, nil, fmt.Errorf("item %d: %s is not supported by the PX4 adapter", i, it.GetKind())
		}
	}
	if len(out) == 0 {
		return nil, nil, errors.New("mission has no items")
	}
	if len(out) > maxMissionItems {
		return nil, nil, fmt.Errorf("mission needs %d PX4 items (max %d)", len(out), maxMissionItems)
	}
	out[0].Current = 1
	return out, toItem, nil
}

// sameItem: what PX4 returned is what was sent (positions exactly, float
// params within float32 noise; NaN = "unchanged" matches NaN).
func sameItem(a, b common.MessageMissionItemInt) bool {
	feq := func(x, y float32) bool {
		if math.IsNaN(float64(x)) || math.IsNaN(float64(y)) {
			return math.IsNaN(float64(x)) == math.IsNaN(float64(y))
		}
		return math.Abs(float64(x-y)) < 1e-3
	}
	return a.Command == b.Command && a.X == b.X && a.Y == b.Y &&
		feq(a.Param1, b.Param1) && feq(a.Param2, b.Param2) && feq(a.Z, b.Z)
}

// --- link transactions ---------------------------------------------------

// send writes one message to the autopilot. Errors when no link is open.
func (a *Adapter) send(msg message.Message) error {
	a.mu.Lock()
	n := a.node
	a.mu.Unlock()
	if n == nil {
		return errors.New("no MAVLink link open")
	}
	return n.WriteMessageAll(msg)
}

func (a *Adapter) drain() {
	for {
		select {
		case <-a.inbox:
		default:
			return
		}
	}
}

// await returns the next reply accepted by match, or an error at timeout.
func (a *Adapter) await(d time.Duration, what string, match func(message.Message) bool) (message.Message, error) {
	return a.awaitContext(context.Background(), d, what, match)
}
func (a *Adapter) awaitContext(ctx context.Context, d time.Duration, what string, match func(message.Message) bool) (message.Message, error) {
	t := time.NewTimer(d)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case m := <-a.inbox:
			if match(m) {
				return m, nil
			}
		case <-t.C:
			return nil, fmt.Errorf("autopilot did not answer (%s) within %s", what, d)
		}
	}
}

func (a *Adapter) target() uint8 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.v.sysID
}

// StoreMission uploads the mission with the MAVLink mission protocol, reads
// it back and returns the URP checksum, only if PX4 holds exactly what was
// sent. Any failure leaves no stored checksum (a later start is refused).
func (a *Adapter) StoreMission(m *urpv1.Mission, uploadID string) (string, error) {
	return a.storeMission(context.Background(), m, uploadID, false)
}

// StoreOnboardMission replaces the rolling task mission without clearing PX4's active list.
// Only the local nav bridge uses this; operator uploads retain the armed-AUTO guard.
func (a *Adapter) StoreOnboardMission(ctx context.Context, m *urpv1.Mission, uploadID string) (string, error) {
	return a.storeMission(ctx, m, uploadID, true)
}

func (a *Adapter) storeMission(ctx context.Context, m *urpv1.Mission, uploadID string, rolling bool) (string, error) {
	if !a.missionEnabled() {
		return "", ErrReadOnly
	}
	a.txMu.Lock()
	defer a.txMu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	a.mu.Lock()
	// Only AUTO (mission) runs the stored mission; HOLD/LOITER does not.
	if !rolling && a.v.armed && a.v.mode == "AUTO" {
		mode := a.v.mode
		a.mu.Unlock()
		// PX4 would run (or switch to) the new mission at once.
		return "", fmt.Errorf("the vehicle is driving itself (PX4 %s, armed): switch the RC to manual or disarm before uploading", mode)
	}
	a.mis = nil // whatever happens next, the old mission is no longer known to be on PX4
	a.mu.Unlock()
	send := func(msg message.Message) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return a.send(msg)
	}
	sys := a.target()
	if sys == 0 {
		return "", errors.New("autopilot not connected")
	}
	items, toItem, err := toMAV(m, sys)
	if err != nil {
		return "", err
	}
	deadline := time.Now().Add(uploadTimeout)
	wait := func() time.Duration { return min(itemTimeout, max(time.Until(deadline), 0)) }
	ackOK := func(msg message.Message) (bool, error) {
		ack, ok := msg.(*common.MessageMissionAck)
		if !ok {
			return false, nil
		}
		if ack.Type != common.MAV_MISSION_ACCEPTED {
			return true, fmt.Errorf("autopilot refused the mission: %s", ack.Type)
		}
		return true, nil
	}
	a.drain()

	if !rolling {
		// 1. clear
		if err := send(&common.MessageMissionClearAll{TargetSystem: sys, TargetComponent: componentAutopilot, MissionType: common.MAV_MISSION_TYPE_MISSION}); err != nil {
			return "", err
		}
		if msg, err := a.awaitContext(ctx, wait(), "MISSION_CLEAR_ALL", func(x message.Message) bool { _, ok := x.(*common.MessageMissionAck); return ok }); err != nil {
			return "", err
		} else if _, err := ackOK(msg); err != nil {
			return "", err
		}
	}
	// 2. upload
	if err := send(&common.MessageMissionCount{TargetSystem: sys, TargetComponent: componentAutopilot, Count: uint16(len(items)),
		MissionType: common.MAV_MISSION_TYPE_MISSION}); err != nil {
		return "", err
	}
	for {
		msg, err := a.awaitContext(ctx, wait(), "MISSION_REQUEST_INT", func(x message.Message) bool {
			switch x.(type) {
			case *common.MessageMissionRequestInt, *common.MessageMissionRequest, *common.MessageMissionAck:
				return true
			}
			return false
		})
		if err != nil {
			return "", err
		}
		if done, err := ackOK(msg); done {
			if err != nil {
				return "", err
			}
			break
		}
		var seq uint16
		switch r := msg.(type) {
		case *common.MessageMissionRequestInt:
			seq = r.Seq
		case *common.MessageMissionRequest:
			seq = r.Seq
		}
		if int(seq) >= len(items) {
			return "", fmt.Errorf("autopilot requested item %d of %d", seq, len(items))
		}
		it := items[seq]
		if err := send(&it); err != nil {
			return "", err
		}
	}
	// 3. read back and compare
	if err := send(&common.MessageMissionRequestList{TargetSystem: sys, TargetComponent: componentAutopilot, MissionType: common.MAV_MISSION_TYPE_MISSION}); err != nil {
		return "", err
	}
	msg, err := a.awaitContext(ctx, wait(), "MISSION_COUNT", func(x message.Message) bool { _, ok := x.(*common.MessageMissionCount); return ok })
	if err != nil {
		return "", err
	}
	if n := int(msg.(*common.MessageMissionCount).Count); n != len(items) {
		return "", fmt.Errorf("read-back: autopilot holds %d items, sent %d", n, len(items))
	}
	for i := range items {
		if err := send(&common.MessageMissionRequestInt{TargetSystem: sys, TargetComponent: componentAutopilot, Seq: uint16(i),
			MissionType: common.MAV_MISSION_TYPE_MISSION}); err != nil {
			return "", err
		}
		msg, err := a.awaitContext(ctx, wait(), "read-back item", func(x message.Message) bool {
			it, ok := x.(*common.MessageMissionItemInt)
			return ok && int(it.Seq) == i
		})
		if err != nil {
			return "", err
		}
		if !sameItem(*msg.(*common.MessageMissionItemInt), items[i]) {
			return "", fmt.Errorf("read-back: item %d differs from what was sent", i)
		}
	}
	_ = send(&common.MessageMissionAck{TargetSystem: sys, TargetComponent: componentAutopilot, Type: common.MAV_MISSION_ACCEPTED,
		MissionType: common.MAV_MISSION_TYPE_MISSION})

	if err := ctx.Err(); err != nil {
		return "", err
	}
	// PX4 holds exactly the representation of m: its checksum is m's.
	sum := urp.MissionChecksum(m)
	lastNav := 0
	for seq, idx := range toItem {
		if idx >= 0 {
			lastNav = seq
		}
	}
	a.mu.Lock()
	a.mis = &missionState{m: proto.Clone(m).(*urpv1.Mission), uploadID: uploadID, sum: sum, toItem: toItem, lastNav: lastNav,
		run: urpv1.MissionRunState_MISSION_RUN_STATE_IDLE}
	a.mu.Unlock()
	a.log.Info("mission stored on autopilot", "mission_id", m.GetMissionId(), "version", m.GetVersion(), "px4_items", len(items))
	return sum, nil
}

// command sends COMMAND_LONG and waits for its COMMAND_ACK.
func (a *Adapter) command(cmd common.MAV_CMD, p1, p2, p3 float32) error {
	return a.commandWithWriter(context.Background(), cmd, p1, p2, p3, a.send)
}

func (a *Adapter) commandWithWriter(ctx context.Context, cmd common.MAV_CMD, p1, p2, p3 float32, write func(message.Message) error) error {
	a.txMu.Lock()
	defer a.txMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	sys := a.target()
	if sys == 0 {
		return errors.New("autopilot not connected")
	}
	a.drain()
	if err := write(&common.MessageCommandLong{TargetSystem: sys, TargetComponent: componentAutopilot, Command: cmd,
		Param1: p1, Param2: p2, Param3: p3}); err != nil {
		return err
	}
	msg, err := a.awaitContext(ctx, itemTimeout, cmd.String(), func(x message.Message) bool {
		ack, ok := x.(*common.MessageCommandAck)
		return ok && ack.Command == cmd
	})
	if err != nil {
		return err
	}
	if r := msg.(*common.MessageCommandAck).Result; r != common.MAV_RESULT_ACCEPTED {
		return fmt.Errorf("autopilot refused %s: %s", cmd, r)
	}
	return nil
}

// setMode switches PX4 to AUTO.<sub> and waits until HEARTBEAT shows want.
func (a *Adapter) setMode(sub uint32, want string) error {
	return a.setPX4Mode(px4MainAuto, sub, want)
}

// setPX4Mode switches PX4 to main/sub custom mode and waits for want.
func (a *Adapter) setPX4Mode(main, sub uint32, want string) error {
	return a.setPX4ModeWithWriter(context.Background(), main, sub, want, a.send)
}

func (a *Adapter) setPX4ModeWithWriter(ctx context.Context, main, sub uint32, want string, write func(message.Message) error) error {
	if err := a.commandWithWriter(ctx, common.MAV_CMD_DO_SET_MODE, float32(common.MAV_MODE_FLAG_CUSTOM_MODE_ENABLED), float32(main), float32(sub), write); err != nil {
		return err
	}
	for end := time.Now().Add(modeTimeout); time.Now().Before(end); {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		a.mu.Lock()
		mode := a.v.mode
		a.mu.Unlock()
		if mode == want {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return fmt.Errorf("autopilot did not enter %s within %s", want, modeTimeout)
}

// Execute implements adapter.Adapter. ControlOff refuses everything.
func (a *Adapter) Execute(ctx context.Context, env *urpv1.CommandEnvelope) adapter.Result {
	epoch := a.velocity.stopEpoch.Load()
	pendingStop := false
	if env.GetStopMotion() != nil || env.GetHold() != nil || env.GetMissionPause() != nil || env.GetMissionAbort() != nil {
		pendingStop, epoch = a.interruptVelocityEpoch()
		if a.velocityEnabled() || pendingStop {
			go a.nominalStopMode(epoch)
		}
	}
	if !a.missionEnabled() {
		return adapter.Rejected(urpv1.RejectReason_REJECT_REASON_NOT_SUPPORTED, ErrReadOnly.Error())
	}
	pre := func(msg string) adapter.Result {
		return adapter.Rejected(urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED, msg)
	}
	failed := func(err error) adapter.Result {
		return adapter.Result{Status: urpv1.AckStatus_ACK_STATUS_FAILED, Message: err.Error()}
	}
	a.mu.Lock()
	op, _ := a.operatingMode(a.now())
	armed, mode, mis := a.v.armed, a.v.mode, a.mis
	a.mu.Unlock()
	manual := op == urpv1.OperatingMode_OPERATING_MODE_MANUAL

	switch c := env.GetCommand().(type) {
	case *urpv1.CommandEnvelope_Arm:
		return a.setManualArmed(ctx, env, true)
	case *urpv1.CommandEnvelope_Disarm:
		return a.setManualArmed(ctx, env, false)
	case *urpv1.CommandEnvelope_SetMode:
		if a.cfg.Control == ControlManualV2 {
			if err := a.prepareManualMode(ctx, c.SetMode.GetMode()); err != nil {
				return failed(err)
			}
			return adapter.Applied("PX4 mode observed; operating mode and input source remain separate")
		}
		if a.cfg.Control != ControlMissionV2Velocity || c.SetMode.GetMode() != "HOLD" {
			return pre("this profile only selects HOLD explicitly")
		}
		if err := a.nominalHoldMode(); err != nil {
			return failed(err)
		}
		return adapter.Applied("PX4 HOLD observed; nominal motion and stopping are separate")
	case *urpv1.CommandEnvelope_SetParameter:
		return a.setParameter(c.SetParameter)
	case *urpv1.CommandEnvelope_CompassCalibration:
		return a.compassCalibration(c.CompassCalibration.GetCancel())
	case *urpv1.CommandEnvelope_SetOperatingMode:
		if a.cfg.Control == ControlManualV2 {
			return a.selectWebOperatingMode(ctx, c.SetOperatingMode.GetMode())
		}
		if a.rcSelects() {
			return pre("the operating mode is selected with the RC switch")
		}
		switch m := c.SetOperatingMode.GetMode(); m {
		case urpv1.OperatingMode_OPERATING_MODE_MISSION:
			if manual {
				return pre("RC manual mode is active")
			}
			a.setSelected(m)
			return adapter.Applied("Mission mode")
		case urpv1.OperatingMode_OPERATING_MODE_IDLE, urpv1.OperatingMode_OPERATING_MODE_AI:
			// AI: the UGV's own AI stack drives, never a PX4 mission.
			ai := m == urpv1.OperatingMode_OPERATING_MODE_AI
			if ai && manual {
				return pre("RC manual mode is active")
			}
			a.setSelected(m)
			name := "IDLE"
			if ai {
				name = "AI"
			}
			if mode == "AUTO" && !manual { // a mission is driving: stop it
				if err := a.setMode(px4SubLoiter, "HOLD"); err != nil {
					return failed(err)
				}
				a.setRun(urpv1.MissionRunState_MISSION_RUN_STATE_PAUSED, "mission.paused", "paused: operating mode "+name)
			}
			if ai {
				return adapter.Applied("AI mode")
			}
			return adapter.Applied("Idle mode")
		}
		return adapter.Rejected(urpv1.RejectReason_REJECT_REASON_INVALID, "manual mode is selected on the RC")
	case *urpv1.CommandEnvelope_MissionStart, *urpv1.CommandEnvelope_MissionResume:
		start, isStart := c.(*urpv1.CommandEnvelope_MissionStart)
		switch {
		case manual && a.cfg.Control != ControlManualV2:
			return pre("RC manual mode is active")
		case mis == nil:
			return pre("no mission stored on the autopilot")
		case isStart && (start.MissionStart.GetChecksum() != mis.sum || start.MissionStart.GetMissionId() != mis.m.GetMissionId() ||
			start.MissionStart.GetVersion() != mis.m.GetVersion()):
			return pre("checksum does not match stored mission")
		case !armed:
			return pre("vehicle disarmed")
		case isStart && mis.run == urpv1.MissionRunState_MISSION_RUN_STATE_ACTIVE:
			return pre("mission already active")
		case !isStart && mis.run != urpv1.MissionRunState_MISSION_RUN_STATE_PAUSED:
			return pre("no paused mission")
		}
		ctx, cleanup, epoch, err := a.beginNativeMission(ctx, epoch)
		if err != nil {
			return failed(err)
		}
		defer cleanup()
		if a.cfg.Control == ControlMissionV2Velocity {
			// First-trial boundary: observed disarm after any nominal input.
			a.velocity.mu.Lock()
			used := a.velocity.used
			if !used {
				a.velocity.suspended = true
			}
			a.velocity.mu.Unlock()
			if used {
				return pre("disarm after teleop before preparing a native mission")
			}
		}
		stopOnExpiry := context.AfterFunc(ctx, func() { a.expireNativeMission(epoch) })
		defer stopOnExpiry()
		write := a.nativeMissionWriter(ctx, env, epoch)
		if err := a.setPX4ModeWithWriter(ctx, px4MainAuto, px4SubMission, "AUTO", write); err != nil {
			return failed(err)
		}
		if isStart {
			// From the first item (param1 = 0), even if PX4 kept an old index.
			if err := a.commandWithWriter(ctx, common.MAV_CMD_MISSION_START, 0, 0, 0, write); err != nil {
				return failed(err)
			}
			if err := a.checkNativeMission(ctx, env, epoch); err != nil {
				return failed(err)
			}
			a.setRun(urpv1.MissionRunState_MISSION_RUN_STATE_ACTIVE, "mission.started", "mission started")
			return adapter.Applied("mission started")
		}
		if err := a.checkNativeMission(ctx, env, epoch); err != nil {
			return failed(err)
		}
		a.setRun(urpv1.MissionRunState_MISSION_RUN_STATE_ACTIVE, "mission.resumed", "mission resumed")
		return adapter.Applied("mission resumed")
	case *urpv1.CommandEnvelope_MissionPause, *urpv1.CommandEnvelope_Hold, *urpv1.CommandEnvelope_StopMotion,
		*urpv1.CommandEnvelope_MissionAbort:
		if a.stopVelocity() {
			if err := a.velocityTick(); err != nil {
				return failed(err)
			}
			switch env.GetCommand().(type) {
			case *urpv1.CommandEnvelope_StopMotion, *urpv1.CommandEnvelope_Hold:
				return adapter.Accepted("nominal stop transmitted; physical stopping not confirmed")
			}
		}
		if manual || (mode != "AUTO" && mode != "HOLD") {
			if pendingStop && !manual {
				return adapter.Accepted("native transition cancelled; HOLD requested, stopping not confirmed")
			}
			// The RC pilot (or a non-autonomous mode) has the vehicle: never take it.
			return adapter.Applied("no autonomous motion to stop")
		}
		if err := a.setMode(px4SubLoiter, "HOLD"); err != nil {
			return failed(err)
		}
		if _, abort := c.(*urpv1.CommandEnvelope_MissionAbort); abort {
			a.setRun(urpv1.MissionRunState_MISSION_RUN_STATE_ABORTED, "mission.aborted", "mission aborted")
			return adapter.Applied("mission aborted")
		}
		a.setRun(urpv1.MissionRunState_MISSION_RUN_STATE_PAUSED, "mission.paused", "paused by operator")
		return adapter.Applied("holding")
	}
	return adapter.Rejected(urpv1.RejectReason_REJECT_REASON_NOT_SUPPORTED, "not supported by the PX4 adapter")
}

// Hold implements adapter.Adapter: with ControlMission an autonomous PX4
// is switched to AUTO.LOITER; the RC pilot is never overridden. Never blocks.
func (a *Adapter) Hold(reason string) {
	if a.missionEnabled() {
		pending, epoch := a.interruptVelocityEpoch()
		if a.velocityEnabled() || pending {
			go a.nominalStopMode(epoch)
			return
		}
	}
	a.holdControl(reason)
}
func (a *Adapter) holdControl(reason string) {
	if a.stopVelocity() {
		if err := a.velocityTick(); err != nil {
			a.log.Error("nominal hold write failed", "err", err)
		}
		return
	}
	a.mu.Lock()
	op, _ := a.operatingMode(a.now())
	auto := a.v.mode == "AUTO"
	if !a.missionEnabled() {
		if !a.holdLogged {
			a.holdLogged = true
			a.log.Warn("hold requested but adapter is read-only; vehicle NOT commanded", "reason", reason)
		}
		a.mu.Unlock()
		return
	}
	a.mu.Unlock()
	if !auto || op == urpv1.OperatingMode_OPERATING_MODE_MANUAL {
		return
	}
	go func() {
		if err := a.setMode(px4SubLoiter, "HOLD"); err != nil {
			a.log.Error("hold: could not switch autopilot to LOITER", "reason", reason, "err", err)
			return
		}
		a.setRun(urpv1.MissionRunState_MISSION_RUN_STATE_PAUSED, "mission.paused", "paused: "+reason)
	}()
}

func (a *Adapter) setSelected(m urpv1.OperatingMode) {
	a.mu.Lock()
	a.v.selected = m
	a.mu.Unlock()
}

// setRun records a mission run state change and emits its event.
func (a *Adapter) setRun(s urpv1.MissionRunState, code, msg string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.mis == nil || a.mis.run == s {
		return
	}
	a.mis.run = s
	a.emitMission(code, msg)
}

// emitMission queues a mission event. Callers hold a.mu.
func (a *Adapter) emitMission(code, msg string) {
	attrs := map[string]string{"mission_id": a.mis.m.GetMissionId(), "version": fmt.Sprint(a.mis.m.GetVersion()), "upload_id": a.mis.uploadID}
	select {
	case a.events <- adapter.Event{Severity: urpv1.Severity_SEVERITY_INFO, Category: urpv1.EventCategory_EVENT_CATEGORY_MISSION,
		Code: code, Message: msg, Attributes: attrs}:
	default:
		a.log.Warn("event dropped", "code", code)
	}
}

// onMissionProgress handles MISSION_CURRENT / MISSION_ITEM_REACHED.
// Callers hold a.mu.
func (a *Adapter) onMissionProgress(msg message.Message) {
	if a.mis == nil {
		return
	}
	switch m := msg.(type) {
	case *common.MessageMissionCurrent:
		a.mis.current = m.Seq
	case *common.MessageMissionItemReached:
		seq := int(m.Seq)
		if seq >= len(a.mis.toItem) || a.mis.toItem[seq] < 0 {
			return
		}
		a.emitMission("mission.item_reached", fmt.Sprintf("item %d reached", a.mis.toItem[seq]+1))
		if seq == a.mis.lastNav && a.mis.run == urpv1.MissionRunState_MISSION_RUN_STATE_ACTIVE {
			a.mis.run = urpv1.MissionRunState_MISSION_RUN_STATE_COMPLETED
			a.emitMission("mission.completed", "mission completed")
		}
	}
}

// progress is the URP view of the stored mission. Callers hold a.mu.
func (a *Adapter) progress() *urpv1.MissionProgress {
	if a.mis == nil {
		return &urpv1.MissionProgress{State: urpv1.MissionRunState_MISSION_RUN_STATE_IDLE}
	}
	idx := 0
	for seq := int(a.mis.current); seq >= 0 && seq < len(a.mis.toItem); seq++ {
		if a.mis.toItem[seq] >= 0 {
			idx = a.mis.toItem[seq]
			break
		}
	}
	return &urpv1.MissionProgress{MissionId: a.mis.m.GetMissionId(), Version: a.mis.m.GetVersion(), Checksum: a.mis.sum,
		State: a.mis.run, CurrentIndex: uint32(idx), TotalItems: uint32(len(a.mis.m.GetItems()))}
}

// px4MainManual is PX4 custom main mode MANUAL.
const px4MainManual = 1

// autonomousMode: PX4 modes in which the vehicle drives itself.
func autonomousMode(mode string) bool {
	switch mode {
	case "AUTO", "HOLD", "RTL", "LAND", "TAKEOFF", "OFFBOARD":
		return true
	}
	return strings.HasPrefix(mode, "AUTO")
}

// maybeRCTakeover: the RC mode selector says manual but PX4 still drives
// itself (PX4 does not read the selector channels on ugv-201). Hand PX4
// back to MANUAL so the person at the transmitter drives. Only with
// ControlMission; the read-only adapter never writes. Callers hold a.mu.
func (a *Adapter) maybeRCTakeover(now time.Time) {
	if a.cfg.Control == ControlManualV2 {
		return
	}
	v := &a.v
	manual := a.cfg.RCManual.Manual(v.rc)
	// React to the selector being flipped INTO manual (retrying for a few
	// seconds), never to a selector that already sat on manual: then the
	// pilot chose the PX4 mode with PX4's own switch and must not be fought.
	if manual && !v.rcWasManual && v.rcSeen {
		v.takeoverUntil = now.Add(3 * time.Second)
	}
	// The first frame after a (re)start is the existing selector position,
	// not a flip.
	v.rcWasManual, v.rcSeen = manual, true
	if !a.missionEnabled() || !manual || now.After(v.takeoverUntil) || !autonomousMode(v.mode) {
		return
	}
	if now.Sub(v.lastTakeover) < time.Second {
		return // at most one attempt per second
	}
	v.lastTakeover = now
	from := v.mode
	a.emit(urpv1.Severity_SEVERITY_WARNING, "rc.takeover", "RC selector set to manual: returning PX4 to MANUAL", map[string]string{"from": from})
	go func() {
		if err := a.setPX4Mode(px4MainManual, 0, "MANUAL"); err != nil {
			a.log.Error("RC takeover: could not switch PX4 to MANUAL", "from", from, "err", err)
			return
		}
		a.log.Warn("RC takeover: PX4 switched to MANUAL", "from", from)
		a.setRun(urpv1.MissionRunState_MISSION_RUN_STATE_PAUSED, "mission.paused", "paused: RC manual takeover")
	}()
}

// syncRunWithMode keeps the mission run state in step with PX4 when the
// mode changes outside our commands (RC selector, QGC). Callers hold a.mu.
func (a *Adapter) syncRunWithMode(prev string) {
	if a.mis == nil {
		return
	}
	v := &a.v
	switch {
	case v.mode == "AUTO" && v.armed && a.mis.run != urpv1.MissionRunState_MISSION_RUN_STATE_ACTIVE &&
		a.mis.run != urpv1.MissionRunState_MISSION_RUN_STATE_COMPLETED:
		a.mis.run = urpv1.MissionRunState_MISSION_RUN_STATE_ACTIVE
		a.emitMission("mission.started", "mission running (PX4 AUTO)")
	case prev == "AUTO" && v.mode != "AUTO" && a.mis.run == urpv1.MissionRunState_MISSION_RUN_STATE_ACTIVE:
		a.mis.run = urpv1.MissionRunState_MISSION_RUN_STATE_PAUSED
		a.emitMission("mission.paused", "paused: PX4 left AUTO ("+v.mode+")")
	}
}
