package urp

import (
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"testing"
)

func TestManualInputIdentityAndTerminalRelease(t *testing.T) {
	for _, tc := range []struct {
		name, id   string
		begin, end bool
		epoch      uint64
		x          float64
		ok         bool
	}{
		{"begin", "58e6162d-9320-4fda-bfd8-37110343237f", true, false, 1, .1, true},
		{"renew", "58e6162d-9320-4fda-bfd8-37110343237f", false, false, 1, .1, true},
		{"end", "58e6162d-9320-4fda-bfd8-37110343237f", false, true, 1, 0, true},
		{"no identity", "", true, false, 1, 0, false},
		{"zero UUID", "00000000-0000-0000-0000-000000000000", true, false, 1, 0, false},
		{"no epoch", "58e6162d-9320-4fda-bfd8-37110343237f", true, false, 0, 0, false},
		{"ambiguous action", "58e6162d-9320-4fda-bfd8-37110343237f", true, true, 1, 0, false},
		{"moving end", "58e6162d-9320-4fda-bfd8-37110343237f", false, true, 1, .1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sp := &urpv1.VelocitySetpoint{InputSessionId: tc.id, InputBegin: tc.begin, InputEnd: tc.end, AuthorityEpoch: tc.epoch, InputSequence: 1, InputExpiresAtUnixNs: 1, LinearMps: &urpv1.Vector3{X: tc.x}}
			if err := CheckManualInput(sp); (err == nil) != tc.ok {
				t.Fatalf("ok=%v err=%v", tc.ok, err)
			}
		})
	}
}
