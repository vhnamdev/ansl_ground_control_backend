// Mission validation: positions, speeds, geofences and per-vehicle rules.

package mission

import (
	"fmt"
	"math"
	"slices"
	"strings"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/geo"
	"github.com/ansl/ground-control/backend/internal/urp"
)

// vehicleProfile holds conservative planning limits used when the robot does
// not declare its own (via capabilities) or no robot is targeted.
type vehicleProfile struct {
	maxSpeedMps      float64
	defaultSpeedMps  float64
	defaultAcceptM   float64
	allowedKinds     []urpv1.MissionItemKind
	requiresAltitude bool
}

var profiles = map[urpv1.VehicleType]vehicleProfile{
	urpv1.VehicleType_VEHICLE_TYPE_UGV: {
		maxSpeedMps: 3, defaultSpeedMps: 1, defaultAcceptM: 1,
		allowedKinds: []urpv1.MissionItemKind{urpv1.MissionItemKind_MISSION_ITEM_KIND_WAYPOINT, urpv1.MissionItemKind_MISSION_ITEM_KIND_LOITER, urpv1.MissionItemKind_MISSION_ITEM_KIND_RETURN_HOME},
	},
	urpv1.VehicleType_VEHICLE_TYPE_USV: {
		maxSpeedMps: 5, defaultSpeedMps: 1.5, defaultAcceptM: 3,
		allowedKinds: []urpv1.MissionItemKind{urpv1.MissionItemKind_MISSION_ITEM_KIND_WAYPOINT, urpv1.MissionItemKind_MISSION_ITEM_KIND_LOITER, urpv1.MissionItemKind_MISSION_ITEM_KIND_RETURN_HOME},
	},
	urpv1.VehicleType_VEHICLE_TYPE_UAV: {
		maxSpeedMps: 15, defaultSpeedMps: 5, defaultAcceptM: 2, requiresAltitude: true,
		allowedKinds: []urpv1.MissionItemKind{urpv1.MissionItemKind_MISSION_ITEM_KIND_WAYPOINT, urpv1.MissionItemKind_MISSION_ITEM_KIND_LOITER,
			urpv1.MissionItemKind_MISSION_ITEM_KIND_TAKEOFF, urpv1.MissionItemKind_MISSION_ITEM_KIND_LAND, urpv1.MissionItemKind_MISSION_ITEM_KIND_RETURN_HOME},
	},
	urpv1.VehicleType_VEHICLE_TYPE_QUADRUPED: {
		maxSpeedMps: 1, defaultSpeedMps: 0.6, defaultAcceptM: 1,
		allowedKinds: []urpv1.MissionItemKind{urpv1.MissionItemKind_MISSION_ITEM_KIND_WAYPOINT, urpv1.MissionItemKind_MISSION_ITEM_KIND_LOITER, urpv1.MissionItemKind_MISSION_ITEM_KIND_RETURN_HOME},
	},
}

const (
	defaultMaxItems     = 500
	maxAcceptanceRadius = 100.0
	maxHoldSeconds      = 3600.0
	maxLegWarnM         = 10_000.0
	duplicateWarnM      = 0.5
	maxNameLength       = 200
)

// hasPosition reports whether an item kind carries a meaningful position.
func hasPosition(k urpv1.MissionItemKind) bool {
	return k != urpv1.MissionItemKind_MISSION_ITEM_KIND_RETURN_HOME
}

type validator struct {
	res apiv1.ValidationResult
}

func (v *validator) add(sev apiv1.IssueSeverity, idx int, code, format string, args ...any) {
	v.res.Issues = append(v.res.Issues, &apiv1.ValidationIssue{
		Severity: sev, Code: code, Message: fmt.Sprintf(format, args...), ItemIndex: int32(idx),
	})
}
func (v *validator) err(idx int, code, format string, args ...any) {
	v.add(apiv1.IssueSeverity_ISSUE_SEVERITY_ERROR, idx, code, format, args...)
}
func (v *validator) warn(idx int, code, format string, args ...any) {
	v.add(apiv1.IssueSeverity_ISSUE_SEVERITY_WARNING, idx, code, format, args...)
}

func finite(xs ...float64) bool {
	for _, x := range xs {
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return false
		}
	}
	return true
}

func toPoint(ll *urpv1.LatLng) geo.Point {
	return geo.Point{Lat: ll.GetLatitudeDeg(), Lng: ll.GetLongitudeDeg()}
}

func posPoint(p *urpv1.GeoPosition) geo.Point {
	return geo.Point{Lat: p.GetLatitudeDeg(), Lng: p.GetLongitudeDeg()}
}

// Validate checks a plan. robot may be nil; when given, the plan is checked
// against the robot's registered vehicle type and announced capabilities.
// The result is deterministic and has no side effects.
func Validate(plan *apiv1.MissionPlan, robot *apiv1.Robot) *apiv1.ValidationResult {
	v := &validator{}
	if strings.TrimSpace(plan.GetName()) == "" {
		v.err(-1, "mission.name_required", "mission name is required")
	} else if len(plan.GetName()) > maxNameLength {
		v.err(-1, "mission.name_too_long", "mission name exceeds %d characters", maxNameLength)
	}
	prof, ok := profiles[plan.GetVehicleType()]
	if !ok {
		v.err(-1, "mission.vehicle_type_required", "vehicle_type must be UGV, USV, UAV or QUADRUPED")
		return v.finish()
	}

	maxItems := defaultMaxItems
	maxSpeed := prof.maxSpeedMps
	allowed := prof.allowedKinds
	if robot != nil {
		if robot.GetVehicleType() != plan.GetVehicleType() {
			v.err(-1, "robot.vehicle_type_mismatch", "robot %s is a %s, mission is for %s",
				robot.GetRobotId(), robot.GetVehicleType(), plan.GetVehicleType())
		}
		if err := urp.ValidateCapabilities(robot.GetCapabilities()); err != nil {
			v.err(-1, "robot.capabilities_invalid", "robot capability contract unavailable or invalid: %v", err)
		}
		mc := robot.GetCapabilities().GetMissions()
		if !mc.GetSupported() {
			v.err(-1, "robot.missions_unsupported", "robot %s does not declare mission support", robot.GetRobotId())
		} else {
			if mc.GetMaxItems() > 0 {
				maxItems = int(mc.GetMaxItems())
			}
			allowed = mc.GetItemKinds()
			if plan.GetGeofence() != nil && !mc.GetGeofence() {
				v.err(-1, "robot.geofence_unsupported", "robot does not declare mission geofence support")
			}
		}
		for _, c := range robot.GetCapabilities().GetControls() {
			if c.GetKind() == urpv1.CommandKind_COMMAND_KIND_VELOCITY_SETPOINT && c.GetLimits().GetMaxLinearXMps() > 0 {
				maxSpeed = math.Min(maxSpeed, c.GetLimits().GetMaxLinearXMps())
			}
		}
	}

	defaults := plan.GetDefaults()
	if defaults != nil {
		if !finite(defaults.GetSpeedMps(), defaults.GetAcceptanceRadiusM()) {
			v.err(-1, "defaults.not_finite", "mission defaults must be finite numbers")
		}
		if defaults.GetSpeedMps() < 0 || defaults.GetSpeedMps() > maxSpeed {
			v.err(-1, "defaults.speed_out_of_range", "default speed %.2f m/s outside [0, %.2f]", defaults.GetSpeedMps(), maxSpeed)
		}
		if defaults.GetAcceptanceRadiusM() < 0 || defaults.GetAcceptanceRadiusM() > maxAcceptanceRadius {
			v.err(-1, "defaults.acceptance_out_of_range", "default acceptance radius %.2f m outside [0, %.0f]", defaults.GetAcceptanceRadiusM(), maxAcceptanceRadius)
		}
	}
	defaultSpeed := prof.defaultSpeedMps
	if defaults.GetSpeedMps() > 0 {
		defaultSpeed = defaults.GetSpeedMps()
	}

	fence := v.checkGeofence(plan.GetGeofence())

	items := plan.GetItems()
	if len(items) == 0 {
		v.err(-1, "mission.empty", "mission has no items")
	}
	if len(items) > maxItems {
		v.err(-1, "mission.too_many_items", "mission has %d items; limit is %d", len(items), maxItems)
	}

	if prof.requiresAltitude && len(items) > 0 {
		if items[0].GetKind() != urpv1.MissionItemKind_MISSION_ITEM_KIND_TAKEOFF {
			v.err(0, "uav.takeoff_first", "UAV missions must start with a TAKEOFF item")
		}
		last := items[len(items)-1].GetKind()
		if last != urpv1.MissionItemKind_MISSION_ITEM_KIND_LAND && last != urpv1.MissionItemKind_MISSION_ITEM_KIND_RETURN_HOME {
			v.warn(len(items)-1, "uav.no_landing", "UAV mission does not end with LAND or RETURN_HOME")
		}
	}

	var (
		prev     *geo.Point
		prevIdx  int
		total    float64
		duration float64
	)
	for i, it := range items {
		if _, known := urpv1.MissionItemKind_name[int32(it.GetKind())]; !known || it.GetKind() == urpv1.MissionItemKind_MISSION_ITEM_KIND_UNSPECIFIED || !slices.Contains(allowed, it.GetKind()) {
			v.err(i, "item.kind_unsupported", "item kind %s is not supported for this vehicle/robot", it.GetKind())
			continue
		}
		if !finite(it.GetSpeedMps(), it.GetAcceptanceRadiusM(), it.GetHoldS()) {
			v.err(i, "item.not_finite", "item parameters must be finite numbers")
			continue
		}
		if it.GetSpeedMps() < 0 || it.GetSpeedMps() > maxSpeed {
			v.err(i, "item.speed_out_of_range", "speed %.2f m/s outside [0, %.2f]", it.GetSpeedMps(), maxSpeed)
		}
		if it.GetAcceptanceRadiusM() < 0 || it.GetAcceptanceRadiusM() > maxAcceptanceRadius {
			v.err(i, "item.acceptance_out_of_range", "acceptance radius %.2f m outside [0, %.0f]", it.GetAcceptanceRadiusM(), maxAcceptanceRadius)
		}
		if it.GetHoldS() < 0 || it.GetHoldS() > maxHoldSeconds {
			v.err(i, "item.hold_out_of_range", "hold %.1f s outside [0, %.0f]", it.GetHoldS(), maxHoldSeconds)
		}
		duration += it.GetHoldS()
		if !hasPosition(it.GetKind()) {
			continue
		}
		p := it.GetPosition()
		if p == nil {
			v.err(i, "item.position_missing", "item requires a position")
			continue
		}
		if !finite(p.GetLatitudeDeg(), p.GetLongitudeDeg(), p.GetAltitudeM()) ||
			p.GetLatitudeDeg() < -90 || p.GetLatitudeDeg() > 90 || p.GetLongitudeDeg() < -180 || p.GetLongitudeDeg() > 180 ||
			(p.GetLatitudeDeg() == 0 && p.GetLongitudeDeg() == 0) {
			v.err(i, "item.position_invalid", "position (%.7f, %.7f) is invalid", p.GetLatitudeDeg(), p.GetLongitudeDeg())
			continue
		}
		if prof.requiresAltitude {
			v.checkAltitude(i, it, plan.GetGeofence())
		}
		pt := posPoint(p)
		fence.checkPoint(v, i, pt)
		if prev != nil {
			leg := geo.Distance(*prev, pt)
			if leg < duplicateWarnM {
				v.warn(i, "item.duplicate", "item is within %.1f m of item %d", duplicateWarnM, prevIdx)
			}
			if leg > maxLegWarnM {
				v.warn(i, "item.long_leg", "leg from item %d is %.1f km long", prevIdx, leg/1000)
			}
			fence.checkLeg(v, i, prevIdx, *prev, pt)
			total += leg
			speed := it.GetSpeedMps()
			if speed == 0 {
				speed = defaultSpeed
			}
			if speed > 0 {
				duration += leg / speed
			}
		}
		prev, prevIdx = &pt, i
	}
	v.res.TotalDistanceM = total
	v.res.EstimatedDurationS = duration
	return v.finish()
}

func (v *validator) checkAltitude(i int, it *urpv1.MissionItem, fence *urpv1.Geofence) {
	p := it.GetPosition()
	switch p.GetAltitudeReference() {
	case urpv1.AltitudeReference_ALTITUDE_REFERENCE_REL_HOME, urpv1.AltitudeReference_ALTITUDE_REFERENCE_MSL,
		urpv1.AltitudeReference_ALTITUDE_REFERENCE_AGL:
	default:
		v.err(i, "uav.altitude_reference", "UAV items need an explicit altitude reference (REL_HOME, MSL or AGL)")
		return
	}
	if it.GetKind() == urpv1.MissionItemKind_MISSION_ITEM_KIND_LAND {
		return
	}
	if p.GetAltitudeReference() != urpv1.AltitudeReference_ALTITUDE_REFERENCE_MSL && p.GetAltitudeM() <= 0 {
		v.err(i, "uav.altitude_non_positive", "altitude %.1f m must be above 0", p.GetAltitudeM())
	}
	if max := fence.GetMaxAltitudeM(); max > 0 && p.GetAltitudeReference() == urpv1.AltitudeReference_ALTITUDE_REFERENCE_REL_HOME && p.GetAltitudeM() > max {
		v.err(i, "uav.altitude_above_fence", "altitude %.1f m exceeds geofence ceiling %.1f m", p.GetAltitudeM(), max)
	}
}

type fenceGeom struct {
	inclusion []geo.Polygon
	exclusion []geo.Polygon
}

func (v *validator) checkGeofence(f *urpv1.Geofence) *fenceGeom {
	g := &fenceGeom{}
	if f == nil {
		return g
	}
	if !finite(f.GetMaxAltitudeM()) || f.GetMaxAltitudeM() < 0 {
		v.err(-1, "geofence.max_altitude_invalid", "geofence max altitude must be a non-negative number")
	}
	build := func(polys []*urpv1.GeoPolygon, kind string) []geo.Polygon {
		var out []geo.Polygon
		for pi, poly := range polys {
			if len(poly.GetVertices()) < 3 {
				v.err(-1, "geofence.polygon_too_small", "%s polygon %d needs at least 3 vertices", kind, pi)
				continue
			}
			gp := make(geo.Polygon, 0, len(poly.GetVertices()))
			okPoly := true
			for _, ll := range poly.GetVertices() {
				if !finite(ll.GetLatitudeDeg(), ll.GetLongitudeDeg()) || math.Abs(ll.GetLatitudeDeg()) > 90 || math.Abs(ll.GetLongitudeDeg()) > 180 {
					okPoly = false
					break
				}
				gp = append(gp, toPoint(ll))
			}
			if !okPoly {
				v.err(-1, "geofence.vertex_invalid", "%s polygon %d has an invalid vertex", kind, pi)
				continue
			}
			if gp.SelfIntersects() {
				v.err(-1, "geofence.self_intersecting", "%s polygon %d is self-intersecting", kind, pi)
				continue
			}
			out = append(out, gp)
		}
		return out
	}
	g.inclusion = build(f.GetInclusion(), "inclusion")
	g.exclusion = build(f.GetExclusion(), "exclusion")
	return g
}

func (g *fenceGeom) checkPoint(v *validator, i int, p geo.Point) {
	if len(g.inclusion) > 0 {
		inside := false
		for _, poly := range g.inclusion {
			if poly.Contains(p) {
				inside = true
				break
			}
		}
		if !inside {
			v.err(i, "item.outside_geofence", "item is outside every inclusion zone")
		}
	}
	for pi, poly := range g.exclusion {
		if poly.Contains(p) {
			v.err(i, "item.inside_exclusion", "item is inside exclusion zone %d", pi)
		}
	}
}

func (g *fenceGeom) checkLeg(v *validator, i, prevIdx int, a, b geo.Point) {
	for pi, poly := range g.exclusion {
		if poly.SegmentIntersectsEdges(a, b) {
			v.err(i, "leg.crosses_exclusion", "leg from item %d crosses exclusion zone %d", prevIdx, pi)
		}
	}
	for _, poly := range g.inclusion {
		if poly.Contains(a) && poly.Contains(b) && poly.SegmentIntersectsEdges(a, b) {
			v.err(i, "leg.leaves_geofence", "leg from item %d leaves the inclusion zone", prevIdx)
		}
	}
}

func (v *validator) finish() *apiv1.ValidationResult {
	v.res.Valid = true
	for _, is := range v.res.Issues {
		if is.GetSeverity() == apiv1.IssueSeverity_ISSUE_SEVERITY_ERROR {
			v.res.Valid = false
			break
		}
	}
	return &v.res
}
