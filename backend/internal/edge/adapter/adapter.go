// Package adapter defines the contract between the edge agent and a robot
// integration (simulator, MAVLink autopilot, ROS 2 bridge, custom firmware).
//
// The agent owns networking, identity, lease/expiry/sequence checks and the
// watchdog. An adapter only translates between URP and the robot and keeps
// the robot's own local safety (it never relies on the network to be safe).
package adapter

import (
	"context"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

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
