// Package geo provides the small amount of spherical geometry the platform
// needs: distances, bearings, local ENU offsets and polygon tests used by
// mission validation and the simulator.
//
// Accuracy target is mission-planning scale (metres over a few kilometres);
// PostGIS remains the source for heavier GIS queries.
package geo

import "math"

// EarthRadiusM is the mean Earth radius (IUGG).
const EarthRadiusM = 6371008.8

// Point is a WGS84 coordinate in degrees.
type Point struct {
	Lat float64
	Lng float64
}

func rad(d float64) float64 { return d * math.Pi / 180 }
func deg(r float64) float64 { return r * 180 / math.Pi }

// Distance returns the great-circle distance in metres (haversine).
func Distance(a, b Point) float64 {
	dLat := rad(b.Lat - a.Lat)
	dLng := rad(b.Lng - a.Lng)
	h := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(rad(a.Lat))*math.Cos(rad(b.Lat))*math.Sin(dLng/2)*math.Sin(dLng/2)
	return 2 * EarthRadiusM * math.Asin(math.Min(1, math.Sqrt(h)))
}

// Bearing returns the initial compass bearing from a to b, degrees [0,360).
func Bearing(a, b Point) float64 {
	φ1, φ2 := rad(a.Lat), rad(b.Lat)
	Δλ := rad(b.Lng - a.Lng)
	y := math.Sin(Δλ) * math.Cos(φ2)
	x := math.Cos(φ1)*math.Sin(φ2) - math.Sin(φ1)*math.Cos(φ2)*math.Cos(Δλ)
	return math.Mod(deg(math.Atan2(y, x))+360, 360)
}

// Destination returns the point reached from p travelling distM metres on the
// given compass bearing.
func Destination(p Point, bearingDeg, distM float64) Point {
	δ := distM / EarthRadiusM
	θ := rad(bearingDeg)
	φ1, λ1 := rad(p.Lat), rad(p.Lng)
	φ2 := math.Asin(math.Sin(φ1)*math.Cos(δ) + math.Cos(φ1)*math.Sin(δ)*math.Cos(θ))
	λ2 := λ1 + math.Atan2(math.Sin(θ)*math.Sin(δ)*math.Cos(φ1), math.Cos(δ)-math.Sin(φ1)*math.Sin(φ2))
	return Point{Lat: deg(φ2), Lng: math.Mod(deg(λ2)+540, 360) - 180}
}

// OffsetENU moves p by east/north metres (flat-earth; fine below ~10 km).
func OffsetENU(p Point, eastM, northM float64) Point {
	dLat := northM / EarthRadiusM
	dLng := eastM / (EarthRadiusM * math.Cos(rad(p.Lat)))
	return Point{Lat: p.Lat + deg(dLat), Lng: p.Lng + deg(dLng)}
}

// ToENU returns the east/north offset in metres of p relative to origin.
func ToENU(origin, p Point) (eastM, northM float64) {
	northM = rad(p.Lat-origin.Lat) * EarthRadiusM
	eastM = rad(p.Lng-origin.Lng) * EarthRadiusM * math.Cos(rad(origin.Lat))
	return eastM, northM
}

// Polygon is a simple polygon given by its vertices (not explicitly closed).
type Polygon []Point

// Contains reports whether p lies inside poly (ray casting on lat/lng,
// adequate for small polygons that do not cross the antimeridian).
func (poly Polygon) Contains(p Point) bool {
	inside := false
	n := len(poly)
	for i, j := 0, n-1; i < n; j, i = i, i+1 {
		a, b := poly[i], poly[j]
		if (a.Lat > p.Lat) != (b.Lat > p.Lat) {
			x := (b.Lng-a.Lng)*(p.Lat-a.Lat)/(b.Lat-a.Lat) + a.Lng
			if p.Lng < x {
				inside = !inside
			}
		}
	}
	return inside
}

// SegmentIntersectsEdges reports whether segment a-b properly crosses any edge
// of poly.
func (poly Polygon) SegmentIntersectsEdges(a, b Point) bool {
	n := len(poly)
	for i := 0; i < n; i++ {
		if SegmentsIntersect(a, b, poly[i], poly[(i+1)%n]) {
			return true
		}
	}
	return false
}

// SelfIntersects reports whether any two non-adjacent edges cross.
func (poly Polygon) SelfIntersects() bool {
	n := len(poly)
	for i := 0; i < n; i++ {
		a1, a2 := poly[i], poly[(i+1)%n]
		for j := i + 1; j < n; j++ {
			if j == i || (j+1)%n == i || (i+1)%n == j {
				continue // adjacent edges share a vertex
			}
			if SegmentsIntersect(a1, a2, poly[j], poly[(j+1)%n]) {
				return true
			}
		}
	}
	return false
}

// SegmentsIntersect reports whether segments p1-p2 and q1-q2 intersect
// (including touching), treating lat/lng as planar coordinates.
func SegmentsIntersect(p1, p2, q1, q2 Point) bool {
	d1 := orient(q1, q2, p1)
	d2 := orient(q1, q2, p2)
	d3 := orient(p1, p2, q1)
	d4 := orient(p1, p2, q2)
	if ((d1 > 0 && d2 < 0) || (d1 < 0 && d2 > 0)) && ((d3 > 0 && d4 < 0) || (d3 < 0 && d4 > 0)) {
		return true
	}
	return (d1 == 0 && onSegment(q1, q2, p1)) || (d2 == 0 && onSegment(q1, q2, p2)) ||
		(d3 == 0 && onSegment(p1, p2, q1)) || (d4 == 0 && onSegment(p1, p2, q2))
}

func orient(a, b, c Point) float64 {
	return (b.Lng-a.Lng)*(c.Lat-a.Lat) - (b.Lat-a.Lat)*(c.Lng-a.Lng)
}

func onSegment(a, b, p Point) bool {
	return math.Min(a.Lng, b.Lng) <= p.Lng && p.Lng <= math.Max(a.Lng, b.Lng) &&
		math.Min(a.Lat, b.Lat) <= p.Lat && p.Lat <= math.Max(a.Lat, b.Lat)
}
