package agent

import (
	"encoding/binary"
	"math"
	"testing"
	"time"
)

func localMapDatagram(w, h uint32, cells []byte) []byte {
	d := make([]byte, localMapHeaderBytes, localMapHeaderBytes+len(cells))
	copy(d, "OLM2")
	binary.LittleEndian.PutUint32(d[4:], 7)
	for i, v := range []float32{0.05, -1, -2} {
		binary.LittleEndian.PutUint32(d[8+4*i:], math.Float32bits(v))
	}
	binary.LittleEndian.PutUint32(d[20:], w)
	binary.LittleEndian.PutUint32(d[24:], h)
	for i, v := range []float32{1.5, 2.5, 0.25} {
		binary.LittleEndian.PutUint32(d[28+4*i:], math.Float32bits(v))
	}
	return append(d, cells...)
}

func TestParseLocalMapDatagram(t *testing.T) {
	m, err := parseLocalMapDatagram(localMapDatagram(10, 20, []byte{1, 2, 3}))
	if err != nil {
		t.Fatal(err)
	}
	if m.GetMapSeq() != 7 || m.GetWidth() != 10 || m.GetHeight() != 20 || m.GetOriginYM() != -2 ||
		m.GetPose().GetXM() != 1.5 || m.GetPose().GetYawRad() != 0.25 || len(m.GetCellsZlib()) != 3 {
		t.Fatalf("unexpected map: %v", m)
	}
	p, err := parseLocalMapDatagram(localMapDatagram(0, 0, nil))
	if err != nil || p.GetWidth() != 0 || p.GetPose().GetYM() != 2.5 {
		t.Fatalf("pose-only: %v %v", p, err)
	}
}

func TestParseLocalMapDatagramRejectsMalformed(t *testing.T) {
	bad := localMapDatagram(1, 1, []byte{1})
	copy(bad, "BAD!")
	nan := localMapDatagram(1, 1, []byte{1})
	binary.LittleEndian.PutUint32(nan[28:], math.Float32bits(float32(math.NaN())))
	for name, d := range map[string][]byte{
		"short":         localMapDatagram(0, 0, nil)[:39],
		"magic":         bad,
		"nan":           nan,
		"oversize grid": localMapDatagram(4001, 1000, []byte{1}),
		"huge zlib":     localMapDatagram(1, 1, make([]byte, localMapMaxZlib+1)),
		"no cells":      localMapDatagram(1, 1, nil),
		"pose w/ cells": localMapDatagram(0, 0, []byte{1}),
		"half zero dim": localMapDatagram(5, 0, []byte{1}),
	} {
		if _, err := parseLocalMapDatagram(d); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestLocalMapGateRateLimits(t *testing.T) {
	var g localMapGate
	full, _ := parseLocalMapDatagram(localMapDatagram(2, 2, []byte{1}))
	pose, _ := parseLocalMapDatagram(localMapDatagram(0, 0, nil))
	t0 := time.Unix(100, 0)

	g.offer(full)
	if g.next(t0) != full {
		t.Fatal("first full grid not released")
	}
	if g.next(t0.Add(200*time.Millisecond)) != nil {
		t.Fatal("nothing pending but a frame was released")
	}
	g.offer(full)
	if m := g.next(t0.Add(400 * time.Millisecond)); m == nil || m.GetWidth() != 0 {
		t.Fatalf("grid inside 1s window must degrade to pose-only, got %v", m)
	}
	g.offer(pose)
	if m := g.next(t0.Add(600 * time.Millisecond)); m == nil || m.GetWidth() != 0 {
		t.Fatalf("expected pose-only, got %v", m)
	}
	if g.next(t0.Add(1200*time.Millisecond)) != full {
		t.Fatal("held grid not released after 1s")
	}
}

func TestOpenLocalMapUDPRejectsNonLoopbackHost(t *testing.T) {
	if _, err := openLidarUDP("0.0.0.0:47801"); err == nil {
		t.Fatal("non-loopback listener accepted")
	}
}
