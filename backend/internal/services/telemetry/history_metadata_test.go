package telemetry

import (
	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/fleetview"
	"testing"
	"time"
)

func TestHistoryPreservesAvailabilityAndProvenance(t *testing.T) {
	h := &history{interval: time.Second, lastWritten: map[string]time.Time{}, fleet: fleetview.Static{"sim": &apiv1.Robot{RobotId: "sim", Identity: &urpv1.RobotIdentity{Simulated: true}}}}
	h.offer("unknown", &urpv1.RobotState{}, time.Now())
	h.offer("zero", &urpv1.RobotState{Quality: urpv1.DataQuality_DATA_QUALITY_MEASURED, Battery: &urpv1.BatteryState{Percent: 0, Availability: urpv1.Availability_AVAILABILITY_AVAILABLE}}, time.Now())
	h.offer("sim", &urpv1.RobotState{Quality: urpv1.DataQuality_DATA_QUALITY_ESTIMATED}, time.Now())
	value := func(row int, column string) any {
		for n, name := range sampleColumns {
			if name == column {
				return h.buffer[row][n]
			}
		}
		t.Fatalf("column %q missing", column)
		return nil
	}
	if value(0, "battery_availability") != int32(urpv1.Availability_AVAILABILITY_UNSPECIFIED) {
		t.Fatal("missing battery became available")
	}
	if value(1, "battery_availability") != int32(urpv1.Availability_AVAILABILITY_AVAILABLE) || value(1, "battery_percent") != float64(0) {
		t.Fatal("measured 0 percent was lost")
	}
	if value(1, "quality") != int32(urpv1.DataQuality_DATA_QUALITY_MEASURED) {
		t.Fatal("measured quality lost")
	}
	if value(2, "simulated") != true || value(2, "quality") != int32(urpv1.DataQuality_DATA_QUALITY_ESTIMATED) {
		t.Fatal("simulated identity and estimated quality must be independent")
	}
}
