package fleet

import (
	"testing"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

func TestFleetAcceptsQuadrupedRegistrationAndSeedType(t *testing.T) {
	if err := validateRegistration("quad-1", "Quadruped", urpv1.VehicleType_VEHICLE_TYPE_QUADRUPED); err != nil {
		t.Fatal(err)
	}
	got, err := parseVehicleType("quadruped")
	if err != nil || got != urpv1.VehicleType_VEHICLE_TYPE_QUADRUPED {
		t.Fatalf("parseVehicleType = %v, %v", got, err)
	}
}
