package agent

import (
	"encoding/binary"
	"math"
	"testing"
)

func TestParseLidarDatagram(t *testing.T) {
	data := make([]byte, 20)
	copy(data, "OL2D")
	binary.LittleEndian.PutUint32(data[4:8], 96)
	binary.LittleEndian.PutUint32(data[8:12], math.Float32bits(20))
	put := func(offset int, value int16) {
		binary.LittleEndian.PutUint16(data[offset:offset+2], uint16(value))
	}
	put(12, 125)
	put(14, -75)
	put(16, -300)
	put(18, 40)

	scan, err := parseLidarDatagram(data)
	if err != nil {
		t.Fatal(err)
	}
	if scan.GetSourcePoints() != 96 || scan.GetRangeMaxM() != 20 || len(scan.GetPointsXyCm()) != 8 {
		t.Fatalf("unexpected scan: %v", scan)
	}
	data[12] = 0
	if scan.GetPointsXyCm()[0] == 0 {
		t.Fatal("parser retained the receive buffer")
	}
}

func TestParseLidarDatagramRejectsMalformed(t *testing.T) {
	valid := make([]byte, 12)
	copy(valid, "OL2D")
	binary.LittleEndian.PutUint32(valid[8:12], math.Float32bits(20))
	for name, data := range map[string][]byte{
		"short":      valid[:11],
		"magic":      append([]byte("BAD!"), valid[4:]...),
		"partial":    append(append([]byte(nil), valid...), 1),
		"too many":   append(append([]byte(nil), valid...), make([]byte, (lidarMaxPoints+1)*4)...),
		"zero range": append([]byte(nil), valid...),
	} {
		if name == "zero range" {
			binary.LittleEndian.PutUint32(data[8:12], 0)
		}
		if _, err := parseLidarDatagram(data); err == nil {
			t.Errorf("%s datagram accepted", name)
		}
	}
}

func TestOpenLidarUDPRejectsNonLoopbackHost(t *testing.T) {
	if _, err := openLidarUDP("0.0.0.0:47800"); err == nil {
		t.Fatal("non-loopback LiDAR listener accepted")
	}
}
