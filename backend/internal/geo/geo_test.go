package geo

import (
	"math"
	"testing"
)

func TestDistanceKnown(t *testing.T) {
	// One degree of latitude ≈ 111.195 km on the mean sphere.
	d := Distance(Point{0, 0}, Point{1, 0})
	if math.Abs(d-111195) > 5 {
		t.Fatalf("1 deg lat = %.1f m", d)
	}
}

func TestDestinationRoundTrip(t *testing.T) {
	p := Point{21.0288, 105.8525}
	for _, b := range []float64{0, 45, 90, 180, 270} {
		q := Destination(p, b, 250)
		if d := Distance(p, q); math.Abs(d-250) > 0.01 {
			t.Errorf("bearing %v: distance %.3f", b, d)
		}
		if got := Bearing(p, q); math.Abs(math.Mod(got-b+540, 360)-180) > 0.01 {
			t.Errorf("bearing %v: got %.3f", b, got)
		}
	}
}

func TestENURoundTrip(t *testing.T) {
	o := Point{21.0288, 105.8525}
	e, n := ToENU(o, OffsetENU(o, 120, -80))
	if math.Abs(e-120) > 0.01 || math.Abs(n+80) > 0.01 {
		t.Fatalf("got (%.3f, %.3f)", e, n)
	}
}

var square = Polygon{{0, 0}, {0, 1}, {1, 1}, {1, 0}}

func TestPolygonContains(t *testing.T) {
	if !square.Contains(Point{0.5, 0.5}) {
		t.Fatal("centre not inside")
	}
	if square.Contains(Point{1.5, 0.5}) {
		t.Fatal("outside point inside")
	}
}

func TestSegmentIntersections(t *testing.T) {
	if !square.SegmentIntersectsEdges(Point{0.5, 0.5}, Point{2, 0.5}) {
		t.Fatal("segment leaving the square should cross an edge")
	}
	if square.SegmentIntersectsEdges(Point{0.2, 0.2}, Point{0.8, 0.8}) {
		t.Fatal("inner segment should not cross")
	}
	bowtie := Polygon{{0, 0}, {1, 1}, {1, 0}, {0, 1}}
	if !bowtie.SelfIntersects() {
		t.Fatal("bow-tie must self-intersect")
	}
	if square.SelfIntersects() {
		t.Fatal("square must not self-intersect")
	}
}
