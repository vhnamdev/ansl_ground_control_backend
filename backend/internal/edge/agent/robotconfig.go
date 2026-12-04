package agent

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/urp"
)

// robotConfigState is the saved configuration the edge holds. Applying only
// ever narrows behaviour relative to the edge's own compiled/env limits: a
// value that would loosen one is clamped and reported, never honoured.
type robotConfigState struct {
	mu                              sync.Mutex
	rev                             uint64
	missionSpeedMps, missionRadiusM float64 // clamped; stored for mission use
	issues                          []*apiv1.ConfigurationIssue
	pending                         []string
}

func (a *Agent) appliedConfigRevision() uint64 {
	a.robotCfg.mu.Lock()
	defer a.robotCfg.mu.Unlock()
	return a.robotCfg.rev
}

// loadConfig re-applies the persisted configuration at startup (no ack: the
// next announce carries the revision and the server only pushes if newer).
func (a *Agent) loadConfig() {
	if a.cfg.ConfigStatePath == "" {
		return
	}
	b, err := os.ReadFile(a.cfg.ConfigStatePath)
	if err != nil {
		if !os.IsNotExist(err) {
			a.log.Warn("robot configuration unreadable", "path", a.cfg.ConfigStatePath, "err", err)
		}
		return
	}
	var c apiv1.RobotConfiguration
	if err := proto.Unmarshal(b, &c); err != nil || c.GetRobotId() != a.cfg.RobotID {
		a.log.Warn("robot configuration file ignored", "err", err)
		return
	}
	a.applyConfig(&c)
}

// persistConfig writes atomically: temp file + fsync + rename.
func (a *Agent) persistConfig(c *apiv1.RobotConfiguration) error {
	b, err := proto.Marshal(c)
	if err != nil {
		return err
	}
	dir := filepath.Dir(a.cfg.ConfigStatePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".robot-config-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), a.cfg.ConfigStatePath)
}

// maxMissionSpeed is the edge's own declared planning ceiling (0 = unknown).
func (a *Agent) maxMissionSpeed() float64 {
	m := 0.0
	for _, c := range a.adapter.Capabilities().GetControls() {
		if c.GetKind() == urpv1.CommandKind_COMMAND_KIND_VELOCITY_SETPOINT && c.GetLimits().GetMaxLinearXMps() > 0 {
			if m == 0 || c.GetLimits().GetMaxLinearXMps() < m {
				m = c.GetLimits().GetMaxLinearXMps()
			}
		}
	}
	return m
}

// applyConfig validates and applies c in memory; it returns what was clamped,
// rejected or needs a restart. Revisions never go backwards.
func (a *Agent) applyConfig(c *apiv1.RobotConfiguration) (issues []*apiv1.ConfigurationIssue, pending []string) {
	issue := func(path, msg string) {
		issues = append(issues, &apiv1.ConfigurationIssue{FieldPath: path, Message: msg})
	}
	m := c.GetModules()
	if m.GetSchemaVersion() != 1 {
		issue("schemaVersion", "unsupported configuration schema; expected 1")
		return issues, nil
	}
	if t := m.GetTelemetry(); t != nil {
		hz := t.GetMaxRateHz()
		if math.IsNaN(hz) || hz <= 0 || hz > 50 {
			issue("telemetry.maxRateHz", "rate must be greater than 0 and at most 50 Hz; ignored")
		} else {
			d := time.Duration(float64(time.Second) / hz)
			if d < a.cfg.StateRate {
				d = a.cfg.StateRate
				issue("telemetry.maxRateHz", "faster than the edge's own state rate; clamped")
			}
			select { // latest wins
			case <-a.stateRateCh:
			default:
			}
			a.stateRateCh <- d
		}
	}
	var speed, radius float64
	if ms := m.GetMission(); ms != nil {
		speed, radius = ms.GetDefaultSpeedMps(), ms.GetAcceptanceRadiusM()
		if math.IsNaN(speed) || speed <= 0 {
			speed = 0
			issue("mission.defaultSpeedMps", "must be positive; ignored")
		} else if max := a.maxMissionSpeed(); max > 0 && speed > max {
			speed = max
			issue("mission.defaultSpeedMps", fmt.Sprintf("above the edge limit; clamped to %.2f m/s", max))
		}
		if math.IsNaN(radius) || radius <= 0 || radius > 100 {
			radius = 0
			issue("mission.acceptanceRadiusM", "must be greater than 0 and at most 100 m; ignored")
		}
	}
	if m.GetCamera() != nil {
		pending = append(pending, "camera.preferredCameraId", "camera.showOverlay") // publishers read these at start
	}
	a.robotCfg.mu.Lock()
	if c.GetRevision() >= a.robotCfg.rev {
		a.robotCfg.rev, a.robotCfg.missionSpeedMps, a.robotCfg.missionRadiusM = c.GetRevision(), speed, radius
		a.robotCfg.issues, a.robotCfg.pending = issues, pending
	}
	a.robotCfg.mu.Unlock()
	return issues, pending
}

func (a *Agent) onConfigApply(msg *nats.Msg) {
	var c apiv1.RobotConfiguration
	if proto.Unmarshal(msg.Data, &c) != nil || c.GetRobotId() != a.cfg.RobotID || c.GetRevision() == 0 {
		return
	}
	a.robotCfg.mu.Lock()
	cur, issues, pending := a.robotCfg.rev, a.robotCfg.issues, a.robotCfg.pending
	a.robotCfg.mu.Unlock()
	if c.GetRevision() > cur {
		issues, pending = a.applyConfig(&c)
		if a.cfg.ConfigStatePath != "" {
			if err := a.persistConfig(&c); err != nil {
				a.log.Warn("persist robot configuration failed", "err", err)
				issues = append(issues, &apiv1.ConfigurationIssue{FieldPath: "modules", Message: "applied but not saved on the robot; it will be lost on restart"})
			}
		}
		a.log.Info("robot configuration applied", "revision", c.GetRevision(), "issues", len(issues))
	}
	a.publish(urp.SuffixConfigAck, &apiv1.RobotConfigAck{RobotId: a.cfg.RobotID, Revision: a.appliedConfigRevision(), Issues: issues, PendingRestart: pending})
}
