package main

import (
	"encoding/json"
	"os"
	"testing"
)

func TestSimFleetFileHasTargetsAndQuadruped(t *testing.T) {
	raw, err := os.ReadFile("../../../deploy/seed/sim-fleet.json")
	if err != nil {
		t.Fatal(err)
	}
	var f fleetFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Targets) != 2 || f.Targets[0].ID == "" || f.Targets[0].Label != "person" {
		t.Fatalf("targets: %+v", f.Targets)
	}
	if f.GazeboAddr != "" {
		t.Fatalf("gazebo must be off by default (set ORGCS_SIM_GAZEBO_ADDR), got %q", f.GazeboAddr)
	}
	var quad, detectors, gz int
	for _, r := range f.Robots {
		if r.Gazebo {
			gz++
		}
		if _, err := parseVehicle(r.VehicleType); err != nil {
			t.Fatal(err)
		}
		if r.RobotID == "quadruped-001" {
			quad++
		}
		if r.Detects {
			detectors++
			if r.RobotID != "uav-001" {
				t.Fatalf("unexpected detector %s", r.RobotID)
			}
		}
	}
	if quad != 1 || detectors != 1 || gz != 3 {
		t.Fatalf("quadruped=%d detectors=%d gazebo=%d", quad, detectors, gz)
	}
}
