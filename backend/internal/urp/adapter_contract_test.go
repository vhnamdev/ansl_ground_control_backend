package urp_test

import (
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapters/mavlink"
	"github.com/ansl/ground-control/backend/internal/edge/adapters/simulator"
	"github.com/ansl/ground-control/backend/internal/urp"
	"testing"
)

// Construct declarations only: no adapter Run, network, serial link or commands.
func TestExistingAdapterDeclarationsSatisfyContract(t *testing.T) {
	for _, v := range []urpv1.VehicleType{1, 2, 3} {
		t.Run(v.String(), func(t *testing.T) {
			sim, err := simulator.New(simulator.Config{RobotID: "isolated-contract", VehicleType: v})
			if err != nil {
				t.Fatal(err)
			}
			if err := urp.ValidateCapabilities(sim.Capabilities()); err != nil {
				t.Fatalf("simulator declaration: %v", err)
			}
			for _, mode := range []mavlink.ControlMode{mavlink.ControlOff, mavlink.ControlMission} {
				a := mavlink.New(mavlink.Config{RobotID: "isolated-contract", VehicleType: v, Control: mode})
				if err := urp.ValidateCapabilities(a.Capabilities()); err != nil {
					t.Fatalf("MAVLink declaration: %v", err)
				}
				if mode == mavlink.ControlOff && len(a.Capabilities().Controls) != 0 {
					t.Fatal("observation adapter acquired commands")
				}
			}
		})
	}
}
