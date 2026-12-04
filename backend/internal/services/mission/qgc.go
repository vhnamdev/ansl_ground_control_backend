// QGroundControl .plan import and export.

package mission

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

// QGroundControl .plan interoperability (file format v1, mission v2).
// Reference: https://docs.qgroundcontrol.com/master/en/qgc-dev-guide/file_formats/plan.html
//
// Only the MAV_CMDs that map 1:1 onto URP mission items are supported;
// anything else (complex survey items, DO_* commands other than speed
// changes) is skipped with a warning rather than guessed.

// MAV_CMD values.
const (
	mavCmdNavWaypoint   = 16
	mavCmdNavLoiterUnl  = 17
	mavCmdNavLoiterTime = 19
	mavCmdNavRTL        = 20
	mavCmdNavLand       = 21
	mavCmdNavTakeoff    = 22
	mavCmdDoChangeSpeed = 178
)

// MAV_FRAME values.
const (
	mavFrameGlobal            = 0
	mavFrameGlobalRelativeAlt = 3
	mavFrameGlobalTerrainAlt  = 10
	mavFrameMission           = 2
)

// MAV_TYPE values used for vehicle inference.
const (
	mavTypeGroundRover = 10
	mavTypeSurfaceBoat = 11
)

type qgcPlan struct {
	FileType      string        `json:"fileType"`
	GroundStation string        `json:"groundStation"`
	Version       int           `json:"version"`
	Mission       qgcMission    `json:"mission"`
	GeoFence      qgcGeoFence   `json:"geoFence"`
	RallyPoints   qgcRallyPoint `json:"rallyPoints"`
}

type qgcMission struct {
	Version             int       `json:"version"`
	FirmwareType        int       `json:"firmwareType"`
	VehicleType         int       `json:"vehicleType"`
	CruiseSpeed         float64   `json:"cruiseSpeed"`
	HoverSpeed          float64   `json:"hoverSpeed"`
	PlannedHomePosition []float64 `json:"plannedHomePosition"`
	Items               []qgcItem `json:"items"`
}

type qgcItem struct {
	Type         string     `json:"type"`
	Command      int        `json:"command,omitempty"`
	Frame        int        `json:"frame"`
	Params       []*float64 `json:"params,omitempty"`
	AutoContinue bool       `json:"autoContinue"`
	DoJumpID     int        `json:"doJumpId,omitempty"`
	ComplexType  string     `json:"complexItemType,omitempty"`
}

type qgcGeoFence struct {
	Version  int          `json:"version"`
	Circles  []any        `json:"circles"`
	Polygons []qgcPolygon `json:"polygons"`
}

type qgcPolygon struct {
	Inclusion bool        `json:"inclusion"`
	Version   int         `json:"version"`
	Polygon   [][]float64 `json:"polygon"`
}

type qgcRallyPoint struct {
	Version int   `json:"version"`
	Points  []any `json:"points"`
}

func param(p []*float64, i int) float64 {
	if i < len(p) && p[i] != nil {
		return *p[i]
	}
	return 0
}

func altitudeRef(frame int) urpv1.AltitudeReference {
	switch frame {
	case mavFrameGlobal:
		return urpv1.AltitudeReference_ALTITUDE_REFERENCE_MSL
	case mavFrameGlobalTerrainAlt:
		return urpv1.AltitudeReference_ALTITUDE_REFERENCE_AGL
	default:
		return urpv1.AltitudeReference_ALTITUDE_REFERENCE_REL_HOME
	}
}

func frameFor(ref urpv1.AltitudeReference) int {
	switch ref {
	case urpv1.AltitudeReference_ALTITUDE_REFERENCE_MSL:
		return mavFrameGlobal
	case urpv1.AltitudeReference_ALTITUDE_REFERENCE_AGL:
		return mavFrameGlobalTerrainAlt
	default:
		return mavFrameGlobalRelativeAlt
	}
}

func inferVehicle(mavType int) urpv1.VehicleType {
	switch mavType {
	case mavTypeGroundRover:
		return urpv1.VehicleType_VEHICLE_TYPE_UGV
	case mavTypeSurfaceBoat:
		return urpv1.VehicleType_VEHICLE_TYPE_USV
	case 0:
		return urpv1.VehicleType_VEHICLE_TYPE_UNSPECIFIED
	default:
		return urpv1.VehicleType_VEHICLE_TYPE_UAV
	}
}

// ImportQGC converts a .plan file into a MissionPlan.
func ImportQGC(raw string, name string, override urpv1.VehicleType) (*apiv1.MissionPlan, []string, error) {
	var f qgcPlan
	if err := json.Unmarshal([]byte(raw), &f); err != nil {
		return nil, nil, fmt.Errorf("not valid JSON: %w", err)
	}
	if f.FileType != "Plan" {
		return nil, nil, errors.New(`fileType must be "Plan"`)
	}
	vt := override
	if vt == urpv1.VehicleType_VEHICLE_TYPE_UNSPECIFIED {
		vt = inferVehicle(f.Mission.VehicleType)
	}
	if vt == urpv1.VehicleType_VEHICLE_TYPE_UNSPECIFIED {
		return nil, nil, errors.New("cannot infer vehicle type; pass vehicle_type")
	}
	plan := &apiv1.MissionPlan{Name: strings.TrimSpace(name), VehicleType: vt, Geofence: &urpv1.Geofence{}}
	if plan.Name == "" {
		plan.Name = "Imported QGC plan"
	}
	speed := f.Mission.CruiseSpeed
	if vt == urpv1.VehicleType_VEHICLE_TYPE_UAV && f.Mission.HoverSpeed > 0 {
		speed = f.Mission.HoverSpeed
	}
	if speed > 0 {
		plan.Defaults = &urpv1.MissionDefaults{SpeedMps: speed}
	}

	var warnings []string
	legSpeed := 0.0
	for i, it := range f.Mission.Items {
		if it.Type != "SimpleItem" {
			warnings = append(warnings, fmt.Sprintf("item %d: %s %q not supported, skipped", i, it.Type, it.ComplexType))
			continue
		}
		if it.Frame == mavFrameMission && it.Command != mavCmdDoChangeSpeed && it.Command != mavCmdNavRTL {
			warnings = append(warnings, fmt.Sprintf("item %d: MAV_CMD %d in MISSION frame not supported, skipped", i, it.Command))
			continue
		}
		pos := &urpv1.GeoPosition{
			LatitudeDeg: param(it.Params, 4), LongitudeDeg: param(it.Params, 5), AltitudeM: param(it.Params, 6),
			AltitudeReference: altitudeRef(it.Frame),
		}
		if vt != urpv1.VehicleType_VEHICLE_TYPE_UAV {
			pos.AltitudeM, pos.AltitudeReference = 0, urpv1.AltitudeReference_ALTITUDE_REFERENCE_UNSPECIFIED
		}
		mi := &urpv1.MissionItem{Position: pos, SpeedMps: legSpeed}
		switch it.Command {
		case mavCmdNavWaypoint:
			mi.Kind = urpv1.MissionItemKind_MISSION_ITEM_KIND_WAYPOINT
			mi.HoldS = param(it.Params, 0)
			mi.AcceptanceRadiusM = param(it.Params, 1)
		case mavCmdNavLoiterTime:
			mi.Kind = urpv1.MissionItemKind_MISSION_ITEM_KIND_LOITER
			mi.HoldS = param(it.Params, 0)
		case mavCmdNavLoiterUnl:
			mi.Kind = urpv1.MissionItemKind_MISSION_ITEM_KIND_LOITER
			mi.HoldS = maxHoldSeconds
			warnings = append(warnings, fmt.Sprintf("item %d: unlimited loiter converted to %0.fs loiter", i, maxHoldSeconds))
		case mavCmdNavTakeoff:
			mi.Kind = urpv1.MissionItemKind_MISSION_ITEM_KIND_TAKEOFF
		case mavCmdNavLand:
			mi.Kind = urpv1.MissionItemKind_MISSION_ITEM_KIND_LAND
		case mavCmdNavRTL:
			mi = &urpv1.MissionItem{Kind: urpv1.MissionItemKind_MISSION_ITEM_KIND_RETURN_HOME}
		case mavCmdDoChangeSpeed:
			if s := param(it.Params, 1); s > 0 {
				legSpeed = s
			}
			continue
		default:
			warnings = append(warnings, fmt.Sprintf("item %d: MAV_CMD %d not supported, skipped", i, it.Command))
			continue
		}
		plan.Items = append(plan.Items, mi)
	}
	for i, poly := range f.GeoFence.Polygons {
		gp := &urpv1.GeoPolygon{}
		for _, v := range poly.Polygon {
			if len(v) < 2 {
				return nil, warnings, fmt.Errorf("geofence polygon %d has a malformed vertex", i)
			}
			gp.Vertices = append(gp.Vertices, &urpv1.LatLng{LatitudeDeg: v[0], LongitudeDeg: v[1]})
		}
		if poly.Inclusion {
			plan.Geofence.Inclusion = append(plan.Geofence.Inclusion, gp)
		} else {
			plan.Geofence.Exclusion = append(plan.Geofence.Exclusion, gp)
		}
	}
	if len(f.GeoFence.Circles) > 0 {
		warnings = append(warnings, "circular geofences are not supported and were skipped")
	}
	return plan, warnings, nil
}

// ExportQGC renders a plan as a QGroundControl .plan file.
func ExportQGC(plan *apiv1.MissionPlan) (string, error) {
	f := qgcPlan{
		FileType: "Plan", GroundStation: "ANSL Ground Control", Version: 1,
		Mission: qgcMission{
			Version: 2, FirmwareType: 12, // MAV_AUTOPILOT_PX4; ArduPilot reads it too
			Items: []qgcItem{},
		},
		GeoFence:    qgcGeoFence{Version: 2, Circles: []any{}, Polygons: []qgcPolygon{}},
		RallyPoints: qgcRallyPoint{Version: 2, Points: []any{}},
	}
	switch plan.GetVehicleType() {
	case urpv1.VehicleType_VEHICLE_TYPE_UGV, urpv1.VehicleType_VEHICLE_TYPE_QUADRUPED:
		f.Mission.VehicleType = mavTypeGroundRover
	case urpv1.VehicleType_VEHICLE_TYPE_USV:
		f.Mission.VehicleType = mavTypeSurfaceBoat
	default:
		f.Mission.VehicleType = 2 // MAV_TYPE_QUADROTOR
	}
	f.Mission.CruiseSpeed = plan.GetDefaults().GetSpeedMps()
	f.Mission.HoverSpeed = plan.GetDefaults().GetSpeedMps()
	f.Mission.PlannedHomePosition = []float64{0, 0, 0}

	ptr := func(x float64) *float64 { return &x }
	null := (*float64)(nil)
	jump := 1
	add := func(cmd, frame int, params []*float64) {
		f.Mission.Items = append(f.Mission.Items, qgcItem{Type: "SimpleItem", Command: cmd, Frame: frame, Params: params, AutoContinue: true, DoJumpID: jump})
		jump++
	}
	lastSpeed := 0.0
	for _, it := range plan.GetItems() {
		if s := it.GetSpeedMps(); s > 0 && s != lastSpeed {
			add(mavCmdDoChangeSpeed, mavFrameMission, []*float64{ptr(1), ptr(s), ptr(-1), ptr(0), ptr(0), ptr(0), ptr(0)})
			lastSpeed = s
		}
		p := it.GetPosition()
		frame := frameFor(p.GetAltitudeReference())
		lat, lng, alt := ptr(p.GetLatitudeDeg()), ptr(p.GetLongitudeDeg()), ptr(p.GetAltitudeM())
		switch it.GetKind() {
		case urpv1.MissionItemKind_MISSION_ITEM_KIND_WAYPOINT:
			add(mavCmdNavWaypoint, frame, []*float64{ptr(it.GetHoldS()), ptr(it.GetAcceptanceRadiusM()), ptr(0), null, lat, lng, alt})
		case urpv1.MissionItemKind_MISSION_ITEM_KIND_LOITER:
			add(mavCmdNavLoiterTime, frame, []*float64{ptr(it.GetHoldS()), ptr(0), ptr(0), null, lat, lng, alt})
		case urpv1.MissionItemKind_MISSION_ITEM_KIND_TAKEOFF:
			add(mavCmdNavTakeoff, frame, []*float64{ptr(0), ptr(0), ptr(0), null, lat, lng, alt})
		case urpv1.MissionItemKind_MISSION_ITEM_KIND_LAND:
			add(mavCmdNavLand, frame, []*float64{ptr(0), ptr(0), ptr(0), null, lat, lng, alt})
		case urpv1.MissionItemKind_MISSION_ITEM_KIND_RETURN_HOME:
			add(mavCmdNavRTL, mavFrameMission, []*float64{ptr(0), ptr(0), ptr(0), ptr(0), ptr(0), ptr(0), ptr(0)})
		default:
			return "", fmt.Errorf("cannot export item kind %s", it.GetKind())
		}
	}
	for _, poly := range plan.GetGeofence().GetInclusion() {
		f.GeoFence.Polygons = append(f.GeoFence.Polygons, exportPolygon(poly, true))
	}
	for _, poly := range plan.GetGeofence().GetExclusion() {
		f.GeoFence.Polygons = append(f.GeoFence.Polygons, exportPolygon(poly, false))
	}
	b, err := json.MarshalIndent(f, "", "    ")
	return string(b), err
}

func exportPolygon(p *urpv1.GeoPolygon, inclusion bool) qgcPolygon {
	out := qgcPolygon{Inclusion: inclusion, Version: 1}
	for _, v := range p.GetVertices() {
		out.Polygon = append(out.Polygon, []float64{v.GetLatitudeDeg(), v.GetLongitudeDeg()})
	}
	return out
}
