// PX4 link-loss failsafe parameters, read once per autopilot connection (and
// again whenever PX4 announces a change) so the web can show what the vehicle
// will do if the GCS or RC link drops. Read-only: never written from here.

package mavlink

import (
	"fmt"
	"strings"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

var failsafeNames = []string{"NAV_DLL_ACT", "COM_DL_LOSS_T", "NAV_RCL_ACT", "COM_RCL_EXCEPT"}

func isFailsafeName(n string) bool {
	for _, f := range failsafeNames {
		if f == n {
			return true
		}
	}
	return false
}

// decodeFailsafe turns a raw value into a label, following the PX4 1.14
// parameter reference.
func decodeFailsafe(name string, v float64) string {
	switch name {
	case "NAV_DLL_ACT", "NAV_RCL_ACT": // data link loss / RC loss action
		switch int(v) {
		case 0:
			return "Disabled"
		case 1:
			return "Hold/Loiter mode"
		case 2:
			return "Return mode"
		case 3:
			return "Land mode"
		case 5:
			return "Terminate"
		case 6:
			return "Disarm"
		}
	case "COM_DL_LOSS_T": // seconds without GCS heartbeat before the DLL action
		return fmt.Sprintf("%g s", v)
	case "COM_RCL_EXCEPT": // bitmask: RC loss is ignored in these modes
		var m []string
		for _, b := range []struct {
			bit  int
			name string
		}{{0, "Mission"}, {1, "Hold"}, {2, "Offboard"}} {
			if int(v)&(1<<b.bit) != 0 {
				m = append(m, b.name)
			}
		}
		if len(m) == 0 {
			return "No exceptions"
		}
		return "RC loss ignored in: " + strings.Join(m, ", ")
	}
	return "Unknown value"
}

// failsafeParams lists the failsafe parameters PX4 has answered, in table
// order. Callers hold a.mu.
func (a *Adapter) failsafeParams() []*urpv1.FailsafeParam {
	var out []*urpv1.FailsafeParam
	for _, n := range failsafeNames {
		if v, ok := a.v.params.failsafe[n]; ok {
			out = append(out, &urpv1.FailsafeParam{Name: n, Value: v, Label: decodeFailsafe(n, v)})
		}
	}
	return out
}
