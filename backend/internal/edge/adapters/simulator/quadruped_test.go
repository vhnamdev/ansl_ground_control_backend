package simulator

import (
	"testing"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

func TestQuadrupedProfileIsSlowGroundVehicle(t *testing.T) {
	s := newSim(t, urpv1.VehicleType_VEHICLE_TYPE_QUADRUPED)
	p := profiles[urpv1.VehicleType_VEHICLE_TYPE_QUADRUPED]
	if p.model != "sim-quadruped" || p.maxX != 1 || p.maxZ != 0 {
		t.Fatalf("unexpected quadruped profile: %+v", p)
	}
	if s.State().GetUgv() == nil || s.State().GetUav() != nil {
		t.Fatal("quadruped simulator state is not ground-like")
	}
}
