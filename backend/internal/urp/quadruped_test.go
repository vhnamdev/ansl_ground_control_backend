package urp

import (
	"testing"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

func TestQuadrupedAnnounceIsValidVehicleType(t *testing.T) {
	a := &urpv1.Announce{
		Header: &urpv1.Header{RobotId: "quad-1", SourceTimeUnixNs: 1, SchemaVersion: SchemaVersion},
		Identity: &urpv1.RobotIdentity{RobotId: "quad-1", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_QUADRUPED,
			MinProtocol: SchemaVersion, MaxProtocol: SchemaVersion},
		Capabilities: validCapabilities(),
	}
	if err := ValidateAnnounce(a, "quad-1"); err != nil {
		t.Fatal(err)
	}
}
