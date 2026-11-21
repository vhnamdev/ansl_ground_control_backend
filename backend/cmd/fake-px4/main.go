// Command fake-px4 stands in for a PX4 rover over MAVLink (package fakepx4):
// telemetry, RC_CHANNELS, the mission protocol and DO_SET_MODE /
// MISSION_START, driving a circle when idle and one item per --step in
// AUTO.MISSION. For rehearsing the mavlink adapter without hardware; it is
// not a simulator (use PX4 SITL for physics and failsafes).
//
//	fake-px4 --to 127.0.0.1:14550 [--lat 21.0288 --lng 105.8525] [--armed] [--rc 1500,1500,1000,1500,1900,1500,1500,1100]
package main

import (
	"flag"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"github.com/bluenviron/gomavlib/v3"

	"github.com/ansl/ground-control/backend/internal/edge/adapters/mavlink/fakepx4"
)

func main() {
	to := flag.String("to", "127.0.0.1:14550", "UDP address of the edge agent (mavlink endpoint udp://:14550)")
	lat := flag.Float64("lat", 21.0270, "start latitude")
	lng := flag.Float64("lng", 105.8540, "start longitude")
	radius := flag.Float64("radius", 20, "circle radius when not in a mission (m); 0 = stand still")
	step := flag.Duration("step", 2*time.Second, "time per mission item in AUTO.MISSION")
	armed := flag.Bool("armed", true, "report armed (the fake has no safety switch)")
	rc := flag.String("rc", "1500,1500,1000,1500,1900,1500,1500,1100", "RC channel values in µs (CH1..), empty = no RC_CHANNELS")
	flag.Parse()

	var channels []uint16
	for _, f := range strings.Split(*rc, ",") {
		if f = strings.TrimSpace(f); f == "" {
			continue
		}
		v, err := strconv.ParseUint(f, 10, 16)
		if err != nil {
			log.Fatalf("--rc: %v", err)
		}
		channels = append(channels, uint16(v))
	}
	p, err := fakepx4.New(fakepx4.Options{Endpoint: gomavlib.EndpointUDPClient{Address: *to}, Lat: *lat, Lng: *lng,
		RC: channels, StepEvery: *step, CircleRadius: *radius})
	if err != nil {
		log.Fatal(err)
	}
	defer p.Close()
	p.SetArmed(*armed)
	log.Printf("fake PX4 rover -> %s (armed=%v, Ctrl-C to stop)", *to, *armed)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	<-sig
}
