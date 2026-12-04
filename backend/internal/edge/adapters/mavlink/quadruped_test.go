package mavlink

import (
	"context"
	"strings"
	"testing"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

func TestMAVLinkRefusesQuadrupedIdentity(t *testing.T) {
	a := New(Config{RobotID: "quad-1", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_QUADRUPED})
	a.v.lastHB = a.now()
	if a.State().GetUgv() == nil {
		t.Fatal("quadruped state was not represented as ground-like")
	}
	if got := expectedMavType(urpv1.VehicleType_VEHICLE_TYPE_QUADRUPED); got != 0 {
		t.Fatalf("quadruped unexpectedly mapped to MAV_TYPE %v", got)
	}
	err := a.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "does not support QUADRUPED") {
		t.Fatalf("Run error = %v", err)
	}
}
