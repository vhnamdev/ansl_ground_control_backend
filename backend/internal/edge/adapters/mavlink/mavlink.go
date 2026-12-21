// Package mavlink is the PX4 adapter (Stage 8).
//
// Status: TELEMETRY ONLY by default (Config.Control = ControlOff). Every
// control path (setpoints, commands, missions, Hold) is refused. With
// ControlMission (ORGCS_EDGE_MAVLINK_CONTROL=mission, gated by
// docs/safety/HAZARD_ANALYSIS.md 8b) the adapter also uploads PX4 missions
// and switches between AUTO.MISSION and AUTO.LOITER (mission.go); it still
// never arms, streams setpoints or writes parameters.
//
// In ControlOff the only frame the adapter may ever transmit is a 1 Hz HEARTBEAT that
// declares it an onboard companion computer (MAV_TYPE_ONBOARD_CONTROLLER,
// MAV_AUTOPILOT_INVALID, component 191), and only on links that need it
// (HeartbeatAuto: the autopilot's USB port). PX4 starts its MAVLink instance
// on USB only after it receives MAVLink on that port; a silent listener
// receives nothing (verified on the Pixhawk 6X of UGV 201, 2026-11-20:
// 0 frames listening, ~375 frames/s once the heartbeat was sent).
//
// Never a GCS heartbeat: PX4 arms its data-link-loss failsafe (NAV_DLL_ACT)
// only after it has seen a GCS. An observer that crashed would otherwise
// trigger a failsafe it is not entitled to cause. No stream request, no
// command, no parameter or mission write.
//
// Mapping (MAVLink common dialect):
//
//	HEARTBEAT            -> ModeState (PX4 custom_mode), armed, link liveness
//	GLOBAL_POSITION_INT  -> position (MSL), ground velocity, heading
//	GPS_RAW_INT          -> position_valid (fix >= 3D), accuracy, satellites
//	ATTITUDE             -> attitude NED/FRD -> ENU/FLU (urp/frames.go)
//	BATTERY_STATUS, SYS_STATUS -> BatteryState
//	STATUSTEXT           -> RobotEvent
//
//	RC_CHANNELS          -> ModeState.rc, OperatingMode MANUAL (rcmode rule)
//	MISSION_CURRENT / MISSION_ITEM_REACHED -> MissionProgress, events
//
// ControlMissionV2Velocity is a separate opt-in for the custom UGV nominal
// Mission V2 receiver, upstream of unchanged CA/RC arbitration. It is not
// stock OFFBOARD and never flashes firmware. Only manual-v2 exposes normal,
// unforced ARM/DISARM; all PX4 checks remain. Stock OFFBOARD is not implemented.
package mavlink

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/bluenviron/gomavlib/v3"
	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
	"github.com/bluenviron/gomavlib/v3/pkg/message"
	"google.golang.org/protobuf/proto"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/ansl/ground-control/backend/internal/edge/rcmode"
	edgeversion "github.com/ansl/ground-control/backend/internal/edge/version"
	"github.com/ansl/ground-control/backend/internal/urp"
)

// ErrReadOnly is returned by every control path.
var ErrReadOnly = errors.New("mavlink adapter is telemetry-only: control is disabled until the Stage 8 safety gate")

const (
	// linkTimeout: no autopilot HEARTBEAT (1 Hz) for this long = link lost.
	linkTimeout = 3 * time.Second
	// positionTimeout: GLOBAL_POSITION_INT older than this is not current.
	positionTimeout = 2 * time.Second
	// componentAutopilot is MAV_COMP_ID_AUTOPILOT1.
	componentAutopilot = 1
	// stallTimeout: an open serial channel with no valid frame for this long
	// is closed and reopened (see runNode). PX4 sends HEARTBEAT at 1 Hz.
	stallTimeout = 8 * time.Second
	// reopenDelay between closing a stalled node and opening a new one.
	reopenDelay = time.Second
)

// Config describes the autopilot link.
type Config struct {
	// Cameras the robot publishes (ParseCameras); video never passes
	// through the adapter.
	Cameras     []*urpv1.CameraDescriptor
	RobotID     string
	DisplayName string
	VehicleType urpv1.VehicleType
	// Endpoint, see ParseEndpoint. E.g. "serial:///dev/ttyACM0" or "udp://:14550".
	Endpoint string
	// SystemID of the autopilot to follow; 0 = lock on the first autopilot
	// heartbeat seen (fine with one vehicle per link).
	SystemID uint8
	Log      *slog.Logger
	// Heartbeat decides whether the companion heartbeat is sent (see package
	// doc). HeartbeatAuto (zero value): only on a serial device that is the
	// autopilot's own USB port (ttyACM*, or a by-id name of a PX4 board).
	Heartbeat HeartbeatMode
	// Control: ControlOff (default, telemetry only) or ControlMission.
	Control ControlMode
	// Private per-candidate/robot HMAC key shared only with the firmware.
	ManualKeyFile string
	// ManualReverse permits reverse only with ControlManualV2 and matching firmware.
	ManualReverse bool
	// RCManual: RC channel rule that means "the person at the transmitter
	// drives" (ORGCS_EDGE_RC_MANUAL, e.g. "ch5<1300&&ch8>1700"). The zero
	// rule never reports MANUAL.
	RCManual rcmode.Rule
	// RCMission / RCAI: positions of the RC mode selector that mean Mission
	// and AI (ORGCS_EDGE_RC_MISSION / ORGCS_EDGE_RC_AI). When either is set,
	// the RC selects every mode and the web cannot (ugv-201, decision A).
	RCMission rcmode.Rule
	RCAI      rcmode.Rule
	// OnMessage, if set, sees every decoded frame before the adapter does
	// (recording for offline checks, see orgcs-edge probe). It runs on the
	// receive loop: keep it fast.
	OnMessage func(sysID, compID uint8, msg message.Message)
	// ExternalVisionSend lets the adapter transmit SLAM ODOMETRY, TIMESYNC replies and
	// (with ExternalVisionOrigin) SET_GPS_GLOBAL_ORIGIN (ev.go). Default false: never.
	ExternalVisionSend   bool
	NavAuto              bool // enabled only together with ExternalVisionSend
	ExternalVisionOrigin *adapter.ExternalVisionOrigin
}

// HeartbeatMode selects when the companion heartbeat is transmitted.
type HeartbeatMode int

const (
	HeartbeatAuto HeartbeatMode = iota
	HeartbeatOn
	HeartbeatOff
)

// ParseHeartbeatMode reads "auto" (or ""), "on", "off".
func ParseHeartbeatMode(s string) (HeartbeatMode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "auto":
		return HeartbeatAuto, nil
	case "on", "true", "1":
		return HeartbeatOn, nil
	case "off", "false", "0":
		return HeartbeatOff, nil
	}
	return 0, fmt.Errorf("mavlink heartbeat must be auto, on or off, got %q", s)
}

// heartbeatNeeded resolves HeartbeatAuto for an endpoint.
func heartbeatNeeded(mode HeartbeatMode, ep gomavlib.EndpointConf) bool {
	switch mode {
	case HeartbeatOn:
		return true
	case HeartbeatOff:
		return false
	}
	sp, ok := ep.(gomavlib.EndpointSerial)
	if !ok {
		return false // UDP/TCP: a router or SITL already streams
	}
	return isAutopilotUSB(sp.Device)
}

// isAutopilotUSB reports whether device is a flight controller's native USB
// (CDC ACM) port, as opposed to a USB-serial adapter on a TELEM port whose
// MAVLink instance is always running.
func isAutopilotUSB(device string) bool {
	d := strings.ToLower(device)
	if strings.Contains(d, "/dev/ttyacm") {
		return true
	}
	for _, k := range []string{"px4", "fmu", "pixhawk", "auterion", "ardupilot", "cubepilot", "holybro"} {
		if strings.Contains(d, "/by-id/") && strings.Contains(d, k) {
			return true
		}
	}
	return false
}

// Companion identity used by the heartbeat (MAV_COMP_ID_ONBOARD_COMPUTER).
const (
	outSystemID    = 254
	outComponentID = 191
)

// Adapter observes a PX4 autopilot over MAVLink.
type Adapter struct {
	cfg    Config
	log    *slog.Logger
	events chan adapter.Event
	ident  *urpv1.RobotIdentity
	caps   *urpv1.CapabilitySet

	mu      sync.Mutex
	now     func() time.Time
	started time.Time
	v       vehicle
	// node is the open link (nil between reconnects); only mission.go
	// writes through it, and only with ControlMission.
	node *gomavlib.Node
	// logNode is open whenever a link is, even telemetry-only: LOG_* requests
	// only read flash and never command the vehicle.
	logNode *gomavlib.Node
	mis     *missionState

	// txMu serialises MAVLink transactions (mission protocol, commands);
	// inbox carries their replies from Handle.
	txMu     sync.Mutex
	inbox    chan message.Message
	logInbox chan message.Message

	nav        navState
	ev         evState
	manual     manualAuthority
	velocity   nominalVelocity
	reverse    onboardReverse
	holdLogged bool
}

// vehicle is the latest autopilot picture. Guarded by Adapter.mu.
type vehicle struct {
	sysID        uint8
	lastHB       time.Time
	hbRateHz     float64
	linkUp       bool
	mavType      common.MAV_TYPE
	autopilot    common.MAV_AUTOPILOT
	systemStatus common.MAV_STATE
	mode         string
	armed        bool

	pos          *urpv1.GeoPosition
	posAt        time.Time
	vn, ve       float64 // NED ground velocity (m/s)
	vd           float64
	heading      float64
	hasHdg       bool
	fixType      common.GPS_FIX_TYPE
	sats         uint8
	gpsAt        time.Time
	gpsCount     int
	gpsGoodSince time.Time
	gpsBadSince  time.Time

	roll, pitch, yaw float64 // NED/FRD (rad)
	p, q, r          float64 // FRD body rates (rad/s)
	attAt            time.Time

	battPct     float64 // -1 unknown
	battV       float64
	battA       float64
	battRemainS float64
	battAt      time.Time

	rc           []uint16 // RC_CHANNELS, index 0 = CH1 (µs)
	rcAt         time.Time
	rcLink       urpv1.RcLinkState
	rcLinkAt     time.Time
	rcLinkBootMs uint32
	// selected is the operating mode chosen on the web; MANUAL
	// from the RC switches overrides it.
	selected urpv1.OperatingMode
	// selectSeq counts selections made through selectWebOperatingMode: a robot-side reverse restores
	// the mode only when nobody else selected one meanwhile.
	selectSeq uint64
	// RC-manual takeover state (mission.go): last attempt, window after the
	// selector was flipped to manual, and the previous selector reading.
	lastTakeover  time.Time
	takeoverUntil time.Time
	rcWasManual   bool
	rcSeen        bool

	params paramState // tuning parameters read from PX4 (params.go)
}

var _ adapter.Adapter = (*Adapter)(nil)

// New returns a read-only PX4 adapter.
func New(cfg Config) *Adapter {
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}
	if cfg.DisplayName == "" {
		cfg.DisplayName = cfg.RobotID
	}
	a := &Adapter{
		cfg: cfg, log: log.With("adapter", "mavlink"),
		events:   make(chan adapter.Event, 64),
		inbox:    make(chan message.Message, 64),
		logInbox: make(chan message.Message, 512),
		now:      time.Now,
		started:  time.Now(),
		v:        vehicle{battPct: -1},
		ident: &urpv1.RobotIdentity{
			RobotId: cfg.RobotID, DisplayName: cfg.DisplayName, VehicleType: cfg.VehicleType,
			Model: "px4", AdapterName: "mavlink", AdapterVersion: edgeversion.Value + "-readonly",
			FirmwareVersion: "px4", AgentVersion: edgeversion.Value,
			MinProtocol: urp.SchemaVersion, MaxProtocol: urp.SchemaVersion,
		},
		// No controls, no modes, no missions: the agent's Guard rejects
		// every command with NOT_SUPPORTED before it reaches us.
		caps: &urpv1.CapabilitySet{Telemetry: []*urpv1.TelemetryCapability{
			{Kind: urpv1.TelemetryKind_TELEMETRY_KIND_GPS, NominalRateHz: 5},
			{Kind: urpv1.TelemetryKind_TELEMETRY_KIND_IMU, NominalRateHz: 10},
			{Kind: urpv1.TelemetryKind_TELEMETRY_KIND_BATTERY, NominalRateHz: 1},
		}},
	}
	a.caps.Cameras = cfg.Cameras
	if a.missionEnabled() {
		a.caps = missionCaps(a.caps, a.rcSelects())
		if cfg.ExternalVisionSend { // executed by the agent (frame.go), which owns the EV stream
			a.caps.Controls = append(a.caps.Controls, &urpv1.ControlCapability{Kind: urpv1.CommandKind_COMMAND_KIND_SET_FRAME_ALIGNMENT})
		}
		a.ident.AdapterVersion = edgeversion.Value + "-mission"
	}
	if cfg.Control == ControlMissionV2Velocity && a.velocityConfigError() == nil {
		a.caps.Controls = append(a.caps.Controls, a.velocityCapability(), &urpv1.ControlCapability{Kind: urpv1.CommandKind_COMMAND_KIND_SET_MODE})
		a.caps.Modes = []string{"HOLD"}
		a.ident.AdapterVersion = edgeversion.Value + "-mission-v2-velocity"
	}
	if cfg.Control == ControlManualV2 && a.velocityConfigError() == nil {
		a.caps.Controls = append(a.caps.Controls, a.velocityCapability(), &urpv1.ControlCapability{Kind: urpv1.CommandKind_COMMAND_KIND_SET_MODE})
		a.caps.Controls = append(a.caps.Controls, &urpv1.ControlCapability{Kind: urpv1.CommandKind_COMMAND_KIND_ARM, AllowedModes: []string{"MANUAL"}}, &urpv1.ControlCapability{Kind: urpv1.CommandKind_COMMAND_KIND_DISARM})
		a.caps.Modes = []string{"MANUAL", "HOLD"}
		for _, c := range a.caps.Controls {
			if c.GetKind() == urpv1.CommandKind_COMMAND_KIND_VELOCITY_SETPOINT {
				c.AllowedModes = []string{"MANUAL"}
			}
		}
		a.caps.OperatingModePolicy = urpv1.OperatingModePolicy_OPERATING_MODE_POLICY_WEB_RC_EXCLUSIVE
		a.ident.AdapterVersion = edgeversion.Value + "-manual-v2"
	}
	return a
}

// Identity implements adapter.Adapter.
func (a *Adapter) Identity() *urpv1.RobotIdentity { return a.ident }

// Capabilities implements adapter.Adapter.
func (a *Adapter) Capabilities() *urpv1.CapabilitySet { return a.caps }

// Events implements adapter.Adapter.
func (a *Adapter) Events() <-chan adapter.Event { return a.events }

// Run opens the link and consumes frames until ctx is cancelled.
func (a *Adapter) Run(ctx context.Context) error {
	if a.cfg.VehicleType == urpv1.VehicleType_VEHICLE_TYPE_QUADRUPED {
		return errors.New("mavlink adapter does not support QUADRUPED identities; use the simulator or a quadruped-specific adapter")
	}
	if err := a.velocityConfigError(); err != nil {
		return err
	}
	if err := a.loadManualKey(); err != nil {
		return err
	}
	ep, err := ParseEndpoint(a.cfg.Endpoint)
	if err != nil {
		return err
	}
	sp, serial := ep.(gomavlib.EndpointSerial)
	if serial {
		if msg := serialProblem(sp.Device); msg != "" {
			a.log.Warn("serial port not usable yet; will keep retrying", "device", sp.Device, "problem", msg)
		}
	}
	heartbeat := heartbeatNeeded(a.cfg.Heartbeat, ep)
	a.log.Info("listening to autopilot", "endpoint", a.cfg.Endpoint, "control", a.cfg.Control.String(),
		"companion_heartbeat", heartbeat)
	for first := true; ; first = false {
		stalled, err := a.runNode(ctx, ep, first, serial, heartbeat)
		if err != nil || !stalled {
			return err
		}
		// Let udev and the USB-serial driver settle before reopening.
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(reopenDelay):
		}
	}
}

// runNode serves one gomavlib node. It returns stalled=true when a serial
// channel is open but has delivered no valid frame for stallTimeout. Seen on
// a real FT231X radio (2026-11-15): gomavlib reopened the port within ms of
// re-enumeration, read a few garbage bytes and then nothing, while a fresh
// open of the same port received telemetry normally.
func (a *Adapter) runNode(ctx context.Context, ep gomavlib.EndpointConf, first, serial, heartbeat bool) (stalled bool, err error) {
	node := newNode(ep, heartbeat)
	if err := node.Initialize(); err != nil {
		return false, fmt.Errorf("mavlink %s: %w", a.cfg.Endpoint, err)
	}
	defer node.Close()
	a.mu.Lock()
	a.logNode = node
	a.mu.Unlock()
	defer func() { a.mu.Lock(); a.logNode = nil; a.mu.Unlock() }()
	if a.missionEnabled() {
		a.mu.Lock()
		a.node = node
		a.mu.Unlock()
		defer func() { a.mu.Lock(); a.node = nil; a.mu.Unlock() }()
	}

	if a.cfg.ExternalVisionSend {
		a.mu.Lock()
		if a.navEnabled() {
			a.resetNavigation()
		}
		a.ev = evState{write: node.WriteMessageAll} // new link: origin is sent again
		a.mu.Unlock()
		defer func() { a.mu.Lock(); a.ev = evState{}; a.mu.Unlock() }()
	}
	stopVelocity := a.startVelocityLoop(ctx)
	defer stopVelocity()
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	// gomavlib retries a missing/unopenable port silently every 2 s; tell
	// the operator once if nothing has opened after a while.
	noChannel := time.NewTimer(5 * time.Second)
	defer noChannel.Stop()
	if !first {
		noChannel.Stop()
	}
	var open bool
	rcStreamRequested := false
	var lastRx time.Time // channel open or last valid frame
	for {
		select {
		case <-ctx.Done():
			a.stopVelocity()
			if err := a.velocityTick(); err != nil {
				a.log.Error("shutdown nominal stop", "err", err)
			}
			return false, nil
		case <-noChannel.C:
			hint := "check the address and that the autopilot is sending"
			if sp, ok := ep.(gomavlib.EndpointSerial); ok {
				hint = serialProblem(sp.Device)
				if hint == "" {
					hint = "device exists and is accessible: is another program (QGroundControl) holding it?"
				}
			}
			a.log.Warn("no MAVLink channel open after 5s", "endpoint", a.cfg.Endpoint, "hint", hint)
		case <-tick.C:
			a.checkLink()
			a.pollNavigation()
			if a.missionEnabled() {
				a.pollParams()
			}
			if serial && open && a.now().Sub(lastRx) > stallTimeout {
				a.log.Warn("serial channel open but no MAVLink frames; reopening", "after", stallTimeout)
				return true, nil
			}
		case evt, ok := <-node.Events():
			if !ok {
				return false, errors.New("mavlink node closed")
			}
			switch e := evt.(type) {
			case *gomavlib.EventFrame:
				lastRx = a.now()
				if a.cfg.OnMessage != nil {
					a.cfg.OnMessage(e.SystemID(), e.ComponentID(), e.Message())
				}
				a.Handle(e.SystemID(), e.ComponentID(), e.Message())
				a.replyTimesync(e.SystemID(), e.ComponentID(), e.Message())
				if a.cfg.Control == ControlManualV2 && !rcStreamRequested {
					if hb, ok := e.Message().(*common.MessageHeartbeat); ok && isAutopilot(hb) && e.ComponentID() == componentAutopilot && a.target() == e.SystemID() {
						rcStreamRequested = true
						// Status-only request, once per link. Never changes parameters or arms.
						if err := a.send(&common.MessageCommandLong{TargetSystem: e.SystemID(), TargetComponent: componentAutopilot, Command: common.MAV_CMD_SET_MESSAGE_INTERVAL, Param1: 251, Param2: 100000}); err != nil {
							a.log.Warn("RC evidence stream request failed", "err", err)
						}
					}
				}

			case *gomavlib.EventChannelOpen:
				noChannel.Stop()
				open, lastRx = true, a.now()
				a.log.Info("mavlink channel open", "channel", e.Channel.String())
			case *gomavlib.EventChannelClose:
				open = false
				a.mu.Lock()
				if a.navEnabled() {
					a.resetNavigation()
				}
				a.mu.Unlock()
				a.log.Warn("mavlink channel closed", "channel", e.Channel.String(), "err", e.Error)
			case *gomavlib.EventParseError:
				a.log.Debug("mavlink parse error", "err", e.Error)
			}
		}
	}
}

// newNode configures the node. Without heartbeat it never transmits. With
// heartbeat its only transmission is the companion HEARTBEAT: gomavlib
// sends nothing else on its own (no stream requests), and the adapter
// never calls a Write method (see package doc and PX4 failsafe notes).
func newNode(ep gomavlib.EndpointConf, heartbeat bool) *gomavlib.Node {
	return &gomavlib.Node{
		Endpoints:              []gomavlib.EndpointConf{ep},
		Dialect:                common.Dialect,
		OutVersion:             gomavlib.V2,
		OutSystemID:            outSystemID,
		OutComponentID:         outComponentID,
		HeartbeatDisable:       !heartbeat,
		HeartbeatPeriod:        time.Second,
		HeartbeatSystemType:    int(common.MAV_TYPE_ONBOARD_CONTROLLER),
		HeartbeatAutopilotType: int(common.MAV_AUTOPILOT_INVALID),
		StreamRequestEnable:    false,
	}
}

// Handle ingests one decoded message. Exported for tests and replay tools.
func (a *Adapter) Handle(sysID, compID uint8, msg message.Message) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	v := &a.v

	if hb, ok := msg.(*common.MessageHeartbeat); ok {
		if !isAutopilot(hb) || compID != componentAutopilot {
			return // GCS, companion, camera, gimbal...
		}
		if v.sysID == 0 && (a.cfg.SystemID == 0 || a.cfg.SystemID == sysID) {
			v.sysID = sysID
			a.log.Info("autopilot found", "system_id", sysID, "type", hb.Type.String(), "autopilot", hb.Autopilot.String())
			if hb.Autopilot != common.MAV_AUTOPILOT_PX4 {
				a.emit(urpv1.Severity_SEVERITY_WARNING, "autopilot.unexpected",
					fmt.Sprintf("autopilot is %s, adapter decodes PX4 modes", hb.Autopilot.String()), nil)
			}
			if want := expectedMavType(a.cfg.VehicleType); want != 0 && hb.Type != want {
				a.emit(urpv1.Severity_SEVERITY_WARNING, "autopilot.vehicle_mismatch",
					fmt.Sprintf("registered as %s but autopilot reports %s", a.cfg.VehicleType, hb.Type.String()), nil)
			}
		}
		if sysID != v.sysID {
			return
		}
		prev := v.mode
		a.onHeartbeat(hb, now)
		if v.mode != prev {
			a.syncRunWithMode(prev)
		}
		return
	}
	if v.sysID == 0 || sysID != v.sysID || compID != componentAutopilot {
		return
	}
	switch msg.(type) {
	case *common.MessageLogEntry, *common.MessageLogData:
		select {
		case a.logInbox <- msg:
		default:
		}
		return
	case *common.MessageMissionRequestInt, *common.MessageMissionRequest, *common.MessageMissionAck,
		*common.MessageMissionCount, *common.MessageMissionItemInt, *common.MessageCommandAck:
		// Replies to a transaction in mission.go (dropped when none waits).
		select {
		case a.inbox <- msg:
		default:
		}
		return
	case *common.MessageMissionCurrent, *common.MessageMissionItemReached:
		a.onMissionProgress(msg)
		return
	}
	switch m := msg.(type) {
	case *common.MessageTunnel:
		if a.cfg.Control == ControlManualV2 {
			a.onAuthorityReply(m, now)
		}
	case *common.MessageNamedValueFloat:
		if a.cfg.Control == ControlManualV2 {
			a.onRCLink(m, now)
		}
	case *common.MessageParamValue:
		a.onParamValue(m, now)
		if a.navEnabled() {
			a.onNavigationParam(m)
			select {
			case a.inbox <- m:
			default:
			}
		}
	case *common.MessageRcChannels:
		n := int(m.Chancount)
		all := []uint16{m.Chan1Raw, m.Chan2Raw, m.Chan3Raw, m.Chan4Raw, m.Chan5Raw, m.Chan6Raw, m.Chan7Raw, m.Chan8Raw, m.Chan9Raw,
			m.Chan10Raw, m.Chan11Raw, m.Chan12Raw, m.Chan13Raw, m.Chan14Raw, m.Chan15Raw, m.Chan16Raw, m.Chan17Raw, m.Chan18Raw}
		if n <= 0 || n > len(all) {
			n = len(all)
		}
		// Chancount 0 = no RC link on the autopilot (receiver lost).
		if m.Chancount == 0 {
			v.rc, v.rcAt = nil, now
			return
		}
		v.rc, v.rcAt = append([]uint16(nil), all[:n]...), now
		a.maybeRCTakeover(now)
	case *common.MessageGlobalPositionInt:
		if a.navEnabled() {
			a.navigationBoot(m.TimeBootMs)
		}
		v.pos = &urpv1.GeoPosition{
			LatitudeDeg: float64(m.Lat) / 1e7, LongitudeDeg: float64(m.Lon) / 1e7, AltitudeM: float64(m.Alt) / 1000,
			AltitudeReference: urpv1.AltitudeReference_ALTITUDE_REFERENCE_MSL,
		}
		v.vn, v.ve, v.vd = float64(m.Vx)/100, float64(m.Vy)/100, float64(m.Vz)/100
		if m.Hdg != math.MaxUint16 {
			v.heading, v.hasHdg = urp.NormalizeHeading(float64(m.Hdg)/100), true
		}
		v.posAt = now
	case *common.MessageGpsRawInt:
		if a.navEnabled() {
			if !goodGPS(m) {
				v.gpsGoodSince = time.Time{}
				if v.gpsBadSince.IsZero() {
					v.gpsBadSince = now
				}
			} else {
				if v.gpsGoodSince.IsZero() || now.Sub(v.gpsAt) > 2*time.Second {
					v.gpsGoodSince = now
				}
				v.gpsBadSince = time.Time{}
			}
		}
		v.fixType, v.sats, v.gpsAt = m.FixType, m.SatellitesVisible, now
		v.gpsCount++
		if v.pos != nil {
			if m.HAcc > 0 {
				v.pos.HorizontalAccuracyM = float64(m.HAcc) / 1000
			} else if m.Eph != math.MaxUint16 {
				v.pos.HorizontalAccuracyM = float64(m.Eph) / 100 // HDOP-ish fallback
			}
			if m.VAcc > 0 {
				v.pos.VerticalAccuracyM = float64(m.VAcc) / 1000
			}
		}
	case *common.MessageAttitude:
		v.roll, v.pitch, v.yaw = float64(m.Roll), float64(m.Pitch), float64(m.Yaw)
		v.p, v.q, v.r = float64(m.Rollspeed), float64(m.Pitchspeed), float64(m.Yawspeed)
		v.attAt = now
	case *common.MessageBatteryStatus:
		if m.Id != 0 {
			return
		}
		v.battPct, v.battV, v.battA, v.battRemainS = -1, 0, 0, 0
		if m.BatteryRemaining >= 0 {
			v.battPct = float64(m.BatteryRemaining)
		}
		if mv := cellSum(m.Voltages[:], m.VoltagesExt[:]); mv > 0 {
			v.battV = mv / 1000
		}
		if m.CurrentBattery >= 0 {
			v.battA = float64(m.CurrentBattery) / 100
		}
		if m.TimeRemaining > 0 {
			v.battRemainS = float64(m.TimeRemaining)
		}
		if v.battPct >= 0 || v.battV > 0 {
			v.battAt = now
		}
	case *common.MessageSysStatus:
		// Fallback when BATTERY_STATUS is not streamed.
		if now.Sub(v.battAt) < 3*time.Second {
			return
		}
		v.battPct, v.battV, v.battA, v.battRemainS = -1, 0, 0, 0
		if m.BatteryRemaining >= 0 {
			v.battPct = float64(m.BatteryRemaining)
		}
		if m.VoltageBattery != math.MaxUint16 {
			v.battV = float64(m.VoltageBattery) / 1000
		}
		if m.CurrentBattery >= 0 {
			v.battA = float64(m.CurrentBattery) / 100
		}
		if v.battPct >= 0 || v.battV > 0 {
			v.battAt = now
		}
	case *common.MessageStatustext:
		sev := severityFromMAV(m.Severity)
		text := strings.TrimRight(m.Text, "\x00")
		a.emit(sev, "autopilot.statustext", text, map[string]string{"mav_severity": m.Severity.String()})
		a.calibrationEvent(text)
	}
}

func (a *Adapter) onHeartbeat(hb *common.MessageHeartbeat, now time.Time) {
	v := &a.v
	mode := "UNKNOWN"
	if hb.BaseMode&common.MAV_MODE_FLAG_CUSTOM_MODE_ENABLED != 0 {
		mode = PX4Mode(hb.CustomMode)
	}
	armed := hb.BaseMode&common.MAV_MODE_FLAG_SAFETY_ARMED != 0
	first := v.lastHB.IsZero()
	if !first {
		if elapsed := now.Sub(v.lastHB).Seconds(); elapsed > 0 {
			v.hbRateHz = 1 / elapsed
		}
	}
	if !v.linkUp {
		v.linkUp = true
		if a.navEnabled() {
			a.resetNavigation()
		}
		v.params.attempts = 0 // (re)connected: read the tuning parameters again
		v.params.failsafe = nil
		if !first {
			a.emit(urpv1.Severity_SEVERITY_INFO, "autopilot.link_restored", "autopilot heartbeat restored", nil)
		}
	}
	if !first && mode != v.mode {
		a.emit(urpv1.Severity_SEVERITY_INFO, "mode.changed", fmt.Sprintf("%s -> %s", v.mode, mode), map[string]string{"from": v.mode, "to": mode})
	}
	if !first && armed != v.armed {
		if armed {
			a.emit(urpv1.Severity_SEVERITY_WARNING, "armed", "vehicle armed (local)", nil)
		} else {
			a.emit(urpv1.Severity_SEVERITY_INFO, "disarmed", "vehicle disarmed", nil)
		}
	}
	if hb.SystemStatus != v.systemStatus && hb.SystemStatus >= common.MAV_STATE_CRITICAL {
		a.emit(urpv1.Severity_SEVERITY_CRITICAL, "autopilot.state", "autopilot state "+hb.SystemStatus.String(), nil)
	}
	v.lastHB, v.mode, v.armed = now, mode, armed
	v.mavType, v.autopilot, v.systemStatus = hb.Type, hb.Autopilot, hb.SystemStatus
}

// checkLink detects a silent autopilot.
func (a *Adapter) checkLink() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.v.linkUp && a.now().Sub(a.v.lastHB) > linkTimeout {
		a.v.linkUp = false
		if a.navEnabled() {
			a.resetNavigation()
		}
		a.emit(urpv1.Severity_SEVERITY_ERROR, "autopilot.link_lost",
			fmt.Sprintf("no autopilot heartbeat for %s", linkTimeout), nil)
	}
}

// State implements adapter.Adapter. Nil until the autopilot is found and
// again while its heartbeat is lost: republishing the last picture would
// look FRESH to the server. With nothing published the server marks the
// robot STALE on its own clock, and Health() reports the adapter unhealthy.
func (a *Adapter) State() *urpv1.RobotState {
	a.mu.Lock()
	defer a.mu.Unlock()
	v := &a.v
	now := a.now()
	if v.lastHB.IsZero() {
		return nil
	}
	if now.Sub(v.lastHB) > linkTimeout {
		return nil
	}
	opMode, rc := a.operatingMode(now)
	source := px4ControlSource(v.mode, v.armed)
	if a.cfg.Control == ControlManualV2 {
		source = urpv1.ControlSource_CONTROL_SOURCE_NONE
		if opMode == urpv1.OperatingMode_OPERATING_MODE_MISSION && v.mode == "AUTO" && v.armed {
			source = urpv1.ControlSource_CONTROL_SOURCE_AUTONOMOUS
		}
		if rc.GetLinkStateFresh() && rc.GetLinkState() == urpv1.RcLinkState_RC_LINK_STATE_ON && (opMode == urpv1.OperatingMode_OPERATING_MODE_MANUAL || v.mode == "MANUAL") {
			source = urpv1.ControlSource_CONTROL_SOURCE_LOCAL
		}
	}

	if opMode == urpv1.OperatingMode_OPERATING_MODE_MANUAL && (a.cfg.Control != ControlManualV2 || (rc.GetLinkStateFresh() && rc.GetLinkState() == urpv1.RcLinkState_RC_LINK_STATE_ON)) {
		source = urpv1.ControlSource_CONTROL_SOURCE_LOCAL
	}
	st := &urpv1.RobotState{
		Mode:    &urpv1.ModeState{Mode: v.mode, Armed: v.armed, OperatingMode: opMode, Rc: rc},
		Control: &urpv1.ControlStatus{Source: source, ManualAuthorityEpoch: a.authorityEpoch(now)},
		Quality: urpv1.DataQuality_DATA_QUALITY_MEASURED,
		Mission: a.progress(),
	}
	posFresh := v.pos != nil && now.Sub(v.posAt) <= positionTimeout
	if v.pos != nil {
		st.Position = proto.Clone(v.pos).(*urpv1.GeoPosition)
	}
	// Indoors there is no GPS fix: the global position then comes from SLAM (external vision) and
	// counts as valid only while that stream is live.
	evLive := a.cfg.ExternalVisionSend && !a.ev.sentAt.IsZero() && now.Sub(a.ev.sentAt) <= 500*time.Millisecond
	st.PositionValid = posFresh && (v.fixType >= common.GPS_FIX_TYPE_3D_FIX || evLive)
	if !v.gpsAt.IsZero() && now.Sub(v.gpsAt) <= positionTimeout {
		st.Satellites = uint32(v.sats)
	}
	heading := v.heading
	if !v.hasHdg && !v.attAt.IsZero() {
		heading = urp.NormalizeHeading(v.yaw * 180 / math.Pi) // NED yaw == compass heading
	}
	st.HeadingDeg = heading
	if !v.attAt.IsZero() {
		yawENU := urp.HeadingToENUYaw(urp.NormalizeHeading(v.yaw * 180 / math.Pi))
		st.Attitude = eulerToQuaternion(v.roll, -v.pitch, yawENU) // FRD -> FLU flips pitch
		st.AttitudeEulerDeg = &urpv1.Vector3{X: v.roll * 180 / math.Pi, Y: v.pitch * 180 / math.Pi, Z: heading}
		st.AngularVelocityBodyRadps = urp.FRDToFLU(&urpv1.Vector3{X: v.p, Y: v.q, Z: v.r})
	}
	if posFresh {
		gs := math.Hypot(v.vn, v.ve)
		st.GroundSpeedMps = proto.Float64(gs)
		st.CourseDeg = proto.Float64(heading)
		if gs > 0.1 {
			st.CourseDeg = proto.Float64(urp.NormalizeHeading(math.Atan2(v.ve, v.vn) * 180 / math.Pi))
		}
		// Ground velocity NED -> body FRD (yaw only) -> FLU.
		c, s := math.Cos(v.yaw), math.Sin(v.yaw)
		fwd := v.vn*c + v.ve*s
		right := -v.vn*s + v.ve*c
		st.LinearVelocityBodyMps = &urpv1.Vector3{X: fwd, Y: -right, Z: -v.vd}
	}
	b := &urpv1.BatteryState{VoltageV: v.battV, CurrentA: v.battA, RemainingS: v.battRemainS,
		Availability: urpv1.Availability_AVAILABILITY_TEMPORARILY_UNAVAILABLE}
	if v.battPct >= 0 && v.battPct <= 100 {
		b.Percent, b.Availability = v.battPct, urpv1.Availability_AVAILABILITY_AVAILABLE
	}
	st.Battery = b
	switch a.cfg.VehicleType {
	case urpv1.VehicleType_VEHICLE_TYPE_UGV, urpv1.VehicleType_VEHICLE_TYPE_QUADRUPED:
		st.Vehicle = &urpv1.RobotState_Ugv{Ugv: &urpv1.UgvState{}}
	case urpv1.VehicleType_VEHICLE_TYPE_USV:
		st.Vehicle = &urpv1.RobotState_Usv{Usv: &urpv1.UsvState{}}
	case urpv1.VehicleType_VEHICLE_TYPE_UAV:
		st.Vehicle = &urpv1.RobotState_Uav{Uav: &urpv1.UavState{ClimbRateMps: -v.vd}}
	}
	st.Parameters = a.parameterValues()
	return st
}

// rcSelects: the RC selector chooses Mission/AI too, not only MANUAL.
func (a *Adapter) rcSelects() bool {
	return a.cfg.Control != ControlManualV2 && (a.cfg.RCMission.Enabled() || a.cfg.RCAI.Enabled())
}

// rcTimeout: RC_CHANNELS older than this is stale (PX4 streams it at
// several Hz on USB); a stale RC never selects MANUAL.
const rcTimeout = time.Second

// operatingMode decides who drives. Callers hold a.mu.
func (a *Adapter) operatingMode(now time.Time) (urpv1.OperatingMode, *urpv1.RcState) {
	v := &a.v
	rc := &urpv1.RcState{}
	if !v.rcAt.IsZero() {
		rc.Present = len(v.rc) > 0
		rc.Stale = now.Sub(v.rcAt) > rcTimeout
		for _, us := range v.rc {
			rc.ChannelsUs = append(rc.ChannelsUs, uint32(us))
		}
	}
	if a.cfg.Control == ControlManualV2 {
		rc.LinkState = v.rcLink
		age := now.Sub(v.rcLinkAt)
		rc.LinkStateFresh = !v.rcLinkAt.IsZero() && age >= 0 && age < urp.RCLinkTimeout
		if !v.rcLinkAt.IsZero() && age >= 0 {
			rc.LinkStateAgeMs = uint32(min(age.Milliseconds(), int64(math.MaxUint32)))
		}
		mode := v.selected
		if mode == urpv1.OperatingMode_OPERATING_MODE_UNSPECIFIED {
			mode = urpv1.OperatingMode_OPERATING_MODE_IDLE
		}
		return mode, rc
	}
	live := rc.Present && !rc.Stale
	switch {
	case live && a.cfg.RCManual.Manual(v.rc):
		return urpv1.OperatingMode_OPERATING_MODE_MANUAL, rc
	case live && a.cfg.RCMission.Manual(v.rc):
		return urpv1.OperatingMode_OPERATING_MODE_MISSION, rc
	case live && a.cfg.RCAI.Manual(v.rc):
		return urpv1.OperatingMode_OPERATING_MODE_AI, rc
	case rc.Stale && (a.cfg.RCManual.Enabled() || a.rcSelects()):
		// The switch position is unknown: claim nothing.
		return urpv1.OperatingMode_OPERATING_MODE_IDLE, rc
	case a.rcSelects():
		// Between positions, or no RC yet.
		return urpv1.OperatingMode_OPERATING_MODE_IDLE, rc
	case v.selected != urpv1.OperatingMode_OPERATING_MODE_UNSPECIFIED:
		return v.selected, rc
	}
	return urpv1.OperatingMode_OPERATING_MODE_IDLE, rc
}

// Health implements adapter.Adapter.
func (a *Adapter) Health() *urpv1.HealthReport {
	a.mu.Lock()
	defer a.mu.Unlock()
	v := &a.v
	now := a.now()
	ok := !v.lastHB.IsZero() && now.Sub(v.lastHB) <= linkTimeout
	msg := "waiting for autopilot heartbeat on " + a.cfg.Endpoint
	if !v.lastHB.IsZero() {
		msg = fmt.Sprintf("sys=%d %s %s state=%s hb_age=%dms control=%s", v.sysID, v.autopilot.String(), v.mavType.String(),
			v.systemStatus.String(), now.Sub(v.lastHB).Milliseconds(), a.cfg.Control.String())
	}
	gps := &urpv1.SensorHealth{SensorId: "gps", Availability: urpv1.Availability_AVAILABILITY_TEMPORARILY_UNAVAILABLE}
	if !v.gpsAt.IsZero() {
		gps.LastUpdateAgeMs = now.Sub(v.gpsAt).Milliseconds()
		if v.fixType >= common.GPS_FIX_TYPE_3D_FIX && gps.LastUpdateAgeMs < positionTimeout.Milliseconds() {
			gps.Availability = urpv1.Availability_AVAILABILITY_AVAILABLE
		}
	}
	heartbeat := &urpv1.SensorHealth{
		SensorId:     "autopilot_heartbeat",
		Availability: urpv1.Availability_AVAILABILITY_TEMPORARILY_UNAVAILABLE,
		RateHz:       v.hbRateHz,
	}
	if !v.lastHB.IsZero() {
		heartbeat.LastUpdateAgeMs = now.Sub(v.lastHB).Milliseconds()
		if now.Sub(v.lastHB) < linkTimeout {
			heartbeat.Availability = urpv1.Availability_AVAILABILITY_AVAILABLE
		}
	}
	battery := &urpv1.SensorHealth{SensorId: "battery", Availability: urpv1.Availability_AVAILABILITY_TEMPORARILY_UNAVAILABLE}
	if !v.battAt.IsZero() {
		battery.LastUpdateAgeMs = now.Sub(v.battAt).Milliseconds()
		valid := (v.battPct >= 0 && v.battPct <= 100) || v.battV > 0
		if valid && now.Sub(v.battAt) < linkTimeout {
			battery.Availability = urpv1.Availability_AVAILABILITY_AVAILABLE
		}
	}
	statuses := []*urpv1.AdapterStatus{{Name: "mavlink", Healthy: ok, Message: msg}}
	if a.navEnabled() {
		statuses = append(statuses, a.navigationHealth())
	}
	return &urpv1.HealthReport{
		Link:     &urpv1.LinkMetrics{LinkType: "mavlink", LostLink: &urpv1.LostLinkInfo{Px4Params: a.failsafeParams()}},
		Adapters: statuses,
		Sensors:  []*urpv1.SensorHealth{gps, heartbeat, battery},
	}
}

// emit queues an event; drops (and logs) when the agent is not draining.
// Caller holds a.mu.
func (a *Adapter) emit(sev urpv1.Severity, code, msg string, attrs map[string]string) {
	cat := urpv1.EventCategory_EVENT_CATEGORY_SYSTEM
	if sev >= urpv1.Severity_SEVERITY_ERROR || code == "armed" {
		cat = urpv1.EventCategory_EVENT_CATEGORY_SAFETY
	}
	select {
	case a.events <- adapter.Event{Severity: sev, Category: cat, Code: code, Message: msg, Attributes: attrs}:
	default:
		a.log.Warn("event dropped", "code", code)
	}
}

// serialProblem explains why a serial device cannot be opened, or "".
func serialProblem(dev string) string {
	if _, err := os.Stat(dev); err != nil {
		return "device not found (Pixhawk unplugged? try ls /dev/serial/by-id/)"
	}
	if err := syscall.Access(dev, 0x2|0x4); err != nil { // W_OK|R_OK
		return "permission denied: add the user to the dialout group and log in again"
	}
	return ""
}

func isAutopilot(hb *common.MessageHeartbeat) bool {
	switch hb.Type {
	case common.MAV_TYPE_GCS, common.MAV_TYPE_ONBOARD_CONTROLLER, common.MAV_TYPE_GIMBAL,
		common.MAV_TYPE_CAMERA, common.MAV_TYPE_ADSB, common.MAV_TYPE_ODID:
		return false
	}
	return hb.Autopilot != common.MAV_AUTOPILOT_INVALID
}

func expectedMavType(vt urpv1.VehicleType) common.MAV_TYPE {
	switch vt {
	case urpv1.VehicleType_VEHICLE_TYPE_UGV:
		return common.MAV_TYPE_GROUND_ROVER
	case urpv1.VehicleType_VEHICLE_TYPE_USV:
		return common.MAV_TYPE_SURFACE_BOAT
	case urpv1.VehicleType_VEHICLE_TYPE_QUADRUPED:
		return 0 // Run rejects this identity before opening a MAVLink endpoint.
	}
	return 0 // UAV: many airframe types are valid
}

func severityFromMAV(s common.MAV_SEVERITY) urpv1.Severity {
	switch {
	case s <= common.MAV_SEVERITY_CRITICAL:
		return urpv1.Severity_SEVERITY_CRITICAL
	case s == common.MAV_SEVERITY_ERROR:
		return urpv1.Severity_SEVERITY_ERROR
	case s == common.MAV_SEVERITY_WARNING:
		return urpv1.Severity_SEVERITY_WARNING
	default:
		return urpv1.Severity_SEVERITY_INFO
	}
}

// cellSum adds cell voltages (mV); UINT16_MAX marks unused cells, 0 in the
// extension means unused.
func cellSum(cells []uint16, ext []uint16) float64 {
	var sum float64
	for _, c := range cells {
		if c == math.MaxUint16 {
			break
		}
		sum += float64(c)
	}
	for _, c := range ext {
		if c == 0 || c == math.MaxUint16 {
			break
		}
		sum += float64(c)
	}
	return sum
}

// eulerToQuaternion builds a ZYX (yaw, pitch, roll) quaternion.
func eulerToQuaternion(roll, pitch, yaw float64) *urpv1.Quaternion {
	cr, sr := math.Cos(roll/2), math.Sin(roll/2)
	cp, sp := math.Cos(pitch/2), math.Sin(pitch/2)
	cy, sy := math.Cos(yaw/2), math.Sin(yaw/2)
	return &urpv1.Quaternion{
		W: cr*cp*cy + sr*sp*sy,
		X: sr*cp*cy - cr*sp*sy,
		Y: cr*sp*cy + sr*cp*sy,
		Z: cr*cp*sy - sr*sp*cy,
	}
}
