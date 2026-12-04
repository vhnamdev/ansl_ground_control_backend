// PX4 custom mode decoding (main/sub mode to a readable name).

package mavlink

import (
	"fmt"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

// PX4 packs its flight mode into HEARTBEAT.custom_mode as
// main_mode << 16 | sub_mode << 24 (px4_custom_mode.h).
var px4Main = map[uint32]string{
	1: "MANUAL", 2: "ALTCTL", 3: "POSCTL", 4: "AUTO", 5: "ACRO",
	6: "OFFBOARD", 7: "STABILIZED", 8: "RATTITUDE", 9: "SIMPLE", 10: "TERMINATION",
}

var px4Auto = map[uint32]string{
	1: "READY", 2: "TAKEOFF", 3: "LOITER", 4: "MISSION", 5: "RTL",
	6: "LAND", 8: "FOLLOW_TARGET", 9: "PRECLAND", 10: "VTOL_TAKEOFF",
}

// PX4Mode decodes custom_mode into a URP mode string. Modes that have a URP
// meaning use the URP name (HOLD, AUTO, RTL, ...); the rest keep the PX4
// name so the operator sees exactly what the autopilot reports.
func PX4Mode(custom uint32) string {
	main := (custom >> 16) & 0xff
	sub := (custom >> 24) & 0xff
	name, ok := px4Main[main]
	if !ok {
		return fmt.Sprintf("PX4_%d_%d", main, sub)
	}
	if name != "AUTO" {
		return name
	}
	switch s := px4Auto[sub]; s {
	case "LOITER":
		return "HOLD"
	case "MISSION":
		return "AUTO"
	case "RTL", "LAND", "TAKEOFF":
		return s
	case "":
		return fmt.Sprintf("AUTO_%d", sub)
	default:
		return "AUTO." + s
	}
}

// px4ControlSource says who drives the vehicle in a given mode. Remote
// (lease) control is decided by the agent, never by the adapter.
func px4ControlSource(mode string, armed bool) urpv1.ControlSource {
	if !armed {
		return urpv1.ControlSource_CONTROL_SOURCE_NONE
	}
	switch mode {
	case "MANUAL", "ALTCTL", "POSCTL", "ACRO", "STABILIZED", "RATTITUDE", "SIMPLE":
		return urpv1.ControlSource_CONTROL_SOURCE_LOCAL // RC transmitter
	case "OFFBOARD":
		// Something other than this GCS is streaming setpoints (companion
		// computer). Report it as local: it is not under our lease.
		return urpv1.ControlSource_CONTROL_SOURCE_LOCAL
	default:
		return urpv1.ControlSource_CONTROL_SOURCE_AUTONOMOUS
	}
}
