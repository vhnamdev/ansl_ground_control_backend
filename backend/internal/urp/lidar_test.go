package urp

import (
	"errors"
	"math"
	"testing"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

func TestValidateLidarScan2D(t *testing.T) {
	scan := &urpv1.LidarScan2D{
		Header:    &urpv1.Header{RobotId: "ugv-001", SourceTimeUnixNs: 1, SchemaVersion: SchemaVersion},
		RangeMaxM: 20, PointsXyCm: []byte{1, 0, 2, 0},
	}
	if err := ValidateLidarScan2D(scan, "ugv-001"); err != nil {
		t.Fatalf("valid scan rejected: %v", err)
	}
	for name, points := range map[string][]byte{
		"partial point": {1},
		"too many":      make([]byte, (4096+1)*4),
	} {
		scan.PointsXyCm = points
		if err := ValidateLidarScan2D(scan, "ugv-001"); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: got %v, want ErrInvalid", name, err)
		}
	}
	scan.PointsXyCm = nil
	if err := ValidateLidarScan2D(scan, "ugv-002"); !errors.Is(err, ErrInvalid) {
		t.Errorf("mismatched robot: got %v, want ErrInvalid", err)
	}
}

func TestValidateLocalMap2D(t *testing.T) {
	ok := func() *urpv1.LocalMap2D {
		return &urpv1.LocalMap2D{
			Header:      &urpv1.Header{RobotId: "ugv-001", SourceTimeUnixNs: 1, SchemaVersion: SchemaVersion},
			ResolutionM: 0.05, Width: 10, Height: 10, CellsZlib: []byte{1}, Pose: &urpv1.Pose2D{},
		}
	}
	if err := ValidateLocalMap2D(ok(), "ugv-001"); err != nil {
		t.Fatalf("valid map rejected: %v", err)
	}
	poseOnly := ok()
	poseOnly.Width, poseOnly.Height, poseOnly.CellsZlib, poseOnly.ResolutionM = 0, 0, nil, 0
	if err := ValidateLocalMap2D(poseOnly, "ugv-001"); err != nil {
		t.Fatalf("pose-only rejected: %v", err)
	}
	for name, mut := range map[string]func(*urpv1.LocalMap2D){
		"no pose":        func(m *urpv1.LocalMap2D) { m.Pose = nil },
		"nan":            func(m *urpv1.LocalMap2D) { m.OriginXM = float32(math.NaN()) },
		"res too small":  func(m *urpv1.LocalMap2D) { m.ResolutionM = 0.01 },
		"res too big":    func(m *urpv1.LocalMap2D) { m.ResolutionM = 6 },
		"too many cells": func(m *urpv1.LocalMap2D) { m.Width, m.Height = 4001, 1000 },
		"no cells":       func(m *urpv1.LocalMap2D) { m.CellsZlib = nil },
		"cells too big":  func(m *urpv1.LocalMap2D) { m.CellsZlib = make([]byte, 64<<10+1) },
		"cells on pose":  func(m *urpv1.LocalMap2D) { m.Width, m.Height = 0, 0 },
		"one zero dim":   func(m *urpv1.LocalMap2D) { m.Height = 0 },
		"wrong robot id": func(m *urpv1.LocalMap2D) { m.Header.RobotId = "ugv-002" },
	} {
		m := ok()
		mut(m)
		if err := ValidateLocalMap2D(m, "ugv-001"); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: got %v, want ErrInvalid", name, err)
		}
	}
}
