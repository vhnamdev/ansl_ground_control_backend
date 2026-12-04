// Per-vehicle simulator profiles: limits, modes, cameras and mission kinds.

package simulator

import (
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

// Vehicle modes used by the simulator. Real adapters expose their
// autopilot's own mode names; the UI must not hard-code these.
const (
	ModeManual   = "MANUAL"
	ModeOffboard = "OFFBOARD"
	ModeHold     = "HOLD"
	ModeAuto     = "AUTO"
	ModeRTL      = "RTL"
	ModeTakeoff  = "TAKEOFF"
	ModeLand     = "LAND"
)

// profile describes one simulated vehicle class.
type profile struct {
	model        string
	maxX, maxY   float64 // m/s body forward / lateral
	maxZ         float64 // m/s vertical (UAV)
	maxYawRate   float64 // rad/s
	accel        float64 // m/s^2
	tau          float64 // velocity response time constant, s
	manualMode   string
	modes        []string
	missionKinds []urpv1.MissionItemKind
	cameras      []*urpv1.CameraDescriptor
	extraCmds    []urpv1.CommandKind
	drainIdle    float64 // battery %/s at rest
	drainPerMps  float64 // extra battery %/s per m/s
	cruise       float64 // default mission speed
	accept       float64 // default acceptance radius
}

var profiles = map[urpv1.VehicleType]profile{
	urpv1.VehicleType_VEHICLE_TYPE_UGV: {
		model: "sim-diffdrive-ugv", maxX: 2.0, maxY: 0, maxYawRate: 1.5, accel: 1.5, tau: 0.3,
		manualMode: ModeManual, modes: []string{ModeManual, ModeHold, ModeAuto, ModeRTL},
		missionKinds: []urpv1.MissionItemKind{urpv1.MissionItemKind_MISSION_ITEM_KIND_WAYPOINT, urpv1.MissionItemKind_MISSION_ITEM_KIND_LOITER, urpv1.MissionItemKind_MISSION_ITEM_KIND_RETURN_HOME},
		cameras: []*urpv1.CameraDescriptor{
			{CameraId: "front", Name: "Front camera", Width: 1280, Height: 720, Fps: 30, Codec: "h264", FrameId: "camera_front"},
			{CameraId: "rear", Name: "Rear camera", Width: 640, Height: 480, Fps: 15, Codec: "h264", FrameId: "camera_rear"},
		},
		drainIdle: 0.004, drainPerMps: 0.01, cruise: 1.0, accept: 1.0,
	},
	urpv1.VehicleType_VEHICLE_TYPE_USV: {
		model: "sim-twin-hull-usv", maxX: 3.0, maxY: 0.5, maxYawRate: 0.8, accel: 0.6, tau: 1.2,
		manualMode: ModeManual, modes: []string{ModeManual, ModeHold, ModeAuto, ModeRTL},
		missionKinds: []urpv1.MissionItemKind{urpv1.MissionItemKind_MISSION_ITEM_KIND_WAYPOINT, urpv1.MissionItemKind_MISSION_ITEM_KIND_LOITER, urpv1.MissionItemKind_MISSION_ITEM_KIND_RETURN_HOME},
		cameras: []*urpv1.CameraDescriptor{
			{CameraId: "front", Name: "Bow camera", Width: 1280, Height: 720, Fps: 25, Codec: "h264", FrameId: "camera_bow"},
		},
		drainIdle: 0.003, drainPerMps: 0.008, cruise: 1.5, accept: 3.0,
	},
	urpv1.VehicleType_VEHICLE_TYPE_UAV: {
		model: "sim-quadrotor-uav", maxX: 5.0, maxY: 5.0, maxZ: 2.0, maxYawRate: 1.0, accel: 3.0, tau: 0.4,
		manualMode: ModeOffboard, modes: []string{ModeOffboard, ModeHold, ModeAuto, ModeRTL, ModeTakeoff, ModeLand},
		missionKinds: []urpv1.MissionItemKind{urpv1.MissionItemKind_MISSION_ITEM_KIND_WAYPOINT, urpv1.MissionItemKind_MISSION_ITEM_KIND_LOITER,
			urpv1.MissionItemKind_MISSION_ITEM_KIND_TAKEOFF, urpv1.MissionItemKind_MISSION_ITEM_KIND_LAND, urpv1.MissionItemKind_MISSION_ITEM_KIND_RETURN_HOME},
		cameras: []*urpv1.CameraDescriptor{
			{CameraId: "gimbal", Name: "Gimbal camera", Width: 1920, Height: 1080, Fps: 30, Codec: "h264", FrameId: "camera_gimbal"},
		},
		extraCmds: []urpv1.CommandKind{urpv1.CommandKind_COMMAND_KIND_TAKEOFF, urpv1.CommandKind_COMMAND_KIND_LAND},
		drainIdle: 0.01, drainPerMps: 0.02, cruise: 5.0, accept: 2.0,
	},
	urpv1.VehicleType_VEHICLE_TYPE_QUADRUPED: {
		model: "sim-quadruped", maxX: 1.0, maxY: 0.5, maxYawRate: 1.0, accel: 0.8, tau: 0.4,
		manualMode: ModeManual, modes: []string{ModeManual, ModeHold, ModeAuto, ModeRTL},
		missionKinds: []urpv1.MissionItemKind{urpv1.MissionItemKind_MISSION_ITEM_KIND_WAYPOINT, urpv1.MissionItemKind_MISSION_ITEM_KIND_LOITER, urpv1.MissionItemKind_MISSION_ITEM_KIND_RETURN_HOME},
		cameras: []*urpv1.CameraDescriptor{
			{CameraId: "front", Name: "Front camera", Width: 1280, Height: 720, Fps: 30, Codec: "h264", FrameId: "camera_front"},
		},
		drainIdle: 0.006, drainPerMps: 0.012, cruise: 0.6, accept: 1.0,
	},
}

func (p profile) capabilities() *urpv1.CapabilitySet {
	frame := urpv1.Frame_FRAME_BODY_FLU
	caps := &urpv1.CapabilitySet{
		Telemetry: []*urpv1.TelemetryCapability{
			{Kind: urpv1.TelemetryKind_TELEMETRY_KIND_GPS, NominalRateHz: 10},
			{Kind: urpv1.TelemetryKind_TELEMETRY_KIND_IMU, NominalRateHz: 10},
			{Kind: urpv1.TelemetryKind_TELEMETRY_KIND_BATTERY, NominalRateHz: 10},
			{Kind: urpv1.TelemetryKind_TELEMETRY_KIND_ODOMETRY, NominalRateHz: 10},
		},
		Cameras: p.cameras,
		Controls: []*urpv1.ControlCapability{
			{Kind: urpv1.CommandKind_COMMAND_KIND_VELOCITY_SETPOINT, Frame: frame, AllowedModes: []string{p.manualMode}, SetpointTimeoutMs: 500,
				Limits: &urpv1.VelocityLimits{MaxLinearXMps: p.maxX, MaxLinearYMps: p.maxY, MaxLinearZMps: p.maxZ, MaxAngularZRadps: p.maxYawRate}},
			{Kind: urpv1.CommandKind_COMMAND_KIND_HOLD},
			{Kind: urpv1.CommandKind_COMMAND_KIND_STOP_MOTION},
			{Kind: urpv1.CommandKind_COMMAND_KIND_SET_MODE},
			{Kind: urpv1.CommandKind_COMMAND_KIND_ARM},
			{Kind: urpv1.CommandKind_COMMAND_KIND_DISARM},
			{Kind: urpv1.CommandKind_COMMAND_KIND_MISSION_START},
			{Kind: urpv1.CommandKind_COMMAND_KIND_MISSION_PAUSE},
			{Kind: urpv1.CommandKind_COMMAND_KIND_MISSION_RESUME},
			{Kind: urpv1.CommandKind_COMMAND_KIND_MISSION_ABORT},
			{Kind: urpv1.CommandKind_COMMAND_KIND_RETURN_HOME},
			{Kind: urpv1.CommandKind_COMMAND_KIND_SET_OPERATING_MODE},
		},
		Missions: &urpv1.MissionCapability{Supported: true, ItemKinds: p.missionKinds, MaxItems: 200, Geofence: true},
		Modes:    p.modes,
	}
	for _, k := range p.extraCmds {
		caps.Controls = append(caps.Controls, &urpv1.ControlCapability{Kind: k})
	}
	return caps
}
