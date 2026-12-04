package main

// orgcs-edge probe: run the mavlink adapter without NATS and record what it
// sees, for field tests where the robot cannot reach the GCS
// (docs/runbooks/FIRST_PX4_UGV.md §6). Listen-only, exactly like "run".
//
// Output directory:
//   raw.jsonl     every decoded MAVLink message as PX4 sent it
//   state.jsonl   the adapter's URP RobotState + health, once per --period
//   events.jsonl  adapter events (mode, arm, link, STATUSTEXT)
// and one human-readable line per --period on stdout.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bluenviron/gomavlib/v3/pkg/message"
	"google.golang.org/protobuf/encoding/protojson"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapters/mavlink"
	"github.com/ansl/ground-control/backend/internal/platform/config"
)

func runProbe(ctx context.Context, log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("probe", flag.ExitOnError)
	endpoint := fs.String("mavlink-endpoint", config.String("ORGCS_EDGE_MAVLINK_ENDPOINT", ""), "MAVLink endpoint (as for run)")
	heartbeat := fs.String("mavlink-heartbeat", config.String("ORGCS_EDGE_MAVLINK_HEARTBEAT", "auto"), "companion heartbeat: auto | on | off")
	vehicle := fs.String("vehicle", config.String("ORGCS_EDGE_VEHICLE", "ugv"), "vehicle: ugv | usv | uav | quadruped")
	robotID := fs.String("robot-id", config.String("ORGCS_EDGE_ROBOT_ID", "probe"), "robot id (label only)")
	out := fs.String("out", "", "output directory (default ./probe-<time>)")
	period := fs.Duration("period", time.Second, "state sample period")
	duration := fs.Duration("duration", 0, "stop after this long (0 = until Ctrl-C)")
	_ = fs.Parse(args)
	if *endpoint == "" {
		return errors.New("--mavlink-endpoint (or ORGCS_EDGE_MAVLINK_ENDPOINT) is required")
	}
	vt, err := parseVehicle(*vehicle)
	if err != nil {
		return err
	}
	hb, err := mavlink.ParseHeartbeatMode(*heartbeat)
	if err != nil {
		return err
	}
	dir := *out
	if dir == "" {
		dir = "probe-" + time.Now().Format("20060102-150405")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	open := func(name string) (*os.File, *bufio.Writer, error) {
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			return nil, nil, err
		}
		return f, bufio.NewWriterSize(f, 64<<10), nil
	}
	rawF, raw, err := open("raw.jsonl")
	if err != nil {
		return err
	}
	defer rawF.Close()
	stF, st, err := open("state.jsonl")
	if err != nil {
		return err
	}
	defer stF.Close()
	evF, ev, err := open("events.jsonl")
	if err != nil {
		return err
	}
	defer evF.Close()

	var mu sync.Mutex // raw is written from the adapter's receive loop
	flush := func() {
		mu.Lock()
		defer mu.Unlock()
		for _, w := range []*bufio.Writer{raw, st, ev} {
			_ = w.Flush()
		}
	}
	defer flush()

	a := mavlink.New(mavlink.Config{
		RobotID: *robotID, VehicleType: vt, Endpoint: *endpoint, Heartbeat: hb, Log: log,
		OnMessage: func(sys, comp uint8, msg message.Message) {
			b, err := json.Marshal(msg)
			if err != nil {
				return
			}
			name := fmt.Sprintf("%T", msg) // *common.MessageAttitude -> Attitude
			if i := strings.LastIndex(name, ".Message"); i >= 0 {
				name = name[i+len(".Message"):]
			}
			mu.Lock()
			fmt.Fprintf(raw, `{"t":%q,"sys":%d,"comp":%d,"msg":%q,"f":%s}`+"\n",
				time.Now().UTC().Format(time.RFC3339Nano), sys, comp, name, b)
			mu.Unlock()
		},
	})

	if *duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *duration)
		defer cancel()
	}
	runErr := make(chan error, 1)
	go func() { runErr <- a.Run(ctx) }()

	abs, _ := filepath.Abs(dir)
	fmt.Printf("probe: recording %s -> %s (Ctrl-C to stop)\n", *endpoint, abs)
	pj := protojson.MarshalOptions{UseProtoNames: false}
	tick := time.NewTicker(*period)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			flush()
			fmt.Println("probe: stopped, files in", abs)
			return nil
		case err := <-runErr:
			flush()
			return err
		case e := <-a.Events():
			b, _ := json.Marshal(map[string]any{"t": time.Now().UTC().Format(time.RFC3339Nano),
				"severity": e.Severity.String(), "code": e.Code, "message": e.Message, "attrs": e.Attributes})
			mu.Lock()
			ev.Write(append(b, '\n'))
			mu.Unlock()
			fmt.Printf("%s EVENT %s: %s\n", time.Now().Format("15:04:05"), e.Code, e.Message)
		case <-tick.C:
			now := time.Now()
			s := a.State()
			var sj, hj []byte
			if s != nil {
				sj, _ = pj.Marshal(s)
			}
			if h := a.Health(); h != nil {
				hj, _ = pj.Marshal(h)
			}
			if sj == nil {
				sj = []byte("null")
			}
			if hj == nil {
				hj = []byte("null")
			}
			mu.Lock()
			fmt.Fprintf(st, `{"t":%q,"state":%s,"health":%s}`+"\n", now.UTC().Format(time.RFC3339Nano), sj, hj)
			mu.Unlock()
			flush()
			fmt.Println(now.Format("15:04:05"), summary(s))
		}
	}
}

// summary is one human-readable status line for the operator.
func summary(s *urpv1.RobotState) string {
	if s == nil {
		return "no autopilot heartbeat"
	}
	m := s.GetMode()
	line := fmt.Sprintf("mode=%-8s armed=%-5v hdg=%5.1f° speed=%.2fm/s", m.GetMode(), m.GetArmed(), s.GetHeadingDeg(), s.GetGroundSpeedMps())
	if s.GetPositionValid() {
		p := s.GetPosition()
		line += fmt.Sprintf(" pos=%.7f,%.7f ±%.1fm", p.GetLatitudeDeg(), p.GetLongitudeDeg(), p.GetHorizontalAccuracyM())
	} else {
		line += " pos=INVALID (no 3D fix?)"
	}
	if b := s.GetBattery(); b.GetAvailability() == urpv1.Availability_AVAILABILITY_AVAILABLE {
		line += fmt.Sprintf(" batt=%.0f%%", b.GetPercent())
	}
	return line
}
