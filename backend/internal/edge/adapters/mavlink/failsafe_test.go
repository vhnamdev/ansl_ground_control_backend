package mavlink

import (
	"math"
	"testing"

	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
)

func TestDecodeFailsafe(t *testing.T) {
	for _, c := range []struct {
		name string
		v    float64
		want string
	}{
		{"NAV_RCL_ACT", 1, "Hold/Loiter mode"}, {"NAV_DLL_ACT", 2, "Return mode"}, {"NAV_DLL_ACT", 0, "Disabled"},
		{"NAV_RCL_ACT", 5, "Terminate"}, {"NAV_RCL_ACT", 4, "Unknown value"},
		{"COM_DL_LOSS_T", 10, "10 s"},
		{"COM_RCL_EXCEPT", 0, "No exceptions"}, {"COM_RCL_EXCEPT", 5, "RC loss ignored in: Mission, Offboard"},
	} {
		if got := decodeFailsafe(c.name, c.v); got != c.want {
			t.Errorf("%s=%g -> %q, want %q", c.name, c.v, got, c.want)
		}
	}
}

func TestFailsafeParamsFromParamValue(t *testing.T) {
	a, c := newTestAdapter()
	// PX4 sends integer params bytewise in a float32: NAV_RCL_ACT = 1.
	a.onParamValue(&common.MessageParamValue{ParamId: "NAV_RCL_ACT", ParamType: common.MAV_PARAM_TYPE_INT32, ParamValue: math.Float32frombits(1)}, c.now())
	a.onParamValue(&common.MessageParamValue{ParamId: "COM_DL_LOSS_T", ParamType: common.MAV_PARAM_TYPE_INT32, ParamValue: math.Float32frombits(10)}, c.now())
	a.onParamValue(&common.MessageParamValue{ParamId: "SOMETHING_ELSE", ParamValue: 3}, c.now())
	got := a.Health().Link.LostLink.Px4Params
	if len(got) != 2 || got[0].Name != "COM_DL_LOSS_T" && got[0].Name != "NAV_RCL_ACT" {
		t.Fatalf("%v", got)
	}
	by := map[string]string{}
	for _, p := range got {
		by[p.Name] = p.Label
	}
	if by["NAV_RCL_ACT"] != "Hold/Loiter mode" || by["COM_DL_LOSS_T"] != "10 s" {
		t.Fatalf("%v", by)
	}
}
