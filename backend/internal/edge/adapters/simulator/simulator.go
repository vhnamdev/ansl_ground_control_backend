// Package simulator is a deterministic robot simulator implementing
// adapter.Adapter for UGV, USV and UAV. It speaks exactly the protocol a real
// robot speaks, so the whole platform (including the control safety path)
// can be developed and tested without hardware (plan §7.3, Stage 2).
//
// Models are kinematic with first-order velocity response: good enough to
// exercise UI, missions, watchdogs and fault handling; not a physics sim.
package simulator

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/ansl/ground-control/backend/internal/edge/agent"
	"github.com/ansl/ground-control/backend/internal/geo"
	"github.com/ansl/ground-control/backend/internal/urp"
)

// StepInterval is the fixed physics step.
const StepInterval = 50 * time.Millisecond

// Config configures one simulated robot.
type Config struct {
	RobotID         string
	DisplayName     string
	VehicleType     urpv1.VehicleType
	Home            geo.Point
	HomeAltitudeMSL float64
	InitialHeading  float64 // degrees
	InitialBattery  float64 // percent; 0 = 100
	Seed            uint64

	// Simulated shore power / charging dock: while disarmed and stationary
	// (UAV: landed) the battery charges at ChargeRate %/s up to ChargeLimit.
	// Keeps a long-running dev fleet usable instead of draining to 0 %.
	ChargeRate  float64 // %/s; 0 = never charges
	ChargeLimit float64 // percent; 0 = 100

	// Fault injection.
	GPSDropoutEvery    time.Duration // 0 = never
	GPSDropoutDuration time.Duration
	// Water current for USV (m/s, ENU).
	CurrentEast, CurrentNorth float64
}

// Sim is a simulated robot.
type Sim struct {
	// operating is the web-selected operating mode (guarded by mu).
	operating urpv1.OperatingMode
	cfg       Config
	prof      profile
	caps      *urpv1.CapabilitySet
	ident     *urpv1.RobotIdentity
	events    chan adapter.Event
	rng       *rand.Rand
	mu        sync.Mutex
	t         float64 // simulated seconds since start
	e, n, u   float64 // ENU position relative to home (m)
	yaw       float64 // ENU yaw (rad)
	vx, vy    float64 // body FLU velocity (m/s)
	vz, wz    float64
	cmd       struct{ x, y, z, wz float64 }

	mode     string
	armed    bool
	battery  float64
	landed   bool
	takeoffZ float64
	estop    bool

	mission      *urpv1.Mission
	uploadID     string
	missionState urpv1.MissionRunState
	idx          int
	holdUntil    float64
}

// New creates a simulator. VehicleType must be UGV, USV or UAV.
func New(cfg Config) (*Sim, error) {
	p, ok := profiles[cfg.VehicleType]
	if !ok {
		return nil, fmt.Errorf("unsupported vehicle type %s", cfg.VehicleType)
	}
	if err := urp.CheckRobotID(cfg.RobotID); err != nil {
		return nil, err
	}
	if cfg.InitialBattery <= 0 || cfg.InitialBattery > 100 {
		cfg.InitialBattery = 100
	}
	if cfg.ChargeLimit <= 0 || cfg.ChargeLimit > 100 {
		cfg.ChargeLimit = 100
	}
	if cfg.DisplayName == "" {
		cfg.DisplayName = cfg.RobotID + " (sim)"
	}
	s := &Sim{
		cfg: cfg, prof: p, caps: p.capabilities(),
		ident: &urpv1.RobotIdentity{
			RobotId: cfg.RobotID, DisplayName: cfg.DisplayName, VehicleType: cfg.VehicleType, Model: p.model,
			AdapterName: "simulator", AdapterVersion: agent.Version, FirmwareVersion: "sim", AgentVersion: agent.Version,
			MinProtocol: urp.SchemaVersion, MaxProtocol: urp.SchemaVersion, Simulated: true,
		},
		events:  make(chan adapter.Event, 64),
		rng:     rand.New(rand.NewPCG(cfg.Seed, cfg.Seed^0x9e3779b97f4a7c15)),
		yaw:     urp.HeadingToENUYaw(cfg.InitialHeading),
		mode:    ModeHold,
		battery: cfg.InitialBattery,
		landed:  cfg.VehicleType == urpv1.VehicleType_VEHICLE_TYPE_UAV,
	}
	return s, nil
}

func (s *Sim) isUAV() bool { return s.cfg.VehicleType == urpv1.VehicleType_VEHICLE_TYPE_UAV }

// Identity implements adapter.Adapter.
func (s *Sim) Identity() *urpv1.RobotIdentity { return s.ident }

// Capabilities implements adapter.Adapter.
func (s *Sim) Capabilities() *urpv1.CapabilitySet { return s.caps }

// Events implements adapter.Adapter.
func (s *Sim) Events() <-chan adapter.Event { return s.events }

// Run implements adapter.Adapter.
func (s *Sim) Run(ctx context.Context) error {
	t := time.NewTicker(StepInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			s.Step(StepInterval.Seconds())
		}
	}
}

func (s *Sim) emit(sev urpv1.Severity, cat urpv1.EventCategory, code, msg string, attrs map[string]string) {
	select {
	case s.events <- adapter.Event{Severity: sev, Category: cat, Code: code, Message: msg, Attributes: attrs}:
	default: // never block the physics loop
	}
}

func (s *Sim) missionAttrs() map[string]string {
	if s.mission == nil {
		return nil
	}
	return map[string]string{"mission_id": s.mission.GetMissionId(), "version": fmt.Sprint(s.mission.GetVersion()), "upload_id": s.uploadID}
}

func clamp(v, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, v)) }

// approach moves v toward target with first-order response and accel limit.
func (s *Sim) approach(v, target, dt float64) float64 {
	step := (target - v) * math.Min(1, dt/s.prof.tau)
	lim := s.prof.accel * dt
	return v + clamp(step, -lim, lim)
}

// Step advances the simulation by dt seconds. Exported for tests.
func (s *Sim) Step(dt float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.t += dt

	tx, ty, tz, twz := 0.0, 0.0, 0.0, 0.0
	switch s.mode {
	case s.prof.manualMode:
		tx, ty, tz, twz = s.cmd.x, s.cmd.y, s.cmd.z, s.cmd.wz
	case ModeAuto:
		tx, ty, tz, twz = s.autopilot()
	case ModeRTL:
		tx, ty, tz, twz = s.returnHome()
	case ModeTakeoff:
		tz = clamp(1.5*(s.takeoffZ-s.u)+0.3, 0.3, s.prof.maxZ)
		if s.u >= s.takeoffZ-0.3 {
			s.mode = ModeHold
			s.emit(urpv1.Severity_SEVERITY_INFO, urpv1.EventCategory_EVENT_CATEGORY_SYSTEM, "takeoff.completed", fmt.Sprintf("reached %.1f m", s.u), nil)
		}
	case ModeLand:
		tz = -clamp(0.5*s.u+0.3, 0.3, 1.0)
	}
	if !s.armed || s.estop {
		tx, ty, tz, twz = 0, 0, 0, 0
	}
	if s.isUAV() && s.landed && tz <= 0 {
		tx, ty, twz = 0, 0, 0
	}

	s.vx = s.approach(s.vx, tx, dt)
	s.vy = s.approach(s.vy, ty, dt)
	s.vz = s.approach(s.vz, tz, dt)
	s.wz = s.approach(s.wz, twz, dt)
	s.yaw = urp.NormalizeAngle(s.yaw + s.wz*dt)

	ve := s.vx*math.Cos(s.yaw) - s.vy*math.Sin(s.yaw)
	vn := s.vx*math.Sin(s.yaw) + s.vy*math.Cos(s.yaw)
	if s.cfg.VehicleType == urpv1.VehicleType_VEHICLE_TYPE_USV {
		ve += s.cfg.CurrentEast
		vn += s.cfg.CurrentNorth
	}
	s.e += ve * dt
	s.n += vn * dt
	if s.isUAV() {
		s.u += s.vz * dt
		if s.u <= 0 {
			s.u, s.vz = 0, 0
			if !s.landed && s.mode == ModeLand || (!s.landed && tz <= 0 && s.mode != ModeTakeoff) {
				s.touchdown()
			}
		} else if s.u > 0.2 {
			s.landed = false
		}
	}

	speed := math.Hypot(s.vx, s.vy)
	if s.charging(speed) {
		if s.battery < s.cfg.ChargeLimit {
			s.battery = math.Min(s.cfg.ChargeLimit, s.battery+s.cfg.ChargeRate*dt)
		}
		return
	}
	s.battery = math.Max(0, s.battery-(s.prof.drainIdle+s.prof.drainPerMps*speed)*dt)
	if s.battery == 0 && s.armed && s.mode != ModeHold && s.mode != ModeLand {
		s.mode = ModeHold
		if s.isUAV() && !s.landed {
			s.mode = ModeLand
		}
		s.emit(urpv1.Severity_SEVERITY_CRITICAL, urpv1.EventCategory_EVENT_CATEGORY_SAFETY, "battery.depleted", "battery depleted; local failsafe engaged", nil)
	}
}

// charging reports whether the vehicle sits on the simulated charger.
func (s *Sim) charging(speed float64) bool {
	if s.cfg.ChargeRate <= 0 || s.armed || speed > 0.05 {
		return false
	}
	return !s.isUAV() || s.landed
}

func (s *Sim) touchdown() {
	s.landed = true
	s.armed = false
	s.mode = ModeHold
	s.emit(urpv1.Severity_SEVERITY_INFO, urpv1.EventCategory_EVENT_CATEGORY_SYSTEM, "landed", "vehicle landed and disarmed", nil)
	if s.missionState == urpv1.MissionRunState_MISSION_RUN_STATE_ACTIVE && s.mission != nil &&
		s.idx >= len(s.mission.GetItems())-1 {
		s.finishMission(urpv1.MissionRunState_MISSION_RUN_STATE_COMPLETED, "mission.completed", "mission completed")
	}
}

// steer returns body velocities to reach ENU target (te, tn).
func (s *Sim) steer(te, tn, speed float64) (vx, vy, wz, dist float64) {
	de, dn := te-s.e, tn-s.n
	dist = math.Hypot(de, dn)
	desired := math.Atan2(dn, de)
	errYaw := urp.NormalizeAngle(desired - s.yaw)
	wz = clamp(2*errYaw, -s.prof.maxYawRate, s.prof.maxYawRate)
	speed = math.Min(math.Min(speed, s.prof.maxX), 0.5*dist+0.2)
	vx = speed * math.Max(0, math.Cos(errYaw))
	if s.isUAV() { // multirotors translate without turning first
		vx = speed * math.Cos(errYaw)
		vy = clamp(speed*math.Sin(errYaw), -s.prof.maxY, s.prof.maxY)
	}
	return vx, vy, wz, dist
}

func (s *Sim) climb(target float64) float64 {
	return clamp(1.0*(target-s.u), -s.prof.maxZ, s.prof.maxZ)
}

func (s *Sim) itemTarget(it *urpv1.MissionItem) (e, n float64) {
	return geo.ToENU(s.cfg.Home, geo.Point{Lat: it.GetPosition().GetLatitudeDeg(), Lng: it.GetPosition().GetLongitudeDeg()})
}

func (s *Sim) legSpeed(it *urpv1.MissionItem) float64 {
	if v := it.GetSpeedMps(); v > 0 {
		return v
	}
	if v := s.mission.GetDefaults().GetSpeedMps(); v > 0 {
		return v
	}
	return s.prof.cruise
}

func (s *Sim) acceptance(it *urpv1.MissionItem) float64 {
	if v := it.GetAcceptanceRadiusM(); v > 0 {
		return v
	}
	if v := s.mission.GetDefaults().GetAcceptanceRadiusM(); v > 0 {
		return v
	}
	return s.prof.accept
}

func (s *Sim) autopilot() (vx, vy, vz, wz float64) {
	if s.mission == nil || s.missionState != urpv1.MissionRunState_MISSION_RUN_STATE_ACTIVE {
		return 0, 0, 0, 0
	}
	items := s.mission.GetItems()
	if s.idx >= len(items) {
		s.finishMission(urpv1.MissionRunState_MISSION_RUN_STATE_COMPLETED, "mission.completed", "mission completed")
		return 0, 0, 0, 0
	}
	it := items[s.idx]
	switch it.GetKind() {
	case urpv1.MissionItemKind_MISSION_ITEM_KIND_TAKEOFF:
		alt := it.GetPosition().GetAltitudeM()
		vz = clamp(1.5*(alt-s.u)+0.3, 0.3, s.prof.maxZ)
		if s.u >= alt-0.5 {
			s.advance()
		}
		return 0, 0, vz, 0
	case urpv1.MissionItemKind_MISSION_ITEM_KIND_RETURN_HOME:
		var dist float64
		vx, vy, wz, dist = s.steer(0, 0, s.legSpeed(it))
		if s.isUAV() {
			vz = s.climb(math.Max(s.u, 10))
		}
		if dist <= s.acceptance(it) {
			s.advance()
		}
		return vx, vy, vz, wz
	case urpv1.MissionItemKind_MISSION_ITEM_KIND_LAND:
		te, tn := s.itemTarget(it)
		var dist float64
		vx, vy, wz, dist = s.steer(te, tn, s.legSpeed(it))
		if dist <= s.acceptance(it) {
			vx, vy, wz = 0, 0, 0
			vz = -clamp(0.5*s.u+0.3, 0.3, 1.0)
		}
		return vx, vy, vz, wz
	default: // WAYPOINT, LOITER
		te, tn := s.itemTarget(it)
		if s.isUAV() {
			vz = s.climb(it.GetPosition().GetAltitudeM())
		}
		if s.holdUntil > 0 {
			if s.t >= s.holdUntil {
				s.holdUntil = 0
				s.advance()
			}
			return 0, 0, vz, 0
		}
		var dist float64
		vx, vy, wz, dist = s.steer(te, tn, s.legSpeed(it))
		if dist <= s.acceptance(it) {
			if it.GetHoldS() > 0 {
				s.holdUntil = s.t + it.GetHoldS()
				return 0, 0, vz, 0
			}
			s.advance()
		}
		return vx, vy, vz, wz
	}
}

func (s *Sim) advance() {
	s.idx++
	if s.idx >= len(s.mission.GetItems()) {
		s.finishMission(urpv1.MissionRunState_MISSION_RUN_STATE_COMPLETED, "mission.completed", "mission completed")
		return
	}
	attrs := s.missionAttrs()
	attrs["index"] = fmt.Sprint(s.idx)
	s.emit(urpv1.Severity_SEVERITY_INFO, urpv1.EventCategory_EVENT_CATEGORY_MISSION, "mission.item_reached", fmt.Sprintf("advancing to item %d", s.idx), attrs)
}

func (s *Sim) finishMission(state urpv1.MissionRunState, code, msg string) {
	if s.missionState != urpv1.MissionRunState_MISSION_RUN_STATE_ACTIVE && s.missionState != urpv1.MissionRunState_MISSION_RUN_STATE_PAUSED {
		return
	}
	s.missionState = state
	s.holdUntil = 0
	if s.mode == ModeAuto {
		s.mode = ModeHold
	}
	sev := urpv1.Severity_SEVERITY_INFO
	if state == urpv1.MissionRunState_MISSION_RUN_STATE_FAILED {
		sev = urpv1.Severity_SEVERITY_ERROR
	}
	s.emit(sev, urpv1.EventCategory_EVENT_CATEGORY_MISSION, code, msg, s.missionAttrs())
}

func (s *Sim) returnHome() (vx, vy, vz, wz float64) {
	var dist float64
	vx, vy, wz, dist = s.steer(0, 0, s.prof.cruise)
	if s.isUAV() {
		vz = s.climb(math.Max(s.u, 10))
	}
	if dist <= s.prof.accept {
		if s.isUAV() {
			s.mode = ModeLand
		} else {
			s.mode = ModeHold
		}
		s.emit(urpv1.Severity_SEVERITY_INFO, urpv1.EventCategory_EVENT_CATEGORY_SYSTEM, "rtl.arrived", "arrived at home", nil)
	}
	return vx, vy, vz, wz
}

// ApplySetpoint implements adapter.Adapter.
func (s *Sim) ApplySetpoint(sp *urpv1.VelocitySetpoint) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case !s.armed:
		return errors.New("vehicle disarmed")
	case s.isUAV() && s.landed:
		return errors.New("on ground: use TAKEOFF first")
	case s.mode != s.prof.manualMode:
		return fmt.Errorf("mode %s does not accept setpoints", s.mode)
	}
	l, a := sp.GetLinearMps(), sp.GetAngularRadps()
	s.cmd.x, s.cmd.y, s.cmd.z, s.cmd.wz = l.GetX(), l.GetY(), l.GetZ(), a.GetZ()
	return nil
}

// Hold implements adapter.Adapter: zero the command and stop autonomy.
func (s *Sim) Hold(reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cmd.x, s.cmd.y, s.cmd.z, s.cmd.wz = 0, 0, 0, 0
	if s.mode == ModeLand || s.mode == ModeTakeoff {
		return // never interrupt a landing/takeoff to hover
	}
	if s.missionState == urpv1.MissionRunState_MISSION_RUN_STATE_ACTIVE {
		s.missionState = urpv1.MissionRunState_MISSION_RUN_STATE_PAUSED
		s.emit(urpv1.Severity_SEVERITY_WARNING, urpv1.EventCategory_EVENT_CATEGORY_MISSION, "mission.paused", "paused: "+reason, s.missionAttrs())
	}
	s.mode = ModeHold
}

// StoreMission implements adapter.Adapter.
func (s *Sim) StoreMission(m *urpv1.Mission, uploadID string) (string, error) {
	sum := urp.MissionChecksum(m)
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.missionState == urpv1.MissionRunState_MISSION_RUN_STATE_ACTIVE:
		return "", errors.New("a mission is active; abort it first")
	case m.GetVehicleType() != s.cfg.VehicleType:
		return "", fmt.Errorf("mission is for %s", m.GetVehicleType())
	case len(m.GetItems()) == 0 || len(m.GetItems()) > int(s.caps.GetMissions().GetMaxItems()):
		return "", fmt.Errorf("item count %d out of range", len(m.GetItems()))
	case sum != m.GetChecksum():
		return sum, errors.New("checksum mismatch: mission corrupted in transit")
	}
	for i, it := range m.GetItems() {
		if !slices.Contains(s.prof.missionKinds, it.GetKind()) {
			return "", fmt.Errorf("item %d: %s not supported", i, it.GetKind())
		}
	}
	s.mission, s.uploadID, s.idx, s.holdUntil = m, uploadID, 0, 0
	s.missionState = urpv1.MissionRunState_MISSION_RUN_STATE_UPLOADED
	return sum, nil
}

// Execute implements adapter.Adapter.
func (s *Sim) Execute(_ context.Context, env *urpv1.CommandEnvelope) adapter.Result {
	s.mu.Lock()
	defer s.mu.Unlock()
	pre := func(format string, args ...any) adapter.Result {
		return adapter.Rejected(urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED, fmt.Sprintf(format, args...))
	}
	switch c := env.GetCommand().(type) {
	case *urpv1.CommandEnvelope_StopMotion, *urpv1.CommandEnvelope_Hold:
		s.cmd.x, s.cmd.y, s.cmd.z, s.cmd.wz = 0, 0, 0, 0
		if s.missionState == urpv1.MissionRunState_MISSION_RUN_STATE_ACTIVE {
			s.missionState = urpv1.MissionRunState_MISSION_RUN_STATE_PAUSED
			s.emit(urpv1.Severity_SEVERITY_INFO, urpv1.EventCategory_EVENT_CATEGORY_MISSION, "mission.paused", "paused by operator", s.missionAttrs())
		}
		if s.mode != ModeLand {
			s.mode = ModeHold
		}
		return adapter.Applied("holding")
	case *urpv1.CommandEnvelope_SetMode:
		switch m := c.SetMode.GetMode(); {
		case !slices.Contains(s.prof.modes, m):
			return adapter.Rejected(urpv1.RejectReason_REJECT_REASON_NOT_SUPPORTED, "unknown mode "+m)
		case m == ModeAuto:
			return pre("use MISSION_START / MISSION_RESUME to enter AUTO")
		case m == ModeTakeoff || m == ModeLand:
			return pre("use the TAKEOFF / LAND commands")
		case m == ModeRTL && !s.armed:
			return pre("vehicle disarmed")
		case s.isUAV() && m == s.prof.manualMode && s.landed:
			return pre("on ground: take off first")
		default:
			if s.missionState == urpv1.MissionRunState_MISSION_RUN_STATE_ACTIVE {
				s.missionState = urpv1.MissionRunState_MISSION_RUN_STATE_PAUSED
				s.emit(urpv1.Severity_SEVERITY_INFO, urpv1.EventCategory_EVENT_CATEGORY_MISSION, "mission.paused", "paused by mode change", s.missionAttrs())
			}
			s.cmd.x, s.cmd.y, s.cmd.z, s.cmd.wz = 0, 0, 0, 0
			s.mode = m
			return adapter.Applied("mode " + m)
		}
	case *urpv1.CommandEnvelope_SetOperatingMode:
		switch m := c.SetOperatingMode.GetMode(); m {
		case urpv1.OperatingMode_OPERATING_MODE_MISSION:
			s.operating = m
			return adapter.Applied("Mission mode")
		case urpv1.OperatingMode_OPERATING_MODE_IDLE, urpv1.OperatingMode_OPERATING_MODE_AI:
			// IDLE: nobody drives autonomously. AI: the robot's AI stack
			// drives, never the stored mission. Either way a running mission pauses.
			if s.missionState == urpv1.MissionRunState_MISSION_RUN_STATE_ACTIVE {
				s.missionState = urpv1.MissionRunState_MISSION_RUN_STATE_PAUSED
				s.cmd.x, s.cmd.y, s.cmd.z, s.cmd.wz = 0, 0, 0, 0
				if s.mode != ModeLand {
					s.mode = ModeHold
				}
				s.emit(urpv1.Severity_SEVERITY_INFO, urpv1.EventCategory_EVENT_CATEGORY_MISSION, "mission.paused", "paused: operating mode "+operatingName(m), s.missionAttrs())
			}
			s.operating = m
			return adapter.Applied(operatingName(m) + " mode")
		default:
			return adapter.Rejected(urpv1.RejectReason_REJECT_REASON_INVALID, "manual mode is selected on the RC")
		}
	case *urpv1.CommandEnvelope_Arm:
		switch {
		case s.armed:
			return adapter.Applied("already armed")
		case s.battery < 10:
			return pre("battery %.0f%% below 10%%", s.battery)
		case s.isUAV() && !s.landed:
			return pre("not on ground")
		}
		s.armed = true
		return adapter.Applied("armed")
	case *urpv1.CommandEnvelope_Disarm:
		if s.isUAV() && !s.landed {
			return pre("cannot disarm in flight")
		}
		s.armed, s.mode = false, ModeHold
		s.cmd.x, s.cmd.y, s.cmd.z, s.cmd.wz = 0, 0, 0, 0
		return adapter.Applied("disarmed")
	case *urpv1.CommandEnvelope_MissionStart:
		ms := c.MissionStart
		switch {
		case s.mission == nil:
			return pre("no mission stored")
		case ms.GetMissionId() != s.mission.GetMissionId() || ms.GetVersion() != s.mission.GetVersion():
			return pre("stored mission is %s@%d", s.mission.GetMissionId(), s.mission.GetVersion())
		case ms.GetChecksum() != s.mission.GetChecksum():
			return pre("checksum does not match stored mission")
		case !s.armed:
			return pre("vehicle disarmed")
		case s.missionState == urpv1.MissionRunState_MISSION_RUN_STATE_ACTIVE:
			return pre("mission already active")
		case s.isUAV() && s.landed && s.mission.GetItems()[0].GetKind() != urpv1.MissionItemKind_MISSION_ITEM_KIND_TAKEOFF:
			return pre("on ground and first item is not TAKEOFF")
		}
		s.idx, s.holdUntil = 0, 0
		s.missionState = urpv1.MissionRunState_MISSION_RUN_STATE_ACTIVE
		s.mode = ModeAuto
		s.emit(urpv1.Severity_SEVERITY_INFO, urpv1.EventCategory_EVENT_CATEGORY_MISSION, "mission.started", "mission started", s.missionAttrs())
		return adapter.Applied("mission started")
	case *urpv1.CommandEnvelope_MissionPause:
		if s.missionState != urpv1.MissionRunState_MISSION_RUN_STATE_ACTIVE {
			return pre("no active mission")
		}
		s.missionState, s.mode = urpv1.MissionRunState_MISSION_RUN_STATE_PAUSED, ModeHold
		s.emit(urpv1.Severity_SEVERITY_INFO, urpv1.EventCategory_EVENT_CATEGORY_MISSION, "mission.paused", "paused by operator", s.missionAttrs())
		return adapter.Applied("mission paused")
	case *urpv1.CommandEnvelope_MissionResume:
		switch {
		case s.missionState != urpv1.MissionRunState_MISSION_RUN_STATE_PAUSED:
			return pre("no paused mission")
		case !s.armed:
			return pre("vehicle disarmed")
		}
		s.missionState, s.mode = urpv1.MissionRunState_MISSION_RUN_STATE_ACTIVE, ModeAuto
		s.emit(urpv1.Severity_SEVERITY_INFO, urpv1.EventCategory_EVENT_CATEGORY_MISSION, "mission.resumed", "mission resumed", s.missionAttrs())
		return adapter.Applied("mission resumed")
	case *urpv1.CommandEnvelope_MissionAbort:
		if s.missionState != urpv1.MissionRunState_MISSION_RUN_STATE_ACTIVE && s.missionState != urpv1.MissionRunState_MISSION_RUN_STATE_PAUSED {
			return pre("no active mission")
		}
		s.finishMission(urpv1.MissionRunState_MISSION_RUN_STATE_ABORTED, "mission.aborted", "aborted by operator")
		s.mode = ModeHold
		return adapter.Applied("mission aborted")
	case *urpv1.CommandEnvelope_ReturnHome:
		if !s.armed {
			return pre("vehicle disarmed")
		}
		if s.missionState == urpv1.MissionRunState_MISSION_RUN_STATE_ACTIVE {
			s.missionState = urpv1.MissionRunState_MISSION_RUN_STATE_PAUSED
		}
		s.mode = ModeRTL
		return adapter.Applied("returning home")
	case *urpv1.CommandEnvelope_Takeoff:
		switch {
		case !s.isUAV():
			return adapter.Rejected(urpv1.RejectReason_REJECT_REASON_NOT_SUPPORTED, "not an aerial vehicle")
		case !s.armed:
			return pre("vehicle disarmed")
		case !s.landed:
			return pre("already airborne")
		}
		s.takeoffZ = c.Takeoff.GetAltitudeRelHomeM()
		s.mode = ModeTakeoff
		return adapter.Applied(fmt.Sprintf("taking off to %.1f m", s.takeoffZ))
	case *urpv1.CommandEnvelope_Land:
		if !s.isUAV() {
			return adapter.Rejected(urpv1.RejectReason_REJECT_REASON_NOT_SUPPORTED, "not an aerial vehicle")
		}
		if s.landed {
			return adapter.Applied("already on ground")
		}
		s.mode = ModeLand
		return adapter.Applied("landing")
	}
	return adapter.Rejected(urpv1.RejectReason_REJECT_REASON_NOT_SUPPORTED, "unsupported command")
}

// SetEstop toggles the simulated emergency stop (tests / fault injection).
func (s *Sim) SetEstop(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.estop = on
	if on {
		s.cmd.x, s.cmd.y, s.cmd.z, s.cmd.wz = 0, 0, 0, 0
		s.emit(urpv1.Severity_SEVERITY_CRITICAL, urpv1.EventCategory_EVENT_CATEGORY_SAFETY, "estop.engaged", "emergency stop engaged", nil)
	}
}

func (s *Sim) gpsValid() bool {
	if s.cfg.GPSDropoutEvery <= 0 {
		return true
	}
	period := s.cfg.GPSDropoutEvery.Seconds()
	return math.Mod(s.t, period) < period-s.cfg.GPSDropoutDuration.Seconds()
}

// State implements adapter.Adapter.
func (s *Sim) State() *urpv1.RobotState {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := geo.OffsetENU(s.cfg.Home, s.e+s.rng.NormFloat64()*0.05, s.n+s.rng.NormFloat64()*0.05)
	heading := urp.ENUYawToHeading(s.yaw)
	ve := s.vx*math.Cos(s.yaw) - s.vy*math.Sin(s.yaw)
	vn := s.vx*math.Sin(s.yaw) + s.vy*math.Cos(s.yaw)
	gs := math.Hypot(ve, vn)
	course := heading
	if gs > 0.05 {
		course = urp.ENUYawToHeading(math.Atan2(vn, ve))
	}
	st := &urpv1.RobotState{
		Position: &urpv1.GeoPosition{
			LatitudeDeg: p.Lat, LongitudeDeg: p.Lng, AltitudeM: s.cfg.HomeAltitudeMSL + s.u,
			AltitudeReference: urpv1.AltitudeReference_ALTITUDE_REFERENCE_MSL, HorizontalAccuracyM: 0.5, VerticalAccuracyM: 1.0,
		},
		PositionValid:            s.gpsValid(),
		HeadingDeg:               heading,
		Attitude:                 urp.YawToQuaternion(s.yaw),
		AttitudeEulerDeg:         &urpv1.Vector3{X: 0, Y: 0, Z: heading},
		LinearVelocityBodyMps:    &urpv1.Vector3{X: s.vx, Y: s.vy, Z: s.vz},
		AngularVelocityBodyRadps: &urpv1.Vector3{Z: s.wz},
		GroundSpeedMps:           gs,
		CourseDeg:                course,
		Battery: &urpv1.BatteryState{
			Percent: s.battery, VoltageV: 22.2 + 3.0*s.battery/100, CurrentA: 2 + 8*math.Hypot(s.vx, s.vy),
			RemainingS: s.battery / s.prof.drainIdle, Availability: urpv1.Availability_AVAILABILITY_AVAILABLE,
		},
		Mode:    &urpv1.ModeState{Mode: s.mode, Armed: s.armed, OperatingMode: s.operatingMode()},
		Control: &urpv1.ControlStatus{EstopEngaged: s.estop},
		Quality: urpv1.DataQuality_DATA_QUALITY_SIMULATED,
	}
	if st.PositionValid {
		st.Satellites = 14
	}
	if s.mode == ModeAuto || s.mode == ModeRTL || s.mode == ModeTakeoff || s.mode == ModeLand {
		st.Control.Source = urpv1.ControlSource_CONTROL_SOURCE_AUTONOMOUS
	}
	if s.mission != nil {
		mp := &urpv1.MissionProgress{
			MissionId: s.mission.GetMissionId(), Version: s.mission.GetVersion(), Checksum: s.mission.GetChecksum(),
			State: s.missionState, CurrentIndex: uint32(s.idx), TotalItems: uint32(len(s.mission.GetItems())),
		}
		if s.idx < len(s.mission.GetItems()) {
			it := s.mission.GetItems()[s.idx]
			if it.GetKind() != urpv1.MissionItemKind_MISSION_ITEM_KIND_RETURN_HOME {
				te, tn := s.itemTarget(it)
				mp.DistanceToNextM = math.Hypot(te-s.e, tn-s.n)
			} else {
				mp.DistanceToNextM = math.Hypot(s.e, s.n)
			}
		}
		st.Mission = mp
	} else {
		st.Mission = &urpv1.MissionProgress{State: urpv1.MissionRunState_MISSION_RUN_STATE_IDLE}
	}
	switch s.cfg.VehicleType {
	case urpv1.VehicleType_VEHICLE_TYPE_UGV:
		const track = 0.5
		st.Vehicle = &urpv1.RobotState_Ugv{Ugv: &urpv1.UgvState{LeftWheelMps: s.vx - s.wz*track/2, RightWheelMps: s.vx + s.wz*track/2}}
	case urpv1.VehicleType_VEHICLE_TYPE_USV:
		// Clearance to a fixed simulated buoy 60 m north-east of home.
		st.Vehicle = &urpv1.RobotState_Usv{Usv: &urpv1.UsvState{
			SurgeMps: s.vx, SwayMps: s.vy, YawRateRadps: s.wz,
			ClearanceM: math.Hypot(42-s.e, 42-s.n), ClearanceAvailability: urpv1.Availability_AVAILABILITY_AVAILABLE,
		}}
	case urpv1.VehicleType_VEHICLE_TYPE_UAV:
		ls := urpv1.LandedState_LANDED_STATE_IN_AIR
		switch {
		case s.landed:
			ls = urpv1.LandedState_LANDED_STATE_ON_GROUND
		case s.mode == ModeTakeoff:
			ls = urpv1.LandedState_LANDED_STATE_TAKING_OFF
		case s.mode == ModeLand:
			ls = urpv1.LandedState_LANDED_STATE_LANDING
		}
		st.Vehicle = &urpv1.RobotState_Uav{Uav: &urpv1.UavState{AltitudeRelHomeM: s.u, ClimbRateMps: s.vz, AirspeedMps: gs, LandedState: ls}}
	}
	return st
}

// Health implements adapter.Adapter.
func (s *Sim) Health() *urpv1.HealthReport {
	s.mu.Lock()
	defer s.mu.Unlock()
	gps := urpv1.Availability_AVAILABILITY_AVAILABLE
	if !s.gpsValid() {
		gps = urpv1.Availability_AVAILABILITY_TEMPORARILY_UNAVAILABLE
	}
	h := &urpv1.HealthReport{
		CpuPercent:    20 + 10*math.Sin(s.t/30) + s.rng.Float64()*3,
		MemoryPercent: 35 + s.rng.Float64()*2,
		TemperatureC:  45 + 5*math.Hypot(s.vx, s.vy),
		Link:          &urpv1.LinkMetrics{LinkType: "sim"},
		Adapters:      []*urpv1.AdapterStatus{{Name: "simulator", Healthy: true, Message: s.prof.model}},
		Sensors: []*urpv1.SensorHealth{
			{SensorId: "gps", Availability: gps, RateHz: 10},
			{SensorId: "imu", Availability: urpv1.Availability_AVAILABILITY_AVAILABLE, RateHz: 10},
		},
	}
	for _, c := range s.prof.cameras {
		h.Sensors = append(h.Sensors, &urpv1.SensorHealth{SensorId: c.GetCameraId(), Availability: urpv1.Availability_AVAILABILITY_AVAILABLE, RateHz: float64(c.GetFps())})
	}
	return h
}

// operatingMode: the simulator has no RC, so it is what the web selected.
func (s *Sim) operatingMode() urpv1.OperatingMode {
	if s.operating == urpv1.OperatingMode_OPERATING_MODE_UNSPECIFIED {
		return urpv1.OperatingMode_OPERATING_MODE_IDLE
	}
	return s.operating
}

// operatingName is the short name used in mode-change messages.
func operatingName(m urpv1.OperatingMode) string {
	if m == urpv1.OperatingMode_OPERATING_MODE_AI {
		return "AI"
	}
	return "Idle"
}
