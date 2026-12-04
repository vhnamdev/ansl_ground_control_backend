package agent

import (
	"bufio"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

type cpuTimes struct {
	total uint64
	idle  uint64
}

type thermalReading struct {
	kind string
	temp float64
}

func parseCPUStat(r io.Reader) (cpuTimes, error) {
	s := bufio.NewScanner(r)
	for s.Scan() {
		fields := strings.Fields(s.Text())
		if len(fields) == 0 || fields[0] != "cpu" {
			continue
		}
		if len(fields) < 5 {
			return cpuTimes{}, errors.New("aggregate cpu line has too few fields")
		}
		var out cpuTimes
		for i, field := range fields[1:] {
			// guest and guest_nice are already included in user and nice.
			if i >= 8 {
				break
			}
			value, err := strconv.ParseUint(field, 10, 64)
			if err != nil {
				return cpuTimes{}, err
			}
			out.total += value
			if i == 3 || i == 4 { // idle and iowait
				out.idle += value
			}
		}
		return out, nil
	}
	if err := s.Err(); err != nil {
		return cpuTimes{}, err
	}
	return cpuTimes{}, errors.New("aggregate cpu line not found")
}

func cpuPercent(previous, current cpuTimes) (float64, bool) {
	if current.total <= previous.total || current.idle < previous.idle {
		return 0, false
	}
	total := current.total - previous.total
	idle := current.idle - previous.idle
	if idle > total {
		return 0, false
	}
	return 100 * float64(total-idle) / float64(total), true
}

func parseMemoryPercent(r io.Reader) (float64, error) {
	var total, available float64
	var haveTotal, haveAvailable bool
	s := bufio.NewScanner(r)
	for s.Scan() {
		fields := strings.Fields(s.Text())
		if len(fields) < 2 {
			continue
		}
		value, err := strconv.ParseFloat(fields[1], 64)
		if err != nil {
			continue
		}
		switch strings.TrimSuffix(fields[0], ":") {
		case "MemTotal":
			total = value
			haveTotal = true
		case "MemAvailable":
			available = value
			haveAvailable = true
		}
	}
	if err := s.Err(); err != nil {
		return 0, err
	}
	if !haveTotal || !haveAvailable || total <= 0 || available < 0 || available > total {
		return 0, errors.New("invalid MemTotal or MemAvailable")
	}
	return 100 * (1 - available/total), nil
}

func parseTemperature(raw string) (float64, error) {
	value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil {
		return 0, err
	}
	value /= 1000
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, errors.New("non-finite temperature")
	}
	return value, nil
}

func selectTemperature(readings []thermalReading) (float64, bool) {
	selected := readings
	var packageReadings []thermalReading
	for _, reading := range readings {
		if strings.EqualFold(strings.TrimSpace(reading.kind), "x86_pkg_temp") {
			packageReadings = append(packageReadings, reading)
		}
	}
	if len(packageReadings) > 0 {
		selected = packageReadings
	}
	if len(selected) == 0 {
		return 0, false
	}
	maxTemp := selected[0].temp
	for _, reading := range selected[1:] {
		if reading.temp > maxTemp {
			maxTemp = reading.temp
		}
	}
	return maxTemp, true
}

func (a *Agent) addHostMetrics(h *urpv1.HealthReport) {
	if a.adapter.Identity().GetAdapterName() == "simulator" {
		return
	}
	if f, err := os.Open("/proc/stat"); err == nil {
		current, parseErr := parseCPUStat(f)
		_ = f.Close()
		if parseErr == nil {
			if h.CpuPercent == nil {
				if value, ok := cpuPercent(a.hostCPU, current); ok && a.hostCPU.total != 0 {
					h.CpuPercent = proto.Float64(value)
				}
			}
			a.hostCPU = current
		}
	}
	if h.MemoryPercent == nil {
		if f, err := os.Open("/proc/meminfo"); err == nil {
			if value, parseErr := parseMemoryPercent(f); parseErr == nil {
				h.MemoryPercent = proto.Float64(value)
			}
			_ = f.Close()
		}
	}
	if h.TemperatureC == nil {
		if value, ok := readTemperature(); ok {
			h.TemperatureC = proto.Float64(value)
		}
	}
}

func readTemperature() (float64, bool) {
	paths, err := filepath.Glob("/sys/class/thermal/thermal_zone*/temp")
	if err != nil {
		return 0, false
	}
	readings := make([]thermalReading, 0, len(paths))
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		temp, err := parseTemperature(string(raw))
		if err != nil {
			continue
		}
		kind, _ := os.ReadFile(filepath.Join(filepath.Dir(path), "type"))
		readings = append(readings, thermalReading{kind: strings.TrimSpace(string(kind)), temp: temp})
	}
	return selectTemperature(readings)
}
