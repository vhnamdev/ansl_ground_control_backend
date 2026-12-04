package main

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

func TestParseQuadrupedVehicle(t *testing.T) {
	got, err := parseVehicle("quadruped")
	if err != nil || got != urpv1.VehicleType_VEHICLE_TYPE_QUADRUPED {
		t.Fatalf("parseVehicle = %v, %v", got, err)
	}
}

func TestRunRefusesQuadrupedMAVLinkBeforeConnecting(t *testing.T) {
	err := runOne(context.Background(), slog.New(slog.NewTextHandler(io.Discard, nil)), []string{
		"--adapter", "mavlink", "--robot-id", "quad-1", "--vehicle", "quadruped",
	})
	if err == nil || !strings.Contains(err.Error(), "does not support QUADRUPED") {
		t.Fatalf("runOne error = %v", err)
	}
}
