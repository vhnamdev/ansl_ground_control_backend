package urp

import (
	"errors"
	"math"
	"testing"

	"google.golang.org/protobuf/proto"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

func validState() *urpv1.RobotState {
	return &urpv1.RobotState{
		Header:        &urpv1.Header{RobotId: "ugv-001", SourceTimeUnixNs: 1, SessionId: "s", Sequence: 1},
		Position:      &urpv1.GeoPosition{LatitudeDeg: 21.03, LongitudeDeg: 105.85, AltitudeM: 10},
		PositionValid: true,
		HeadingDeg:    90,
		Battery:       &urpv1.BatteryState{Percent: 50},
	}
}

func TestValidateState(t *testing.T) {
	if err := ValidateState(validState(), "ugv-001"); err != nil {
		t.Fatalf("valid state rejected: %v", err)
	}
	mutations := map[string]func(s *urpv1.RobotState){
		"spoofed robot id":   func(s *urpv1.RobotState) { s.Header.RobotId = "ugv-002" },
		"missing header":     func(s *urpv1.RobotState) { s.Header = nil },
		"NaN latitude":       func(s *urpv1.RobotState) { s.Position.LatitudeDeg = math.NaN() },
		"Inf nested":         func(s *urpv1.RobotState) { s.LinearVelocityBodyMps = &urpv1.Vector3{X: math.Inf(1)} },
		"lat out of range":   func(s *urpv1.RobotState) { s.Position.LatitudeDeg = 91 },
		"heading 360":        func(s *urpv1.RobotState) { s.HeadingDeg = 360 },
		"battery 101":        func(s *urpv1.RobotState) { s.Battery.Percent = 101 },
		"valid w/o position": func(s *urpv1.RobotState) { s.Position = nil },
		"negative speed":     func(s *urpv1.RobotState) { s.GroundSpeedMps = proto.Float64(-1) },
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			s := validState()
			mutate(s)
			if err := ValidateState(s, "ugv-001"); !errors.Is(err, ErrInvalid) {
				t.Fatalf("expected ErrInvalid, got %v", err)
			}
		})
	}
}

func TestRobotIDFromSubjectRejectsWildcards(t *testing.T) {
	for _, subj := range []string{"robot.*.telemetry.state", "robot.>.x", "robot.UGV.x", "fleet.ugv-001.x", "robot.a.x"} {
		if _, err := RobotIDFromSubject(subj); err == nil {
			t.Errorf("%q accepted", subj)
		}
	}
	id, err := RobotIDFromSubject(Subject("usv-001", SuffixState))
	if err != nil || id != "usv-001" {
		t.Fatalf("got %q, %v", id, err)
	}
}

func TestSequenceTracker(t *testing.T) {
	tr := NewSequenceTracker()
	steps := []struct {
		session string
		seq     uint64
		want    bool
	}{
		{"a", 1, true}, {"a", 2, true}, {"a", 2, false}, {"a", 1, false}, {"a", 5, true},
		{"b", 1, true}, // agent restarted: new session resets
		{"b", 1, false},
	}
	for i, s := range steps {
		if got := tr.Accept("r", s.session, s.seq); got != s.want {
			t.Fatalf("step %d (%s,%d): got %v want %v", i, s.session, s.seq, got, s.want)
		}
	}
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// Golden frame conversions (ADR-006). A failure here means a robot would
// move in the wrong direction.
func TestFrameConversionsGolden(t *testing.T) {
	east := &urpv1.Vector3{X: 1}
	ned := ENUToNED(east)
	if !near(ned.X, 0) || !near(ned.Y, 1) || !near(ned.Z, 0) {
		t.Fatalf("ENU east -> NED %v, want (0,1,0)", ned)
	}
	up := ENUToNED(&urpv1.Vector3{Z: 1})
	if !near(up.Z, -1) {
		t.Fatalf("ENU up -> NED z=%v, want -1", up.Z)
	}
	left := FLUToFRD(&urpv1.Vector3{Y: 1})
	if !near(left.Y, -1) {
		t.Fatalf("FLU left -> FRD y=%v, want -1", left.Y)
	}
	v := &urpv1.Vector3{X: 1.5, Y: -2, Z: 0.25}
	if r := NEDToENU(ENUToNED(v)); !proto.Equal(r, v) {
		t.Fatalf("ENU round trip %v != %v", r, v)
	}
	if r := FRDToFLU(FLUToFRD(v)); !proto.Equal(r, v) {
		t.Fatalf("FLU round trip %v != %v", r, v)
	}
}

func TestHeadingYaw(t *testing.T) {
	cases := []struct{ heading, yaw float64 }{
		{0, math.Pi / 2},    // north
		{90, 0},             // east
		{180, -math.Pi / 2}, // south
		{270, math.Pi},      // west
	}
	for _, c := range cases {
		if y := HeadingToENUYaw(c.heading); !near(y, c.yaw) {
			t.Errorf("heading %v -> yaw %v, want %v", c.heading, y, c.yaw)
		}
		if h := ENUYawToHeading(c.yaw); !near(h, c.heading) {
			t.Errorf("yaw %v -> heading %v, want %v", c.yaw, h, c.heading)
		}
		if y := QuaternionToYaw(YawToQuaternion(c.yaw)); !near(NormalizeAngle(y-c.yaw), 0) {
			t.Errorf("quaternion round trip %v -> %v", c.yaw, y)
		}
	}
	if h := NormalizeHeading(-10); !near(h, 350) {
		t.Errorf("NormalizeHeading(-10) = %v", h)
	}
}

func TestMissionChecksum(t *testing.T) {
	m := &urpv1.Mission{MissionId: "m", Version: 1, Name: "a", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV,
		Items: []*urpv1.MissionItem{{Kind: urpv1.MissionItemKind_MISSION_ITEM_KIND_WAYPOINT, Position: &urpv1.GeoPosition{LatitudeDeg: 1, LongitudeDeg: 2}}}}
	sum := MissionChecksum(m)
	renamed := proto.Clone(m).(*urpv1.Mission)
	renamed.Name, renamed.Version, renamed.MissionId = "b", 7, "other"
	if MissionChecksum(renamed) != sum {
		t.Fatal("checksum must ignore identity fields")
	}
	moved := proto.Clone(m).(*urpv1.Mission)
	moved.Items[0].Position.LatitudeDeg = 1.0000001
	if MissionChecksum(moved) == sum {
		t.Fatal("checksum must change when a waypoint moves")
	}
	if len(sum) != 64 {
		t.Fatalf("expected hex sha256, got %q", sum)
	}
}

func TestNegotiateProtocol(t *testing.T) {
	for _, tc := range []struct {
		min, max, want string
		ok             bool
	}{
		{"1.0", "1.0", "1.0", true},
		{"1.0", "1.9", "1.0", true}, // newer minor on robot: speak our 1.0
		{"0.9", "1.0", "1.0", true},
		{"1.3", "1.5", "1.0", true}, // same major is wire compatible (additive only)
		{"2.0", "2.1", "", false},   // robot dropped v1
		{"0.1", "0.9", "", false},   // robot too old
		{"", "", "", false},         // must be declared
		{"1.0", "", "", false},
		{"1.x", "1.0", "", false},
		{"1.2", "1.0", "", false}, // min > max
	} {
		got, err := NegotiateProtocol(tc.min, tc.max)
		if (err == nil) != tc.ok || got != tc.want {
			t.Errorf("NegotiateProtocol(%q,%q) = %q, %v; want %q ok=%v", tc.min, tc.max, got, err, tc.want, tc.ok)
		}
		if err != nil && !errors.Is(err, ErrIncompatible) {
			t.Errorf("NegotiateProtocol(%q,%q): error %v is not ErrIncompatible", tc.min, tc.max, err)
		}
	}
}

func TestCheckHeaderRejectsForeignMajor(t *testing.T) {
	h := func(v string) *urpv1.Header {
		return &urpv1.Header{RobotId: "r1", SourceTimeUnixNs: 1, SchemaVersion: v}
	}
	for v, ok := range map[string]bool{"1.0": true, "1.4": true, "": true, "2.0": false, "garbage": false} {
		if err := CheckHeader(h(v), "r1"); (err == nil) != ok {
			t.Errorf("schema_version %q: err=%v, want ok=%v", v, err, ok)
		}
	}
}

func TestSchemaVersionMatchesMajor(t *testing.T) {
	v, err := parseVersion(SchemaVersion)
	if err != nil || v.major != schemaMajor {
		t.Fatalf("SchemaVersion %q does not match schemaMajor %d", SchemaVersion, schemaMajor)
	}
}
