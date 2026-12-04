package mission

import (
	"strings"
	"testing"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

func TestQuadrupedUsesGroundMissionRulesAndQGCType(t *testing.T) {
	p := &apiv1.MissionPlan{Name: "quad", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_QUADRUPED,
		Defaults: &urpv1.MissionDefaults{SpeedMps: 0.8}, Items: []*urpv1.MissionItem{{
			Kind:     urpv1.MissionItemKind_MISSION_ITEM_KIND_WAYPOINT,
			Position: &urpv1.GeoPosition{LatitudeDeg: 21, LongitudeDeg: 105, AltitudeM: 99},
		}}}
	if r := Validate(p, nil); !r.GetValid() {
		t.Fatalf("quadruped ground mission invalid: %v", r.GetIssues())
	}
	raw, err := ExportQGC(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(raw, `"vehicleType": 10`) {
		t.Fatalf("quadruped did not export as MAVLink ground rover: %s", raw)
	}
	back, _, err := ImportQGC(raw, "quad", urpv1.VehicleType_VEHICLE_TYPE_QUADRUPED)
	if err != nil {
		t.Fatal(err)
	}
	if got := back.GetItems()[0].GetPosition(); got.GetAltitudeM() != 0 || got.GetAltitudeReference() != urpv1.AltitudeReference_ALTITUDE_REFERENCE_UNSPECIFIED {
		t.Fatalf("quadruped waypoint retained altitude: %+v", got)
	}
}
