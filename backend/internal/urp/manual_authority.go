package urp

import (
	"fmt"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/google/uuid"
	"time"
)

const RCLinkTimeout = time.Second

func WebSelectedModes(c *urpv1.CapabilitySet) bool {
	return c.GetOperatingModePolicy() == urpv1.OperatingModePolicy_OPERATING_MODE_POLICY_WEB_RC_EXCLUSIVE
}

func CheckManualInput(sp *urpv1.VelocitySetpoint) error {
	if sp.GetInputSequence() == 0 || sp.GetInputExpiresAtUnixNs() <= 0 {
		return fmt.Errorf("input sequence and original expiry are required")
	}
	if sp.GetAuthorityEpoch() == 0 {
		return fmt.Errorf("a receiver authority epoch captured at Enable is required")
	}
	id, err := uuid.Parse(sp.GetInputSessionId())
	if err != nil || id == uuid.Nil || id.String() != sp.GetInputSessionId() {
		return fmt.Errorf("a fresh input session UUID is required")
	}
	if sp.GetInputBegin() && sp.GetInputEnd() {
		return fmt.Errorf("input BEGIN and END are mutually exclusive")
	}
	if sp.GetInputEnd() && !ZeroVelocity(sp) {
		return fmt.Errorf("input END must have zero velocity")
	}
	return nil
}

// CheckManualAuthority is independent of transport, channels and PX4 mode names.
// Callers add their own frame/lease/health checks and elapsed snapshot age.
func CheckManualAuthority(mode urpv1.OperatingMode, rc *urpv1.RcState, elapsed time.Duration) error {
	if mode != urpv1.OperatingMode_OPERATING_MODE_MANUAL {
		return fmt.Errorf("select MANUAL for keyboard/gamepad control")
	}
	if !rc.GetLinkStateFresh() || elapsed < 0 || elapsed+time.Duration(rc.GetLinkStateAgeMs())*time.Millisecond >= RCLinkTimeout {
		return fmt.Errorf("RC link state is unknown or stale")
	}
	if rc.GetLinkState() != urpv1.RcLinkState_RC_LINK_STATE_OFF {
		return fmt.Errorf("RC is on or unknown; remote manual input is blocked")
	}
	return nil
}

func ZeroVelocity(sp *urpv1.VelocitySetpoint) bool {
	if sp == nil {
		return false
	}
	l, a := sp.GetLinearMps(), sp.GetAngularRadps()
	return l.GetX() == 0 && l.GetY() == 0 && l.GetZ() == 0 && a.GetX() == 0 && a.GetY() == 0 && a.GetZ() == 0
}
