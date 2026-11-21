// Command orgcs-edge is the robot-side Edge Agent.
//
//	orgcs-edge sim  --fleet deploy/seed/sim-fleet.json   # many simulated robots, one process
//	orgcs-edge run  --robot-id ugv-001 --adapter sim --vehicle ugv
//	orgcs-edge probe --mavlink-endpoint serial:///dev/ttyACM0  # offline field recording
//	orgcs-edge keygen /etc/orgcs/ugv-201.nk                     # new NATS nkey; prints the public key
//	orgcs-edge version
//
// Every robot connects to NATS with its own credential, exactly like real
// hardware would, so NATS authorization is exercised by the simulator too.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/ansl/ground-control/backend/internal/edge/adapters/mavlink"
	"github.com/ansl/ground-control/backend/internal/edge/adapters/ros2"
	"github.com/ansl/ground-control/backend/internal/edge/adapters/simulator"
	"github.com/ansl/ground-control/backend/internal/edge/agent"
	"github.com/ansl/ground-control/backend/internal/edge/rcmode"
	"github.com/ansl/ground-control/backend/internal/geo"
	"github.com/ansl/ground-control/backend/internal/platform/config"
	"github.com/ansl/ground-control/backend/internal/platform/logging"
)

var version = "dev"

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: orgcs-edge <sim|run|probe|keygen|version> [flags]")
		os.Exit(2)
	}
	log := logging.New(config.String("ORGCS_LOG_LEVEL", "info"), config.Bool("ORGCS_LOG_JSON", false), "orgcs-edge")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var err error
	switch os.Args[1] {
	case "version":
		fmt.Println(version)
		return
	case "sim":
		err = runFleetSim(ctx, log, os.Args[2:])
	case "run":
		err = runOne(ctx, log, os.Args[2:])
	case "probe":
		err = runProbe(ctx, log, os.Args[2:])
	case "keygen":
		err = runKeygen(os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
}

func parseVehicle(s string) (urpv1.VehicleType, error) {
	v, ok := urpv1.VehicleType_value["VEHICLE_TYPE_"+strings.ToUpper(s)]
	if !ok || v == 0 {
		return 0, fmt.Errorf("vehicle must be ugv, usv or uav, got %q", s)
	}
	return urpv1.VehicleType(v), nil
}

// fleetFile is the JSON format of --fleet (see deploy/seed/sim-fleet.json).
type fleetFile struct {
	NATSURL string  `json:"nats_url"`
	HomeLat float64 `json:"home_lat"`
	HomeLng float64 `json:"home_lng"`
	HomeAlt float64 `json:"home_alt_msl"`
	Robots  []struct {
		RobotID      string  `json:"robot_id"`
		DisplayName  string  `json:"display_name"`
		VehicleType  string  `json:"vehicle_type"`
		NATSUser     string  `json:"nats_user"`
		NATSPassword string  `json:"nats_password"`
		OffsetEastM  float64 `json:"offset_east_m"`
		OffsetNorthM float64 `json:"offset_north_m"`
		HeadingDeg   float64 `json:"heading_deg"`
		Battery      float64 `json:"battery_percent"`
		ChargeRate   float64 `json:"charge_rate_pps"`      // %/s while disarmed and stationary
		ChargeLimit  float64 `json:"charge_limit_percent"` // charger cut-off; 0 = 100
		Seed         uint64  `json:"seed"`
		// Fault injection
		GPSDropoutEvery    string  `json:"gps_dropout_every"`
		GPSDropoutDuration string  `json:"gps_dropout_duration"`
		DropPercent        float64 `json:"drop_percent"`
		Latency            string  `json:"latency"`
		CurrentEast        float64 `json:"current_east_mps"`
		CurrentNorth       float64 `json:"current_north_mps"`
	} `json:"robots"`
}

func dur(s string) time.Duration {
	d, _ := time.ParseDuration(s)
	return d
}

func runFleetSim(ctx context.Context, log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("sim", flag.ExitOnError)
	path := fs.String("fleet", config.String("ORGCS_SIM_FLEET_FILE", "deploy/seed/sim-fleet.json"), "fleet definition file")
	natsURL := fs.String("nats", config.String("ORGCS_NATS_URL", ""), "override nats_url from the fleet file")
	cameraCmd := fs.String("camera-cmd", config.String("ORGCS_EDGE_CAMERA_CMD", ""), "camera publisher command (sh -c); empty = no video")
	caFile := fs.String("nats-ca", config.String("ORGCS_NATS_CA_FILE", ""), "CA certificate for tls:// NATS URLs")
	_ = fs.Parse(args)

	raw, err := os.ReadFile(*path)
	if err != nil {
		return err
	}
	var f fleetFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return fmt.Errorf("parse %s: %w", *path, err)
	}
	if *natsURL != "" {
		f.NATSURL = *natsURL
	}
	home := geo.Point{Lat: f.HomeLat, Lng: f.HomeLng}
	var wg sync.WaitGroup
	errs := make(chan error, len(f.Robots))
	for _, r := range f.Robots {
		vt, err := parseVehicle(r.VehicleType)
		if err != nil {
			return fmt.Errorf("robot %s: %w", r.RobotID, err)
		}
		sim, err := simulator.New(simulator.Config{
			RobotID: r.RobotID, DisplayName: r.DisplayName, VehicleType: vt,
			Home: geo.OffsetENU(home, r.OffsetEastM, r.OffsetNorthM), HomeAltitudeMSL: f.HomeAlt,
			InitialHeading: r.HeadingDeg, InitialBattery: r.Battery, Seed: r.Seed,
			ChargeRate: r.ChargeRate, ChargeLimit: r.ChargeLimit,
			GPSDropoutEvery: dur(r.GPSDropoutEvery), GPSDropoutDuration: dur(r.GPSDropoutDuration),
			CurrentEast: r.CurrentEast, CurrentNorth: r.CurrentNorth,
		})
		if err != nil {
			return err
		}
		cfg := agent.Config{
			RobotID: r.RobotID, NATSURL: f.NATSURL, NATSUser: r.NATSUser, NATSPassword: r.NATSPassword,
			NATSCAFile:       *caFile,
			FaultDropPercent: r.DropPercent, FaultLatency: dur(r.Latency),
		}
		if *cameraCmd != "" {
			cfg.CameraPublisher = &agent.CameraPublisherConfig{Command: *cameraCmd}
		}
		a := agent.New(cfg, log, sim)
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := a.Run(ctx); err != nil {
				errs <- fmt.Errorf("%s: %w", r.RobotID, err)
			}
		}()
	}
	log.Info("fleet simulator started", "robots", len(f.Robots), "nats", f.NATSURL)
	wg.Wait()
	close(errs)
	return errors.Join(collect(errs)...)
}

func collect(ch <-chan error) []error {
	var out []error
	for e := range ch {
		out = append(out, e)
	}
	return out
}

func runOne(ctx context.Context, log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	robotID := fs.String("robot-id", config.String("ORGCS_EDGE_ROBOT_ID", ""), "robot id")
	kind := fs.String("adapter", config.String("ORGCS_EDGE_ADAPTER", ""), "adapter (required): sim | mavlink | ros2")
	vehicle := fs.String("vehicle", config.String("ORGCS_EDGE_VEHICLE", "ugv"), "vehicle: ugv | usv | uav")
	natsURL := fs.String("nats", config.String("ORGCS_NATS_URL", "nats://localhost:4222"), "NATS URL")
	natsUser := fs.String("nats-user", config.String("ORGCS_NATS_USER", ""), "NATS user")
	natsPass := os.Getenv("ORGCS_NATS_PASSWORD") // never a flag: would leak in `ps`
	creds := fs.String("nats-creds", config.String("ORGCS_NATS_CREDS_FILE", ""), "NATS .creds file")
	nkeyFile := fs.String("nats-nkey", config.String("ORGCS_NATS_NKEY_FILE", ""), "NATS nkey seed file (from enroll-robot.sh)")
	caFile := fs.String("nats-ca", config.String("ORGCS_NATS_CA_FILE", ""), "CA certificate for tls:// NATS URLs")
	lat := fs.Float64("home-lat", 21.0288, "simulator home latitude")
	lng := fs.Float64("home-lng", 105.8525, "simulator home longitude")
	endpoint := fs.String("mavlink-endpoint", config.String("ORGCS_EDGE_MAVLINK_ENDPOINT", "udp://:14540"),
		"MAVLink endpoint: serial:///dev/ttyACM0[:baud] | udp://:14550 | udp-client://host:port | tcp://host:port")
	mavHeartbeat := fs.String("mavlink-heartbeat", config.String("ORGCS_EDGE_MAVLINK_HEARTBEAT", "auto"),
		"companion heartbeat (only frame ever sent): auto = on for the autopilot's USB port | on | off")
	mavControl := fs.String("mavlink-control", config.String("ORGCS_EDGE_MAVLINK_CONTROL", "off"),
		"what the PX4 adapter may command: off (telemetry only) | mission (upload/run PX4 missions; gated by HAZARD_ANALYSIS 8b)")
	rcMission := fs.String("rc-mission", config.String("ORGCS_EDGE_RC_MISSION", ""),
		`RC selector position that means Mission, e.g. "ch7<1300&&ch8>1700"; set with --rc-ai to let the RC select every mode`)
	rcAI := fs.String("rc-ai", config.String("ORGCS_EDGE_RC_AI", ""),
		`RC selector position that means AI, e.g. "ch7<1300&&ch8<1300"`)
	rcManual := fs.String("rc-manual", config.String("ORGCS_EDGE_RC_MANUAL", ""),
		`RC switch rule that means MANUAL (person at the transmitter drives), e.g. "ch5<1300&&ch8>1700"; empty = never`)
	mavSysID := fs.Uint("mavlink-sysid", uint(config.Int("ORGCS_EDGE_MAVLINK_SYSID", 0)), "autopilot MAVLink system id (0 = first seen)")
	displayName := fs.String("display-name", config.String("ORGCS_EDGE_DISPLAY_NAME", ""), "display name reported in identity")
	socket := fs.String("ros2-socket", config.String("ORGCS_EDGE_ROS2_SOCKET", "/run/orgcs/ros_bridge.sock"), "ROS 2 bridge socket")
	cameraCmd := fs.String("camera-cmd", config.String("ORGCS_EDGE_CAMERA_CMD", ""), "camera publisher command")
	cameras := fs.String("cameras", config.String("ORGCS_EDGE_CAMERAS", ""),
		`cameras of a mavlink robot, e.g. "front:Front camera:1280x720@20" (published by --camera-cmd)`)
	_ = fs.Parse(args)

	// No default adapter: a misconfigured real robot must fail loudly, not
	// silently publish simulated telemetry under its real id.
	if *kind == "" {
		return errors.New("--adapter (or ORGCS_EDGE_ADAPTER) is required: sim | mavlink | ros2")
	}
	if *robotID == "" {
		return errors.New("--robot-id (or ORGCS_EDGE_ROBOT_ID) is required")
	}
	vt, err := parseVehicle(*vehicle)
	if err != nil {
		return err
	}
	var a adapter.Adapter
	switch *kind {
	case "sim":
		a, err = simulator.New(simulator.Config{RobotID: *robotID, VehicleType: vt, Home: geo.Point{Lat: *lat, Lng: *lng}, Seed: 1})
	case "mavlink":
		rule, rerr := rcmode.Parse(*rcManual)
		if rerr != nil {
			return rerr
		}
		ruleMission, rerr := rcmode.Parse(*rcMission)
		if rerr != nil {
			return rerr
		}
		ruleAI, rerr := rcmode.Parse(*rcAI)
		if rerr != nil {
			return rerr
		}
		control, cerr := mavlink.ParseControlMode(*mavControl)
		if cerr != nil {
			return cerr
		}
		if control != mavlink.ControlOff {
			log.Warn("PX4 CONTROL ENABLED: the adapter may upload and run missions (AUTO.MISSION / AUTO.LOITER)",
				"mavlink_control", control.String(), "rc_manual", rule.String())
		}
		hb, herr := mavlink.ParseHeartbeatMode(*mavHeartbeat)
		if herr != nil {
			return herr
		}
		cams, cerr := mavlink.ParseCameras(*cameras)
		if cerr != nil {
			return cerr
		}
		a = mavlink.New(mavlink.Config{RobotID: *robotID, VehicleType: vt, Endpoint: *endpoint,
			SystemID: uint8(*mavSysID), DisplayName: *displayName, Heartbeat: hb, RCManual: rule, RCMission: ruleMission, RCAI: ruleAI, Control: control, Cameras: cams, Log: log})
	case "ros2":
		a = ros2.New(ros2.Config{RobotID: *robotID, VehicleType: vt, SocketPath: *socket})
	default:
		return fmt.Errorf("unknown adapter %q", *kind)
	}
	if err != nil {
		return err
	}
	cfg := agent.Config{RobotID: *robotID, NATSURL: *natsURL, NATSUser: *natsUser, NATSPassword: natsPass,
		NATSCredsFile: *creds, NATSNkeyFile: *nkeyFile, NATSCAFile: *caFile}
	if *cameraCmd != "" {
		cfg.CameraPublisher = &agent.CameraPublisherConfig{Command: *cameraCmd}
	}
	return agent.New(cfg, log, a).Run(ctx)
}
