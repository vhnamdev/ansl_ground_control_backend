// Package ros2 is the ROS 2 adapter (Stage 8, NOT YET IMPLEMENTED).
//
// Architecture (plan §7.3): ROS 2 stays in its native ecosystem. A small
// rclpy/rclcpp bridge node runs next to the robot's ROS graph and talks to
// this Go adapter over a Unix domain socket using length-prefixed URP
// protobuf frames. The Go agent never links against ROS.
//
//	ROS graph  <-->  orgcs_ros_bridge (Python/C++)  <--UDS/URP-->  ros2.Adapter  <-->  Edge Agent
//
// Planned mapping (REP-103: ENU world, FLU body — matches URP natively):
//
//	sensor_msgs/NavSatFix     -> GeoPosition (status >= STATUS_FIX -> position_valid)
//	nav_msgs/Odometry         -> linear/angular body velocity, attitude
//	sensor_msgs/BatteryState  -> BatteryState
//	diagnostic_msgs/DiagnosticArray -> HealthReport.sensors
//	sensor_msgs/LaserScan / PointCloud2 -> downsampled sensor stream (Stage 9)
//	geometry_msgs/Twist (cmd_vel) <- ApplySetpoint, ONLY through the bridge's
//	                                   own rate limiter + timeout; never exposed
//	                                   to the network (plan §9.3).
//	nav2 NavigateThroughPoses action <- StoreMission + MISSION_START
//
// Safety: telemetry-only first; the bridge must not restart or reconfigure
// production nodes (plan §7.5).
package ros2

import (
	"context"
	"errors"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
)

// ErrNotImplemented is returned by Run.
var ErrNotImplemented = errors.New("ros2 adapter not implemented yet (Stage 8)")

// Config describes the bridge socket.
type Config struct {
	RobotID     string
	VehicleType urpv1.VehicleType
	SocketPath  string // e.g. /run/orgcs/ros_bridge.sock
}

// Adapter is the ROS 2 adapter skeleton.
type Adapter struct {
	cfg    Config
	events chan adapter.Event
}

var _ adapter.Adapter = (*Adapter)(nil)

// New returns the skeleton adapter.
func New(cfg Config) *Adapter { return &Adapter{cfg: cfg, events: make(chan adapter.Event)} }

// Identity implements adapter.Adapter.
func (a *Adapter) Identity() *urpv1.RobotIdentity {
	return &urpv1.RobotIdentity{RobotId: a.cfg.RobotID, VehicleType: a.cfg.VehicleType, AdapterName: "ros2", AdapterVersion: "0.0.0-skeleton"}
}

// Capabilities implements adapter.Adapter.
func (a *Adapter) Capabilities() *urpv1.CapabilitySet { return &urpv1.CapabilitySet{} }

// Run implements adapter.Adapter.
func (a *Adapter) Run(context.Context) error { return ErrNotImplemented }

// State implements adapter.Adapter.
func (a *Adapter) State() *urpv1.RobotState { return nil }

// Health implements adapter.Adapter.
func (a *Adapter) Health() *urpv1.HealthReport { return nil }

// Events implements adapter.Adapter.
func (a *Adapter) Events() <-chan adapter.Event { return a.events }

// ApplySetpoint implements adapter.Adapter.
func (a *Adapter) ApplySetpoint(*urpv1.VelocitySetpoint) error { return ErrNotImplemented }

// Hold implements adapter.Adapter.
func (a *Adapter) Hold(string) {}

// Execute implements adapter.Adapter.
func (a *Adapter) Execute(context.Context, *urpv1.CommandEnvelope) adapter.Result {
	return adapter.Rejected(urpv1.RejectReason_REJECT_REASON_NOT_SUPPORTED, ErrNotImplemented.Error())
}

// StoreMission implements adapter.Adapter.
func (a *Adapter) StoreMission(*urpv1.Mission, string) (string, error) { return "", ErrNotImplemented }
