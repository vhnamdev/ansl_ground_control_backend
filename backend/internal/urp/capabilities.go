package urp

import (
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"math"
	"strings"
)

// ValidateCapabilities validates an explicit announcement, including an empty
// observation-only set. Unknown positive enum values are retained for additive
// URP compatibility; they never grant support for a known command.
func ValidateCapabilities(c *urpv1.CapabilitySet) error {
	if c == nil {
		return invalid("capabilities must be explicitly announced")
	}
	if err := CheckFinite(c); err != nil {
		return err
	}
	modes := map[string]bool{}
	for _, m := range c.GetModes() {
		if strings.TrimSpace(m) == "" || m != strings.TrimSpace(m) || modes[m] {
			return invalid("blank or duplicate mode %q", m)
		}
		modes[m] = true
	}
	controls := map[urpv1.CommandKind]bool{}
	for _, control := range c.GetControls() {
		k := control.GetKind()
		if k <= 0 || controls[k] {
			return invalid("unspecified or duplicate control %s", k)
		}
		controls[k] = true
		if err := ValidateControlCapability(control); err != nil {
			return err
		}
		allowed := map[string]bool{}
		for _, m := range control.GetAllowedModes() {
			if !modes[m] || allowed[m] {
				return invalid("control %s has undeclared or duplicate mode %q", k, m)
			}
			allowed[m] = true
		}
	}
	telemetry := map[urpv1.TelemetryKind]bool{}
	for _, t := range c.GetTelemetry() {
		k := t.GetKind()
		if k <= 0 || telemetry[k] || t.GetNominalRateHz() < 0 {
			return invalid("invalid or duplicate telemetry %s", k)
		}
		telemetry[k] = true
	}
	sensors := map[string]bool{}
	for _, s := range c.GetSensors() {
		id := s.GetSensorId()
		if strings.TrimSpace(id) == "" || id != strings.TrimSpace(id) || sensors[id] || s.GetKind() <= 0 || s.GetNominalRateHz() < 0 {
			return invalid("invalid or duplicate sensor %q", id)
		}
		sensors[id] = true
	}
	cameras := map[string]bool{}
	for _, camera := range c.GetCameras() {
		id := camera.GetCameraId()
		if strings.TrimSpace(id) == "" || id != strings.TrimSpace(id) || cameras[id] {
			return invalid("invalid or duplicate camera %q", id)
		}
		cameras[id] = true
	}
	if m := c.GetMissions(); m != nil {
		if m.GetSupported() && len(m.GetItemKinds()) == 0 {
			return invalid("supported missions must declare item kinds")
		}
		kinds := map[urpv1.MissionItemKind]bool{}
		for _, k := range m.GetItemKinds() {
			if k <= 0 || kinds[k] {
				return invalid("unspecified or duplicate mission item %s", k)
			}
			kinds[k] = true
		}
	}
	return nil
}

// ValidateControlCapability rejects ambiguous velocity geometry and limits.
// A zero axis limit explicitly means the robot cannot move on that axis.
func ValidateControlCapability(c *urpv1.ControlCapability) error {
	if c == nil || c.GetKind() <= 0 {
		return invalid("control kind must be set")
	}
	if err := CheckFinite(c); err != nil {
		return err
	}
	if c.GetKind() != urpv1.CommandKind_COMMAND_KIND_VELOCITY_SETPOINT {
		return nil
	}
	switch c.GetFrame() {
	case urpv1.Frame_FRAME_ENU, urpv1.Frame_FRAME_NED, urpv1.Frame_FRAME_BODY_FLU, urpv1.Frame_FRAME_BODY_FRD:
	default:
		return invalid("velocity requires a Cartesian frame")
	}
	l := c.GetLimits()
	if l == nil {
		return invalid("velocity limits are required")
	}
	if l.GetMinTurnRadiusM() < 0 {
		return invalid("min_turn_radius_m must be nonnegative")
	}
	if (l.GetForwardOnly() || l.GetMinTurnRadiusM() > 0) && c.GetFrame() != urpv1.Frame_FRAME_BODY_FLU && c.GetFrame() != urpv1.Frame_FRAME_BODY_FRD {
		return invalid("directional velocity requires a body frame")
	}
	if l.GetMinTurnRadiusM() > 0 && (l.GetMaxLinearYMps() != 0 || l.GetMaxLinearZMps() != 0) {
		return invalid("rolling velocity cannot declare lateral or vertical motion")
	}

	movable := false
	for _, v := range []float64{l.GetMaxLinearXMps(), l.GetMaxLinearYMps(), l.GetMaxLinearZMps(), l.GetMaxAngularZRadps()} {
		if v < 0 {
			return invalid("velocity limits must be nonnegative")
		}
		movable = movable || v > 0
	}
	if !movable {
		return invalid("velocity requires at least one movable axis")
	}
	if c.GetSetpointTimeoutMs() == 0 {
		return invalid("velocity setpoint_timeout_ms must be positive")
	}
	return nil
}

// CheckVelocityDirection adds directional/rolling constraints after finite/axis checks.
func CheckVelocityDirection(sp *urpv1.VelocitySetpoint, c *urpv1.ControlCapability) error {
	l := c.GetLimits()
	x, yaw := sp.GetLinearMps().GetX(), sp.GetAngularRadps().GetZ()
	if l.GetForwardOnly() && x < 0 {
		return invalid("reverse velocity is not supported")
	}
	if radius := l.GetMinTurnRadiusM(); radius > 0 && math.Abs(yaw) > math.Abs(x)/radius+1e-9 {
		return invalid("yaw rate exceeds rolling turn envelope; pivot turns are not supported")
	}
	return nil
}
