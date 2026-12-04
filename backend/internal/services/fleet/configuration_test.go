package fleet

import (
	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"math"
	"testing"
)

func configurationRobotFixture() *apiv1.Robot {
	return &apiv1.Robot{RobotId: "isolated-config", VehicleType: 1, Capabilities: &urpv1.CapabilitySet{Telemetry: []*urpv1.TelemetryCapability{{Kind: 1}}, Missions: &urpv1.MissionCapability{Supported: true, ItemKinds: []urpv1.MissionItemKind{1}}, Cameras: []*urpv1.CameraDescriptor{{CameraId: "front"}}}}
}
func configurationFixture() *apiv1.ConfigurationModules {
	return &apiv1.ConfigurationModules{SchemaVersion: 1, Telemetry: &apiv1.TelemetryModuleConfiguration{MaxRateHz: 10, HistoryWindowMinutes: 15}, Mission: &apiv1.MissionModuleConfiguration{DefaultSpeedMps: 1, AcceptanceRadiusM: 2}, Camera: &apiv1.CameraModuleConfiguration{PreferredCameraId: "front", ShowOverlay: true}}
}
func TestConfigurationValidation(t *testing.T) {
	r := configurationRobotFixture()
	if issues := validateConfiguration(configurationFixture(), r); len(issues) != 0 {
		t.Fatal(issues)
	}
	cases := []struct {
		name   string
		mutate func(*apiv1.ConfigurationModules, *apiv1.Robot)
	}{
		{"future schema", func(c *apiv1.ConfigurationModules, _ *apiv1.Robot) { c.SchemaVersion = 2 }},
		{"rate too high", func(c *apiv1.ConfigurationModules, _ *apiv1.Robot) { c.Telemetry.MaxRateHz = 51 }},
		{"nonfinite", func(c *apiv1.ConfigurationModules, _ *apiv1.Robot) { c.Telemetry.MaxRateHz = math.NaN() }},
		{"zero history", func(c *apiv1.ConfigurationModules, _ *apiv1.Robot) { c.Telemetry.HistoryWindowMinutes = 0 }},
		{"UGV speed", func(c *apiv1.ConfigurationModules, _ *apiv1.Robot) { c.Mission.DefaultSpeedMps = 4 }},
		{"negative radius", func(c *apiv1.ConfigurationModules, _ *apiv1.Robot) { c.Mission.AcceptanceRadiusM = -1 }},
		{"unknown camera", func(c *apiv1.ConfigurationModules, _ *apiv1.Robot) { c.Camera.PreferredCameraId = "missing" }},
		{"capabilities unknown", func(_ *apiv1.ConfigurationModules, r *apiv1.Robot) { r.Capabilities = nil }},
		{"mission removed", func(_ *apiv1.ConfigurationModules, r *apiv1.Robot) { r.Capabilities.Missions.Supported = false }},
		{"unknown fields", func(c *apiv1.ConfigurationModules, _ *apiv1.Robot) {
			c.ProtoReflect().SetUnknown([]byte{0xa0, 0x06, 1})
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := configurationRobotFixture()
			c := configurationFixture()
			tc.mutate(c, r)
			if len(validateConfiguration(c, r)) == 0 {
				t.Fatal("invalid configuration accepted")
			}
		})
	}
	if len(validateConfiguration(nil, r)) == 0 {
		t.Fatal("missing payload accepted")
	}
	if issues := validateConfiguration(&apiv1.ConfigurationModules{SchemaVersion: 1}, &apiv1.Robot{}); len(issues) != 0 {
		t.Fatalf("cannot clear modules with unknown capabilities: %v", issues)
	}
}

func TestConfigurationVehicleAndDeclaredSpeedBounds(t *testing.T) {
	for vehicle, maximum := range map[urpv1.VehicleType]float64{1: 3, 2: 5, 3: 15, 4: 1} {
		r := configurationRobotFixture()
		r.VehicleType = vehicle
		c := configurationFixture()
		c.Mission.DefaultSpeedMps = maximum
		if issues := validateConfiguration(c, r); len(issues) != 0 {
			t.Fatalf("vehicle %v boundary rejected: %v", vehicle, issues)
		}
		c.Mission.DefaultSpeedMps = maximum + .01
		if len(validateConfiguration(c, r)) == 0 {
			t.Fatalf("vehicle %v speed limit bypassed", vehicle)
		}
	}
	r := configurationRobotFixture()
	r.Capabilities.Controls = []*urpv1.ControlCapability{{Kind: 1, Frame: 4, Limits: &urpv1.VelocityLimits{MaxLinearXMps: .5}, SetpointTimeoutMs: 500}}
	c := configurationFixture()
	if len(validateConfiguration(c, r)) == 0 {
		t.Fatal("declared velocity limit was ignored")
	}
	c.Mission.DefaultSpeedMps = .5
	if issues := validateConfiguration(c, r); len(issues) != 0 {
		t.Fatal(issues)
	}
}
