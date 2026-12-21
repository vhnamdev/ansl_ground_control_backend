// Package adapter defines the contract between the edge agent and a robot
// integration (simulator, MAVLink autopilot, ROS 2 bridge, custom firmware).
//
// The agent owns networking, identity, lease/expiry/sequence checks and the
// watchdog. An adapter only translates between URP and the robot and keeps
// the robot's own local safety (it never relies on the network to be safe).
package adapter

import (
	"context"
	"errors"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

var (
	ErrLogUnsupported = errors.New("vehicle log download is unsupported")
	ErrLogArmed       = errors.New("vehicle must be disarmed to access logs")
	ErrLogBusy        = errors.New("another vehicle log download is already running")
)

// VehicleLog describes one log advertised by an autopilot.
type VehicleLog struct {
	ID        uint32
	SizeBytes uint64
	Time      time.Time
}

// VehicleLogs is an optional adapter capability. DownloadLog may call write
// out of offset order and more than once for a range; consumers must use the
// offset. Implementations must abort with ErrLogArmed if arming occurs.
type VehicleLogs interface {
	// ListVehicleLogs calls onEntry (may be nil) as each entry arrives; total is the count the autopilot reports.
	ListVehicleLogs(ctx context.Context, onEntry func(entry VehicleLog, total int)) ([]VehicleLog, error)
	DownloadVehicleLog(context.Context, VehicleLog, func(offset uint64, data []byte) error) error
}

// Result is the outcome of executing a validated command.
type Result struct {
	Status  urpv1.AckStatus
	Reason  urpv1.RejectReason
	Message string
}

// Applied is the result for a command whose effect the adapter observed.
func Applied(msg string) Result {
	return Result{Status: urpv1.AckStatus_ACK_STATUS_APPLIED, Message: msg}
}

// Accepted is the result for a command handed to a controller that cannot
// confirm the effect.
func Accepted(msg string) Result {
	return Result{Status: urpv1.AckStatus_ACK_STATUS_ACCEPTED, Message: msg}
}

// Rejected is the result for a command the robot refused.
func Rejected(reason urpv1.RejectReason, msg string) Result {
	return Result{Status: urpv1.AckStatus_ACK_STATUS_REJECTED, Reason: reason, Message: msg}
}

// Event is a discrete robot event; the agent assigns id and header.
type Event struct {
	Severity   urpv1.Severity
	Category   urpv1.EventCategory
	Code       string
	Message    string
	Attributes map[string]string
}

// Adapter is implemented by every robot integration. All methods must be safe
// for concurrent use.
type Adapter interface {
	Identity() *urpv1.RobotIdentity
	Capabilities() *urpv1.CapabilitySet

	// Run drives the integration until ctx is cancelled.
	Run(ctx context.Context) error

	// State returns the latest state. The agent fills Header and Control.
	State() *urpv1.RobotState
	// Health returns diagnostics. The agent fills Header and Link.
	Health() *urpv1.HealthReport
	// Events delivers discrete events produced by the robot.
	Events() <-chan Event

	// ApplySetpoint forwards an already validated velocity setpoint.
	ApplySetpoint(sp *urpv1.VelocitySetpoint) error
	// Hold brings the vehicle to its safe hold behaviour. Called by the
	// watchdog when setpoints stop arriving or the lease is lost. Must not
	// block and must not fail silently (log on the adapter side).
	Hold(reason string)
	// Execute runs a validated discrete command (anything but setpoints).
	Execute(ctx context.Context, env *urpv1.CommandEnvelope) Result
	// StoreMission stores a mission for later execution and returns the
	// checksum computed over what was stored.
	StoreMission(m *urpv1.Mission, uploadID string) (checksum string, err error)
}

// TimedSetpoint preserves the Guard's remaining lifetime through buffered transports.
// Optional: existing adapters retain the direct ApplySetpoint path.
type TimedSetpoint interface {
	ApplyTimedSetpoint(sp *urpv1.VelocitySetpoint, validUntil time.Time) error
}

// AuthorizedSetpoint retains the identity verified by Guard through the firmware transport.
type AuthorizedSetpoint interface {
	ApplyAuthorizedSetpoint(env *urpv1.CommandEnvelope, validUntil time.Time) error
}

// ManualLease supplies only the existing Guard's validated monotonic lease.
// Neutral PX4 input-source readiness never grants nominal motion authority.
type ManualLease interface {
	SetManualLease(leaseID, operatorID string, validUntil time.Time)
}

// OnboardReverse lets the edge back the robot up on its own (no web lease or session): Begin takes the
// manual path internally and refuses while an operator manual session exists; Frame sends one setpoint
// (body FLU, yaw left-positive); End stops, ends the session and restores the previous mode (HOLD).
type OnboardReverse interface {
	ReverseBegin(ctx context.Context) error
	ReverseFrame(x, yaw float64) error
	ReverseEnd(ctx context.Context)
}

// ExternalVisionSample is one SLAM pose in the sensor's own frames: FLU world
// (x forward, y left, z up) and FLU body. Velocity is in the WORLD frame and is
// all-zero when the source does not provide a twist.
type ExternalVisionSample struct {
	StampUS      uint64     // source (ROS) time, unix microseconds
	ResetCounter uint8      // increments when the SLAM estimate restarts
	Pos          [3]float32 // m
	Quat         [4]float32 // w, x, y, z: body in world
	Vel          [3]float32 // m/s, world frame
	PosVar       float32    // m^2, NaN when unknown
	Quality      float32    // 0..100
}

// ExternalVisionOrigin is the EKF global origin (WGS84, altitude MSL metres).
type ExternalVisionOrigin struct{ Lat, Lon, AltM float64 }

// ExternalVision is implemented by adapters that can feed pose estimates to the
// autopilot. It must refuse unless the adapter was explicitly configured to send.
type ExternalVision interface {
	SendExternalVision(ExternalVisionSample) error
}

// NavigationSource is optional; the agent decides when to switch, the adapter
// verifies disarming, applies and reads back the profile, then reboots PX4.
type NavigationSource interface {
	NavigationState() NavigationState
	ApplyNavigationProfile(context.Context, string, string) error
}

type NavigationState struct {
	Profile      string // gps, slam or unknown
	GPSGoodSince time.Time
	GPSBadSince  time.Time // start of the current run of received, not-good GPS samples; zero when none
	GPSAt        time.Time // last GPS_RAW_INT of any quality; zero if none
	GPSSeen      bool      // any GPS_RAW_INT received since the adapter started
	StartedAt    time.Time // adapter start, for the no-GPS-hardware timeout
	Epoch        uint64    // changes on every autopilot reconnection/reboot
	Ready        bool      // fresh heartbeat, not switching (failed transactions may be retried)
	Armed        bool
}
