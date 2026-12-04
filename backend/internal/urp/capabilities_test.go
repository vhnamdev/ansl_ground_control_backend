package urp

import (
	"errors"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"math"
	"testing"
)

func validCapabilities() *urpv1.CapabilitySet {
	return &urpv1.CapabilitySet{
		Controls: []*urpv1.ControlCapability{{Kind: 1, Frame: 4, Limits: &urpv1.VelocityLimits{MaxLinearXMps: 1, MaxAngularZRadps: .5}, SetpointTimeoutMs: 500, AllowedModes: []string{"MANUAL"}}},
		Modes:    []string{"MANUAL", "HOLD"}, Missions: &urpv1.MissionCapability{Supported: true, ItemKinds: []urpv1.MissionItemKind{1}, MaxItems: 100},
	}
}
func TestCapabilityContractRejectsAmbiguousAndUnsafeDeclarations(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*urpv1.CapabilitySet)
	}{
		{"duplicate command", func(c *urpv1.CapabilitySet) { c.Controls = append(c.Controls, c.Controls[0]) }},
		{"unspecified command", func(c *urpv1.CapabilitySet) { c.Controls[0].Kind = 0 }},
		{"negative limit", func(c *urpv1.CapabilitySet) { c.Controls[0].Limits.MaxLinearXMps = -1 }},
		{"nonfinite limit", func(c *urpv1.CapabilitySet) { c.Controls[0].Limits.MaxLinearXMps = math.NaN() }},
		{"missing limits", func(c *urpv1.CapabilitySet) { c.Controls[0].Limits = nil }},
		{"no movable axis", func(c *urpv1.CapabilitySet) { c.Controls[0].Limits = &urpv1.VelocityLimits{} }},
		{"geodetic frame", func(c *urpv1.CapabilitySet) { c.Controls[0].Frame = 1 }},
		{"missing watchdog", func(c *urpv1.CapabilitySet) { c.Controls[0].SetpointTimeoutMs = 0 }},
		{"undeclared mode", func(c *urpv1.CapabilitySet) { c.Controls[0].AllowedModes = []string{"OFFBOARD"} }},
		{"duplicate mode", func(c *urpv1.CapabilitySet) { c.Modes = append(c.Modes, "MANUAL") }},
		{"blank mode", func(c *urpv1.CapabilitySet) { c.Modes = append(c.Modes, " ") }},
		{"mission without kinds", func(c *urpv1.CapabilitySet) { c.Missions.ItemKinds = nil }},
		{"duplicate mission kind", func(c *urpv1.CapabilitySet) { c.Missions.ItemKinds = append(c.Missions.ItemKinds, 1) }},
		{"duplicate camera", func(c *urpv1.CapabilitySet) {
			c.Cameras = []*urpv1.CameraDescriptor{{CameraId: "front"}, {CameraId: "front"}}
		}},
		{"blank sensor", func(c *urpv1.CapabilitySet) { c.Sensors = []*urpv1.SensorCapability{{Kind: 1}} }},
		{"negative rate", func(c *urpv1.CapabilitySet) { c.Telemetry = []*urpv1.TelemetryCapability{{Kind: 1, NominalRateHz: -1}} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := validCapabilities()
			tc.mutate(c)
			if err := ValidateCapabilities(c); !errors.Is(err, ErrInvalid) {
				t.Fatalf("expected ErrInvalid, got %v", err)
			}
		})
	}
}
func TestCapabilityContractObservationAndForwardCompatibility(t *testing.T) {
	for _, c := range []*urpv1.CapabilitySet{{}, validCapabilities(), {Controls: []*urpv1.ControlCapability{{Kind: 999}}}} {
		if err := ValidateCapabilities(c); err != nil {
			t.Fatalf("observation/extension rejected: %v", err)
		}
	}
	if err := ValidateCapabilities(nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("missing contract accepted: %v", err)
	}
}
func TestAnnounceValidatesCapabilitiesAndVehicle(t *testing.T) {
	a := &urpv1.Announce{Header: &urpv1.Header{RobotId: "test-contract", SourceTimeUnixNs: 1}, Identity: &urpv1.RobotIdentity{RobotId: "test-contract", VehicleType: 1, MinProtocol: "1.0", MaxProtocol: "1.0"}, Capabilities: validCapabilities()}
	if err := ValidateAnnounce(a, "test-contract"); err != nil {
		t.Fatal(err)
	}
	a.Capabilities.Controls[0].Limits.MaxLinearXMps = -1
	if err := ValidateAnnounce(a, "test-contract"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad capability accepted: %v", err)
	}
	a.Capabilities = validCapabilities()
	a.Identity.VehicleType = 99
	if err := ValidateAnnounce(a, "test-contract"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown vehicle accepted: %v", err)
	}
}
