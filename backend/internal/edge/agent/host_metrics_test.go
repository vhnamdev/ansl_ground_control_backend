package agent

import (
	"math"
	"strings"
	"testing"
)

func TestParseCPUStatAndDelta(t *testing.T) {
	before, err := parseCPUStat(strings.NewReader("cpu  100 20 30 400 10 5 3 2 0 0\ncpu0 1 2 3 4\n"))
	if err != nil {
		t.Fatal(err)
	}
	after, err := parseCPUStat(strings.NewReader("cpu  130 20 50 450 10 5 3 2 0 0\n"))
	if err != nil {
		t.Fatal(err)
	}
	got, ok := cpuPercent(before, after)
	if !ok || math.Abs(got-50) > 1e-9 {
		t.Fatalf("cpu percent = %v, %v; want 50, true", got, ok)
	}
	if _, err := parseCPUStat(strings.NewReader("intr 1\n")); err == nil {
		t.Fatal("missing aggregate cpu line accepted")
	}
}

func TestParseMemoryPercent(t *testing.T) {
	fixture := "MemTotal:       8000000 kB\nMemFree:        1000000 kB\nMemAvailable:   2000000 kB\n"
	got, err := parseMemoryPercent(strings.NewReader(fixture))
	if err != nil || got != 75 {
		t.Fatalf("memory percent = %v, %v; want 75", got, err)
	}
	if _, err := parseMemoryPercent(strings.NewReader("MemTotal: 10 kB\n")); err == nil {
		t.Fatal("missing MemAvailable accepted")
	}
}

func TestParseAndSelectTemperature(t *testing.T) {
	got, err := parseTemperature("42500\n")
	if err != nil || got != 42.5 {
		t.Fatalf("temperature = %v, %v; want 42.5", got, err)
	}
	got, ok := selectTemperature([]thermalReading{
		{kind: "acpitz", temp: 80},
		{kind: "x86_pkg_temp", temp: 61},
		{kind: "x86_pkg_temp", temp: 64},
	})
	if !ok || got != 64 {
		t.Fatalf("selected temperature = %v, %v; want package max 64", got, ok)
	}
	got, ok = selectTemperature([]thermalReading{{kind: "acpitz", temp: 42}, {kind: "pch", temp: 55}})
	if !ok || got != 55 {
		t.Fatalf("fallback temperature = %v, %v; want max 55", got, ok)
	}
}
