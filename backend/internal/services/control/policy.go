// Server-side command policy: API request to URP envelope, limits, ack mapping.

package control

import (
	"fmt"
	"math"
	"slices"
	"time"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/urp"
)

// Server-side command policy. Pure functions so they can be tested
// exhaustively; the edge re-applies equivalent checks independently.

// hazardous commands require an explicit UI confirmation flag. The flag is a
// UX guard; it never replaces the checks below or on the edge.
var hazardous = map[urpv1.CommandKind]bool{
	urpv1.CommandKind_COMMAND_KIND_ARM:           true,
	urpv1.CommandKind_COMMAND_KIND_TAKEOFF:       true,
	urpv1.CommandKind_COMMAND_KIND_MISSION_START: true,
	urpv1.CommandKind_COMMAND_KIND_SET_MODE:      true,
	urpv1.CommandKind_COMMAND_KIND_RETURN_HOME:   true,
	// Hands the vehicle to an autonomous driver (or takes it back).
	urpv1.CommandKind_COMMAND_KIND_SET_OPERATING_MODE: true,
	// Changes how the vehicle drives (speed, turn rate).
	urpv1.CommandKind_COMMAND_KIND_SET_PARAMETER: true,
	// Needs the vehicle rotated by hand; never fired by accident.
	urpv1.CommandKind_COMMAND_KIND_COMPASS_CALIBRATION: true,
	// Moves the robot's navigation frame; disarmed only on the edge.
	urpv1.CommandKind_COMMAND_KIND_SET_FRAME_ALIGNMENT: true,
}

// commandFromRequest maps the API oneof onto the URP envelope oneof.
func commandFromRequest(req *apiv1.IssueCommandRequest, env *urpv1.CommandEnvelope) (urpv1.CommandKind, error) {
	switch c := req.GetCommand().(type) {
	case *apiv1.IssueCommandRequest_Hold:
		env.Command = &urpv1.CommandEnvelope_Hold{Hold: c.Hold}
		return urpv1.CommandKind_COMMAND_KIND_HOLD, nil
	case *apiv1.IssueCommandRequest_StopMotion:
		env.Command = &urpv1.CommandEnvelope_StopMotion{StopMotion: c.StopMotion}
		return urpv1.CommandKind_COMMAND_KIND_STOP_MOTION, nil
	case *apiv1.IssueCommandRequest_SetMode:
		if c.SetMode.GetMode() == "" {
			return 0, fmt.Errorf("set_mode.mode is required")
		}
		env.Command = &urpv1.CommandEnvelope_SetMode{SetMode: c.SetMode}
		return urpv1.CommandKind_COMMAND_KIND_SET_MODE, nil
	case *apiv1.IssueCommandRequest_Arm:
		env.Command = &urpv1.CommandEnvelope_Arm{Arm: c.Arm}
		return urpv1.CommandKind_COMMAND_KIND_ARM, nil
	case *apiv1.IssueCommandRequest_Disarm:
		env.Command = &urpv1.CommandEnvelope_Disarm{Disarm: c.Disarm}
		return urpv1.CommandKind_COMMAND_KIND_DISARM, nil
	case *apiv1.IssueCommandRequest_MissionStart:
		if c.MissionStart.GetMissionId() == "" || c.MissionStart.GetVersion() == 0 || c.MissionStart.GetChecksum() == "" {
			return 0, fmt.Errorf("mission_start needs mission_id, version and checksum")
		}
		env.Command = &urpv1.CommandEnvelope_MissionStart{MissionStart: c.MissionStart}
		return urpv1.CommandKind_COMMAND_KIND_MISSION_START, nil
	case *apiv1.IssueCommandRequest_MissionPause:
		env.Command = &urpv1.CommandEnvelope_MissionPause{MissionPause: c.MissionPause}
		return urpv1.CommandKind_COMMAND_KIND_MISSION_PAUSE, nil
	case *apiv1.IssueCommandRequest_MissionResume:
		env.Command = &urpv1.CommandEnvelope_MissionResume{MissionResume: c.MissionResume}
		return urpv1.CommandKind_COMMAND_KIND_MISSION_RESUME, nil
	case *apiv1.IssueCommandRequest_MissionAbort:
		env.Command = &urpv1.CommandEnvelope_MissionAbort{MissionAbort: c.MissionAbort}
		return urpv1.CommandKind_COMMAND_KIND_MISSION_ABORT, nil
	case *apiv1.IssueCommandRequest_ReturnHome:
		env.Command = &urpv1.CommandEnvelope_ReturnHome{ReturnHome: c.ReturnHome}
		return urpv1.CommandKind_COMMAND_KIND_RETURN_HOME, nil
	case *apiv1.IssueCommandRequest_Takeoff:
		alt := c.Takeoff.GetAltitudeRelHomeM()
		if math.IsNaN(alt) || alt <= 0 || alt > 120 {
			return 0, fmt.Errorf("takeoff altitude must be in (0, 120] m")
		}
		env.Command = &urpv1.CommandEnvelope_Takeoff{Takeoff: c.Takeoff}
		return urpv1.CommandKind_COMMAND_KIND_TAKEOFF, nil
	case *apiv1.IssueCommandRequest_Land:
		env.Command = &urpv1.CommandEnvelope_Land{Land: c.Land}
		return urpv1.CommandKind_COMMAND_KIND_LAND, nil
	case *apiv1.IssueCommandRequest_SetOperatingMode:
		switch c.SetOperatingMode.GetMode() {
		case urpv1.OperatingMode_OPERATING_MODE_IDLE, urpv1.OperatingMode_OPERATING_MODE_MANUAL, urpv1.OperatingMode_OPERATING_MODE_MISSION, urpv1.OperatingMode_OPERATING_MODE_AI:
		default:
			return 0, fmt.Errorf("set_operating_mode.mode is required")
		}
		env.Command = &urpv1.CommandEnvelope_SetOperatingMode{SetOperatingMode: c.SetOperatingMode}
		return urpv1.CommandKind_COMMAND_KIND_SET_OPERATING_MODE, nil
	case *apiv1.IssueCommandRequest_SetParameter:
		// Name and range are checked on the edge against the parameters
		// the robot lists; here only the shape.
		v := c.SetParameter.GetValue()
		if c.SetParameter.GetName() == "" || math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, fmt.Errorf("set_parameter needs a name and a finite value")
		}
		env.Command = &urpv1.CommandEnvelope_SetParameter{SetParameter: c.SetParameter}
		return urpv1.CommandKind_COMMAND_KIND_SET_PARAMETER, nil
	case *apiv1.IssueCommandRequest_CompassCalibration:
		env.Command = &urpv1.CommandEnvelope_CompassCalibration{CompassCalibration: c.CompassCalibration}
		return urpv1.CommandKind_COMMAND_KIND_COMPASS_CALIBRATION, nil
	case *apiv1.IssueCommandRequest_ResetLocalMap:
		if c.ResetLocalMap == nil {
			return 0, fmt.Errorf("reset_local_map is required")
		}
		env.Command = &urpv1.CommandEnvelope_ResetLocalMap{ResetLocalMap: c.ResetLocalMap}
		return urpv1.CommandKind_COMMAND_KIND_RESET_LOCAL_MAP, nil
	case *apiv1.IssueCommandRequest_NavTask:
		if err := urp.ValidateNavTask(c.NavTask, time.Now()); err != nil {
			return 0, err
		}
		env.Command = &urpv1.CommandEnvelope_NavTask{NavTask: c.NavTask}
		return urpv1.CommandKind_COMMAND_KIND_NAV_TASK, nil
	case *apiv1.IssueCommandRequest_SetFrameAlignment:
		a := c.SetFrameAlignment
		if !a.GetClear() {
			for _, v := range []float64{a.GetXM(), a.GetYM(), a.GetYawRad()} {
				if math.IsNaN(v) || math.IsInf(v, 0) {
					return 0, fmt.Errorf("set_frame_alignment needs finite x_m, y_m and yaw_rad")
				}
			}
			if math.Abs(a.GetXM()) > 10000 || math.Abs(a.GetYM()) > 10000 {
				return 0, fmt.Errorf("set_frame_alignment x_m and y_m must be within +/-10000 m")
			}
			if a.GetReferenceRobotId() == "" || len(a.GetReferenceRobotId()) > 128 || a.GetSlamSession() == 0 {
				return 0, fmt.Errorf("set_frame_alignment needs a reference_robot_id of 1-128 characters and a nonzero slam_session")
			}
		}
		env.Command = &urpv1.CommandEnvelope_SetFrameAlignment{SetFrameAlignment: a}
		return urpv1.CommandKind_COMMAND_KIND_SET_FRAME_ALIGNMENT, nil
	default:
		return 0, fmt.Errorf("command is required")
	}
}

// findCapability returns the robot's declaration for kind, if any.
func findCapability(r *apiv1.Robot, kind urpv1.CommandKind) *urpv1.ControlCapability {
	if urp.ValidateCapabilities(r.GetCapabilities()) != nil {
		return nil
	}
	for _, c := range r.GetCapabilities().GetControls() {
		if c.GetKind() == kind {
			return c
		}
	}
	return nil
}

// checkSetpoint enforces frame and limits declared by the robot. Out-of-range
// values are rejected, never clamped: a silently clamped command hides an
// operator or client bug.
func checkSetpoint(sp *urpv1.VelocitySetpoint, capability *urpv1.ControlCapability) (urpv1.RejectReason, error) {
	if sp == nil {
		return urpv1.RejectReason_REJECT_REASON_INVALID, fmt.Errorf("setpoint is required")
	}
	if capability == nil {
		return urpv1.RejectReason_REJECT_REASON_NOT_SUPPORTED, fmt.Errorf("robot does not accept velocity setpoints")
	}
	if err := urp.ValidateControlCapability(capability); err != nil {
		return urpv1.RejectReason_REJECT_REASON_NOT_SUPPORTED, err
	}
	if sp.GetFrame() != capability.GetFrame() {
		return urpv1.RejectReason_REJECT_REASON_INVALID, fmt.Errorf("setpoint frame %s, robot expects %s", sp.GetFrame(), capability.GetFrame())
	}
	l, a := sp.GetLinearMps(), sp.GetAngularRadps()
	vals := []float64{l.GetX(), l.GetY(), l.GetZ(), a.GetX(), a.GetY(), a.GetZ()}
	for _, v := range vals {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return urpv1.RejectReason_REJECT_REASON_INVALID, fmt.Errorf("setpoint contains non-finite values")
		}
	}
	lim := capability.GetLimits()
	check := func(name string, v, max float64) error {
		if math.Abs(v) > max {
			return fmt.Errorf("%s=%.3f exceeds limit %.3f", name, v, max)
		}
		return nil
	}
	for _, err := range []error{
		check("linear.x", l.GetX(), lim.GetMaxLinearXMps()),
		check("linear.y", l.GetY(), lim.GetMaxLinearYMps()),
		check("linear.z", l.GetZ(), lim.GetMaxLinearZMps()),
		check("angular.x", a.GetX(), 0),
		check("angular.y", a.GetY(), 0),
		check("angular.z", a.GetZ(), lim.GetMaxAngularZRadps()),
	} {
		if err != nil {
			return urpv1.RejectReason_REJECT_REASON_OUT_OF_BOUNDS, err
		}
	}
	if err := urp.CheckVelocityDirection(sp, capability); err != nil {
		return urpv1.RejectReason_REJECT_REASON_OUT_OF_BOUNDS, err
	}
	return urpv1.RejectReason_REJECT_REASON_UNSPECIFIED, nil
}

// statusFromAck maps an edge ACK to the API command status.
func statusFromAck(a *urpv1.CommandAck) apiv1.CommandStatus {
	switch a.GetStatus() {
	case urpv1.AckStatus_ACK_STATUS_ACCEPTED:
		return apiv1.CommandStatus_COMMAND_STATUS_ACCEPTED
	case urpv1.AckStatus_ACK_STATUS_APPLIED:
		return apiv1.CommandStatus_COMMAND_STATUS_APPLIED
	case urpv1.AckStatus_ACK_STATUS_FAILED:
		return apiv1.CommandStatus_COMMAND_STATUS_FAILED
	default:
		return apiv1.CommandStatus_COMMAND_STATUS_REJECTED
	}
}

// checkCommandContract validates payload selections against the latest declaration.
// Actual autopilot/RC state is still independently checked by the Edge.
func checkCommandContract(r *apiv1.Robot, kind urpv1.CommandKind, env *urpv1.CommandEnvelope) error {
	if findCapability(r, kind) == nil {
		return fmt.Errorf("robot does not support %s", kind)
	}
	if kind == urpv1.CommandKind_COMMAND_KIND_SET_OPERATING_MODE && env.GetSetOperatingMode().GetMode() == urpv1.OperatingMode_OPERATING_MODE_MANUAL && !urp.WebSelectedModes(r.GetCapabilities()) {
		return fmt.Errorf("robot does not declare web-selected MANUAL mode")
	}
	if kind == urpv1.CommandKind_COMMAND_KIND_SET_MODE && !slices.Contains(r.GetCapabilities().GetModes(), env.GetSetMode().GetMode()) {
		return fmt.Errorf("mode %q is not declared by robot", env.GetSetMode().GetMode())
	}
	return nil
}
