package fleet

import (
	"context"
	"time"

	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/internal/urp"
)

// appliedConfig is what the robot last reported. Kept in memory: it is
// rebuilt from the next announce (applied_config_revision) after a restart,
// so only the per-field notes are lost (shortcut: persist if they matter).
type appliedConfig struct {
	revision uint64
	at       time.Time
	issues   []*apiv1.ConfigurationIssue
	pending  []string
}

const configPushEvery = 10 * time.Second

// pushConfig publishes a saved revision to the robot. Core NATS drops it if
// the robot is offline; configCatchUp covers that on its next announce.
func (s *Service) pushConfig(c *apiv1.RobotConfiguration) {
	if s.nc == nil || c.GetRevision() == 0 {
		return
	}
	b, err := proto.Marshal(c)
	if err != nil {
		return
	}
	if err := s.nc.Publish(urp.Subject(c.GetRobotId(), urp.SuffixConfigApply), b); err != nil {
		s.log.Warn("push robot configuration failed", "robot_id", c.GetRobotId(), "err", err)
	}
}

// configCatchUp runs on every announce: it records the revision the edge
// reports and pushes the latest saved one if the edge is behind.
func (s *Service) configCatchUp(robotID string, reported uint64, now time.Time) {
	s.cfgMu.Lock()
	if cur := s.cfgApplied[robotID]; cur.revision != reported {
		if s.cfgApplied == nil {
			s.cfgApplied = map[string]appliedConfig{}
		}
		s.cfgApplied[robotID] = appliedConfig{revision: reported, at: now}
	}
	if s.cfgPushed == nil {
		s.cfgPushed = map[string]time.Time{}
	}
	due := now.Sub(s.cfgPushed[robotID]) >= configPushEvery
	if due {
		s.cfgPushed[robotID] = now
	}
	s.cfgMu.Unlock()
	if !due || s.latestConfig == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, err := s.latestConfig(ctx, robotID)
		if err != nil {
			s.log.Warn("load latest configuration failed", "robot_id", robotID, "err", err)
			return
		}
		if c.GetRevision() > reported {
			s.pushConfig(c)
		}
	}()
}

func (s *Service) onConfigAck(msg *nats.Msg) {
	robotID, err := urp.RobotIDFromSubject(msg.Subject)
	if err != nil {
		return
	}
	var ack apiv1.RobotConfigAck
	if proto.Unmarshal(msg.Data, &ack) != nil || ack.GetRobotId() != robotID {
		return
	}
	s.mu.RLock()
	_, known := s.robots[robotID]
	s.mu.RUnlock()
	if !known {
		return
	}
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	if s.cfgApplied == nil {
		s.cfgApplied = map[string]appliedConfig{}
	}
	if ack.GetRevision() >= s.cfgApplied[robotID].revision {
		s.cfgApplied[robotID] = appliedConfig{revision: ack.GetRevision(), at: time.Now(), issues: ack.GetIssues(), pending: ack.GetPendingRestart()}
	}
}

func (s *Service) fillApplied(robotID string, resp *apiv1.GetRobotConfigurationResponse) {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	if a, ok := s.cfgApplied[robotID]; ok && a.revision > 0 {
		resp.AppliedRevision, resp.AppliedAt = a.revision, timestamppb.New(a.at)
		resp.AppliedIssues, resp.PendingRestart = a.issues, a.pending
	}
}
