package mission

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/geo"
)

var home = geo.Point{Lat: 21.0288, Lng: 105.8525}

func wp(e, n float64) *urpv1.MissionItem {
	p := geo.OffsetENU(home, e, n)
	return &urpv1.MissionItem{Kind: urpv1.MissionItemKind_MISSION_ITEM_KIND_WAYPOINT, Position: &urpv1.GeoPosition{LatitudeDeg: p.Lat, LongitudeDeg: p.Lng}}
}

func box(e0, n0, e1, n1 float64) *urpv1.GeoPolygon {
	var vs []*urpv1.LatLng
	for _, c := range [][2]float64{{e0, n0}, {e1, n0}, {e1, n1}, {e0, n1}} {
		p := geo.OffsetENU(home, c[0], c[1])
		vs = append(vs, &urpv1.LatLng{LatitudeDeg: p.Lat, LongitudeDeg: p.Lng})
	}
	return &urpv1.GeoPolygon{Vertices: vs}
}

func ugvPlan() *apiv1.MissionPlan {
	return &apiv1.MissionPlan{
		Name: "test", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV,
		Items:    []*urpv1.MissionItem{wp(0, 0), wp(50, 0), wp(50, 50)},
		Geofence: &urpv1.Geofence{Inclusion: []*urpv1.GeoPolygon{box(-10, -10, 100, 100)}},
	}
}

func codes(r *apiv1.ValidationResult) string {
	var cs []string
	for _, is := range r.GetIssues() {
		cs = append(cs, is.GetCode())
	}
	return strings.Join(cs, ",")
}

func TestValidPlan(t *testing.T) {
	r := Validate(ugvPlan(), nil)
	if !r.GetValid() {
		t.Fatalf("issues: %s", codes(r))
	}
	if r.GetTotalDistanceM() < 99 || r.GetTotalDistanceM() > 101 {
		t.Fatalf("distance %.2f, want ~100", r.GetTotalDistanceM())
	}
}

func TestValidationErrors(t *testing.T) {
	cases := map[string]struct {
		mutate func(p *apiv1.MissionPlan)
		code   string
	}{
		"no name":            {func(p *apiv1.MissionPlan) { p.Name = " " }, "mission.name_required"},
		"no items":           {func(p *apiv1.MissionPlan) { p.Items = nil }, "mission.empty"},
		"outside fence":      {func(p *apiv1.MissionPlan) { p.Items = append(p.Items, wp(500, 0)) }, "item.outside_geofence"},
		"in exclusion":       {func(p *apiv1.MissionPlan) { p.Geofence.Exclusion = []*urpv1.GeoPolygon{box(40, -5, 60, 5)} }, "item.inside_exclusion"},
		"leg crosses zone":   {func(p *apiv1.MissionPlan) { p.Geofence.Exclusion = []*urpv1.GeoPolygon{box(20, -5, 30, 5)} }, "leg.crosses_exclusion"},
		"null island":        {func(p *apiv1.MissionPlan) { p.Items[1].Position = &urpv1.GeoPosition{} }, "item.position_invalid"},
		"too fast for UGV":   {func(p *apiv1.MissionPlan) { p.Items[1].SpeedMps = 10 }, "item.speed_out_of_range"},
		"takeoff on UGV":     {func(p *apiv1.MissionPlan) { p.Items[0].Kind = urpv1.MissionItemKind_MISSION_ITEM_KIND_TAKEOFF }, "item.kind_unsupported"},
		"self-intersecting":  {func(p *apiv1.MissionPlan) { v := p.Geofence.Inclusion[0].Vertices; v[1], v[2] = v[2], v[1] }, "geofence.self_intersecting"},
		"no vehicle type":    {func(p *apiv1.MissionPlan) { p.VehicleType = 0 }, "mission.vehicle_type_required"},
		"negative hold time": {func(p *apiv1.MissionPlan) { p.Items[0].HoldS = -1 }, "item.hold_out_of_range"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			p := ugvPlan()
			tc.mutate(p)
			r := Validate(p, nil)
			if r.GetValid() || !strings.Contains(codes(r), tc.code) {
				t.Fatalf("want invalid with %s, got valid=%v %s", tc.code, r.GetValid(), codes(r))
			}
		})
	}
}

func TestUAVRules(t *testing.T) {
	alt := func(it *urpv1.MissionItem, a float64) *urpv1.MissionItem {
		it.Position.AltitudeM, it.Position.AltitudeReference = a, urpv1.AltitudeReference_ALTITUDE_REFERENCE_REL_HOME
		return it
	}
	takeoff := alt(wp(0, 0), 10)
	takeoff.Kind = urpv1.MissionItemKind_MISSION_ITEM_KIND_TAKEOFF
	p := &apiv1.MissionPlan{Name: "uav", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UAV,
		Items:    []*urpv1.MissionItem{takeoff, alt(wp(30, 0), 20), {Kind: urpv1.MissionItemKind_MISSION_ITEM_KIND_RETURN_HOME}},
		Geofence: &urpv1.Geofence{MaxAltitudeM: 50}}
	if r := Validate(p, nil); !r.GetValid() {
		t.Fatalf("valid UAV plan rejected: %s", codes(r))
	}
	p2 := proto.Clone(p).(*apiv1.MissionPlan)
	p2.Items = p2.Items[1:]
	if r := Validate(p2, nil); !strings.Contains(codes(r), "uav.takeoff_first") {
		t.Fatalf("missing takeoff not flagged: %s", codes(r))
	}
	p3 := proto.Clone(p).(*apiv1.MissionPlan)
	p3.Items[1].Position.AltitudeM = 80
	if r := Validate(p3, nil); !strings.Contains(codes(r), "uav.altitude_above_fence") {
		t.Fatalf("ceiling not enforced: %s", codes(r))
	}
	p4 := proto.Clone(p).(*apiv1.MissionPlan)
	p4.Items[1].Position.AltitudeReference = urpv1.AltitudeReference_ALTITUDE_REFERENCE_UNSPECIFIED
	if r := Validate(p4, nil); !strings.Contains(codes(r), "uav.altitude_reference") {
		t.Fatalf("implicit altitude reference accepted: %s", codes(r))
	}
}

func TestRobotCapabilityChecks(t *testing.T) {
	robot := &apiv1.Robot{RobotId: "usv-001", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_USV,
		Capabilities: &urpv1.CapabilitySet{Missions: &urpv1.MissionCapability{Supported: true, ItemKinds: []urpv1.MissionItemKind{1}, MaxItems: 2}}}
	r := Validate(ugvPlan(), robot)
	for _, c := range []string{"robot.vehicle_type_mismatch", "mission.too_many_items"} {
		if !strings.Contains(codes(r), c) {
			t.Errorf("missing %s in %s", c, codes(r))
		}
	}
}

func TestQGCRoundTrip(t *testing.T) {
	p := ugvPlan()
	p.Items[1].SpeedMps = 1.5
	p.Items[2].HoldS = 5
	p.Items = append(p.Items, &urpv1.MissionItem{Kind: urpv1.MissionItemKind_MISSION_ITEM_KIND_RETURN_HOME})
	raw, err := ExportQGC(p)
	if err != nil {
		t.Fatal(err)
	}
	back, warnings, err := ImportQGC(raw, "rt", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings: %v", warnings)
	}
	if back.GetVehicleType() != urpv1.VehicleType_VEHICLE_TYPE_UGV || len(back.GetItems()) != 4 {
		t.Fatalf("got %s with %d items", back.GetVehicleType(), len(back.GetItems()))
	}
	if back.GetItems()[1].GetSpeedMps() != 1.5 || back.GetItems()[2].GetHoldS() != 5 {
		t.Fatalf("speed/hold lost: %v", back.GetItems())
	}
	if back.GetItems()[3].GetKind() != urpv1.MissionItemKind_MISSION_ITEM_KIND_RETURN_HOME {
		t.Fatal("RTL lost")
	}
	if len(back.GetGeofence().GetInclusion()) != 1 {
		t.Fatal("geofence lost")
	}
	if r := Validate(back, nil); !r.GetValid() {
		t.Fatalf("round-tripped plan invalid: %s", codes(r))
	}
}

func TestQGCImportSkipsUnsupported(t *testing.T) {
	raw := `{"fileType":"Plan","version":1,"mission":{"vehicleType":2,"items":[
		{"type":"ComplexItem","complexItemType":"survey"},
		{"type":"SimpleItem","command":22,"frame":3,"params":[0,0,0,null,21.0288,105.8525,15]},
		{"type":"SimpleItem","command":183,"frame":2,"params":[1,1500,0,0,0,0,0]}
	]},"geoFence":{"polygons":[],"circles":[{"circle":{}}]}}`
	p, warnings, err := ImportQGC(raw, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if p.GetVehicleType() != urpv1.VehicleType_VEHICLE_TYPE_UAV || len(p.GetItems()) != 1 {
		t.Fatalf("got %s/%d items", p.GetVehicleType(), len(p.GetItems()))
	}
	if len(warnings) != 3 {
		t.Fatalf("expected 3 warnings, got %v", warnings)
	}
	if _, _, err := ImportQGC(`{"fileType":"Other"}`, "", 0); err == nil {
		t.Fatal("non-plan file accepted")
	}
}

func TestRouteWKT(t *testing.T) {
	if w := routeWKT(ugvPlan().GetItems()); !strings.HasPrefix(w, "LINESTRING(105.85") {
		t.Fatalf("WKT must be lon lat order: %s", w)
	}
	if w := routeWKT([]*urpv1.MissionItem{wp(0, 0)}); w != "" {
		t.Fatal("single point is not a line")
	}
}

func TestTargetedMissionRequiresExplicitCapability(t *testing.T) {
	for _, caps := range []*urpv1.CapabilitySet{nil, {}, {Missions: &urpv1.MissionCapability{Supported: false}}} {
		r := Validate(ugvPlan(), &apiv1.Robot{RobotId: "contract-only", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV, Capabilities: caps})
		if r.GetValid() || !strings.Contains(codes(r), "robot.missions_unsupported") {
			t.Fatalf("missing mission declaration accepted: %s", codes(r))
		}
	}
	robot := &apiv1.Robot{RobotId: "contract-only", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV, Capabilities: &urpv1.CapabilitySet{Missions: &urpv1.MissionCapability{Supported: true, ItemKinds: []urpv1.MissionItemKind{1}, MaxItems: 10, Geofence: true}}}
	if r := Validate(ugvPlan(), robot); !r.GetValid() {
		t.Fatalf("declared waypoint mission rejected: %s", codes(r))
	}
	robot.Capabilities.Missions.ItemKinds = nil
	if r := Validate(ugvPlan(), robot); r.GetValid() {
		t.Fatal("malformed mission declaration accepted")
	}
	// Generic drafts can still be validated before selecting a target robot.
	if r := Validate(ugvPlan(), nil); !r.GetValid() {
		t.Fatalf("generic draft broken: %s", codes(r))
	}
}

func TestUnknownMissionExtensionCannotEnableUnknownItem(t *testing.T) {
	p := ugvPlan()
	p.Items[0].Kind = 999
	robot := &apiv1.Robot{RobotId: "contract-only", VehicleType: 1, Capabilities: &urpv1.CapabilitySet{Missions: &urpv1.MissionCapability{Supported: true, ItemKinds: []urpv1.MissionItemKind{1, 999}, Geofence: true}}}
	r := Validate(p, robot)
	if r.GetValid() || !strings.Contains(codes(r), "item.kind_unsupported") {
		t.Fatalf("unknown extension was executable: %s", codes(r))
	}
}

func TestMissionUploadTargetBinding(t *testing.T) {
	bound := &apiv1.MissionRecord{Plan: &apiv1.MissionPlan{RobotId: "ugv-201"}}
	if missionBoundToOtherRobot(bound, "ugv-201") {
		t.Fatal("mission rejected for its bound robot")
	}
	if !missionBoundToOtherRobot(bound, "ugv-202") {
		t.Fatal("mission bound to ugv-201 accepted for ugv-202")
	}
	unbound := &apiv1.MissionRecord{Plan: &apiv1.MissionPlan{}}
	if missionBoundToOtherRobot(unbound, "ugv-202") {
		t.Fatal("unbound mission cannot be reused on a compatible robot")
	}
}
