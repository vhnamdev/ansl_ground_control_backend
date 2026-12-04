package control

import (
	"fmt"
	"sync"
	"time"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/urp"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
)

type manualSnapshot struct {
	state    *urpv1.RobotState
	received time.Time
}
type manualStateCache struct {
	mu     sync.RWMutex
	values map[string]manualSnapshot
}

func (s *Service) onManualState(msg *nats.Msg) {
	id, err := urp.RobotIDFromSubject(msg.Subject)
	if err != nil || msg.Subject != urp.Subject(id, urp.SuffixState) {
		return
	}
	if _, ok := s.fleet.Get(id); !ok {
		return
	}
	var st urpv1.RobotState
	if proto.Unmarshal(msg.Data, &st) != nil || urp.ValidateState(&st, id) != nil {
		return
	}
	now := time.Now()
	stamp := time.Unix(0, st.GetHeader().GetSourceTimeUnixNs())
	if now.Sub(stamp) > urp.RCLinkTimeout || stamp.After(now.Add(100*time.Millisecond)) {
		return
	}
	c := &s.manualStates
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.values == nil {
		c.values = map[string]manualSnapshot{}
	}
	if old, ok := c.values[id]; ok {
		a, b := old.state.GetHeader(), st.GetHeader()
		if b.GetSourceTimeUnixNs() <= a.GetSourceTimeUnixNs() {
			return
		}
		if a.GetSessionId() == b.GetSessionId() && b.GetSequence() <= a.GetSequence() {
			return
		}
	}
	if len(c.values) >= 4096 {
		for key, v := range c.values {
			if now.Sub(v.received) > urp.RCLinkTimeout {
				delete(c.values, key)
			}
		}
		if _, ok := c.values[id]; !ok && len(c.values) >= 4096 {
			return
		}
	}
	c.values[id] = manualSnapshot{state: &st, received: now}
}

func (s *Service) checkManualState(r *apiv1.Robot, now time.Time, epoch ...uint64) error {
	if !urp.WebSelectedModes(r.GetCapabilities()) {
		if r.GetCapabilities().GetOperatingModePolicy() != urpv1.OperatingModePolicy_OPERATING_MODE_POLICY_UNSPECIFIED {
			return fmt.Errorf("unsupported manual authority policy")
		}
		return nil
	}
	s.manualStates.mu.RLock()
	snapshot, ok := s.manualStates.values[r.GetRobotId()]
	s.manualStates.mu.RUnlock()
	if !ok {
		return fmt.Errorf("fresh manual authority telemetry is required")
	}
	if len(epoch) > 0 && (epoch[0] == 0 || epoch[0] != snapshot.state.GetControl().GetManualAuthorityEpoch()) {
		return fmt.Errorf("manual authority epoch changed; Enable input again")
	}
	elapsed := now.Sub(snapshot.received)
	if wall := now.Sub(time.Unix(0, snapshot.state.GetHeader().GetSourceTimeUnixNs())); wall > elapsed {
		elapsed = wall
	}
	if snapshot.state.GetControl().GetSource() == urpv1.ControlSource_CONTROL_SOURCE_LOCAL {
		return fmt.Errorf("RC has manual authority")
	}
	return urp.CheckManualAuthority(snapshot.state.GetMode().GetOperatingMode(), snapshot.state.GetMode().GetRc(), elapsed)
}
