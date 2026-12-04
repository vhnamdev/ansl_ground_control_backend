package agent

import (
	"context"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type transitionAdapter struct {
	adapter.Adapter
	mu                         sync.Mutex
	op                         urpv1.OperatingMode
	link                       urpv1.RcLinkState
	held                       chan struct{}
	started                    chan struct{}
	applyCount                 atomic.Int32
	blockNext                  atomic.Bool
	stateEntered, stateRelease chan struct{}
}

func (s *transitionAdapter) Identity() *urpv1.RobotIdentity {
	return &urpv1.RobotIdentity{RobotId: "isolated-manual-transition"}
}
func (s *transitionAdapter) Capabilities() *urpv1.CapabilitySet {
	c := caps()
	c.OperatingModePolicy = 1
	c.Controls = append(c.Controls, &urpv1.ControlCapability{Kind: urpv1.CommandKind_COMMAND_KIND_SET_OPERATING_MODE}, &urpv1.ControlCapability{Kind: urpv1.CommandKind_COMMAND_KIND_MISSION_START})
	return c
}
func (s *transitionAdapter) State() *urpv1.RobotState {
	s.mu.Lock()
	mode := s.op
	link := s.link
	s.mu.Unlock()
	if s.blockNext.CompareAndSwap(true, false) {
		close(s.stateEntered)
		<-s.stateRelease
	}
	return &urpv1.RobotState{Mode: &urpv1.ModeState{Mode: "MANUAL", Armed: true, OperatingMode: mode, Rc: &urpv1.RcState{LinkState: link, LinkStateFresh: true}}}
}
func (s *transitionAdapter) ApplySetpoint(*urpv1.VelocitySetpoint) error {
	s.applyCount.Add(1)
	return nil
}
func (s *transitionAdapter) Hold(string) {
	select {
	case s.held <- struct{}{}:
	default:
	}
}
func (s *transitionAdapter) Execute(_ context.Context, e *urpv1.CommandEnvelope) adapter.Result {
	if e.GetSetOperatingMode() != nil {
		s.mu.Lock()
		s.op = e.GetSetOperatingMode().GetMode()
		s.mu.Unlock()
	}
	if e.GetMissionStart() != nil {
		select {
		case s.started <- struct{}{}:
		default:
		}
	}
	return adapter.Applied("isolated transition")
}
func transitionFixture(t *testing.T) (*Agent, *transitionAdapter, func(uint64) *urpv1.CommandEnvelope) {
	t.Helper()
	s := &transitionAdapter{op: 2, link: 1, held: make(chan struct{}, 8), started: make(chan struct{}, 1), stateEntered: make(chan struct{}), stateRelease: make(chan struct{})}
	a := New(Config{RobotID: s.Identity().RobotId}, slog.New(slog.DiscardHandler), s)
	now := time.Now()
	a.guard.OnLease(&urpv1.ControlLease{RobotId: a.cfg.RobotID, LeaseId: "isolated-lease", OperatorId: "op", TtlMs: 3000, ExpiresAtUnixNs: now.Add(3 * time.Second).UnixNano(), Action: urpv1.LeaseAction_LEASE_ACTION_GRANT}, now)
	env := func(seq uint64) *urpv1.CommandEnvelope {
		now := time.Now()
		return &urpv1.CommandEnvelope{RobotId: a.cfg.RobotID, OperatorId: "op", LeaseId: "isolated-lease", Sequence: seq, IssuedAtUnixNs: now.UnixNano(), ExpiresAtUnixNs: now.Add(time.Second).UnixNano(), TtlMs: 250}
	}
	return a, s, env
}
func sendEnv(t *testing.T, e *urpv1.CommandEnvelope) *nats.Msg {
	t.Helper()
	b, err := proto.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	return &nats.Msg{Data: b}
}

func TestManualWatchdogCannotStopNewMission(t *testing.T) {
	a, s, env := transitionFixture(t)
	e := env(1)
	e.Command = &urpv1.CommandEnvelope_Velocity{Velocity: transitionInput(.1, true)}
	a.onSetpoint(sendEnv(t, e))
	if s.applyCount.Load() != 1 {
		t.Fatal("manual sample not applied")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { a.watchdogLoop(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	e = env(2)
	e.Command = &urpv1.CommandEnvelope_SetOperatingMode{SetOperatingMode: &urpv1.SetOperatingModeCommand{Mode: 3}}
	a.onCommand(sendEnv(t, e))
	waitAgentCommands(t, a)
	e = env(3)
	e.Command = &urpv1.CommandEnvelope_MissionStart{MissionStart: &urpv1.MissionStartCommand{}}
	a.onCommand(sendEnv(t, e))
	select {
	case <-s.started:
	case <-time.After(time.Second):
		t.Fatal("mission not started")
	}
	select {
	case <-s.held:
		t.Fatal("old manual watchdog stopped new mission")
	case <-time.After(350 * time.Millisecond):
	}
}

func TestInFlightManualStateCannotRestoreWatchdogAfterModeChange(t *testing.T) {
	a, s, env := transitionFixture(t)
	s.blockNext.Store(true)
	e := env(1)
	e.Command = &urpv1.CommandEnvelope_Velocity{Velocity: transitionInput(.1, true)}
	done := make(chan struct{})
	go func() { a.onSetpoint(sendEnv(t, e)); close(done) }()
	<-s.stateEntered
	mode := env(2)
	mode.Command = &urpv1.CommandEnvelope_SetOperatingMode{SetOperatingMode: &urpv1.SetOperatingModeCommand{Mode: 3}}
	a.onCommand(sendEnv(t, mode))
	close(s.stateRelease)
	<-done
	if s.applyCount.Load() != 0 {
		t.Fatal("old in-flight state lookup applied manual sample after mode change")
	}
	a.ctlMu.Lock()
	active := a.remoteActive
	a.ctlMu.Unlock()
	if active {
		t.Fatal("old sample restored watchdog ownership")
	}
}

func TestZeroManualInputRetainsAuthorityUntilExplicitEnd(t *testing.T) {
	a, s, env := transitionFixture(t)
	for i, x := range []float64{.1, 0} {
		e := env(uint64(i + 1))
		sp := transitionInput(x, i == 0)
		sp.InputSequence = uint64(i + 1)
		e.Command = &urpv1.CommandEnvelope_Velocity{Velocity: sp}
		a.onSetpoint(sendEnv(t, e))
	}
	if s.applyCount.Load() != 2 {
		t.Fatal("zero sample was not applied")
	}
	a.ctlMu.Lock()
	active := a.remoteActive
	trip := a.watchdogTrip
	a.ctlMu.Unlock()
	if !active || trip {
		t.Fatal("normal zero release did not retain the enabled session")
	}
	e := env(3)
	sp := transitionInput(0, false)
	sp.InputEnd = true
	sp.InputSequence = 3
	e.Command = &urpv1.CommandEnvelope_Velocity{Velocity: sp}
	a.onSetpoint(sendEnv(t, e))
	a.ctlMu.Lock()
	active, trip = a.remoteActive, a.watchdogTrip
	a.ctlMu.Unlock()
	if active || trip {
		t.Fatal("explicit END did not close manual watchdog ownership")
	}
}

func TestRCOnEndsManualSessionWithoutOldWatchdogStoppingLaterMode(t *testing.T) {
	a, s, env := transitionFixture(t)
	e := env(1)
	e.Command = &urpv1.CommandEnvelope_Velocity{Velocity: transitionInput(.1, true)}
	a.onSetpoint(sendEnv(t, e))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { a.watchdogLoop(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	s.mu.Lock()
	s.link = 2
	s.mu.Unlock()
	select {
	case <-s.held:
	case <-time.After(time.Second):
		t.Fatal("RC on did not end remote manual authority")
	}
	a.ctlMu.Lock()
	active, trip := a.remoteActive, a.watchdogTrip
	a.ctlMu.Unlock()
	if active || trip {
		t.Fatal("RC handoff was treated as a stuck manual watchdog")
	}
	s.mu.Lock()
	s.link = 1
	s.mu.Unlock()
	time.Sleep(300 * time.Millisecond)
	if s.applyCount.Load() != 1 {
		t.Fatal("RC off replayed keyboard input")
	}
	select {
	case <-s.held:
		t.Fatal("old input watchdog triggered after RC handoff")
	default:
	}
}

func transitionInput(x float64, begin bool) *urpv1.VelocitySetpoint {
	return &urpv1.VelocitySetpoint{Frame: 4, LinearMps: &urpv1.Vector3{X: x}, InputSessionId: "3fd3e74b-86cc-4e65-8174-5c798e9888b9", InputBegin: begin, AuthorityEpoch: 1, InputSequence: 1, InputExpiresAtUnixNs: time.Now().Add(time.Second).UnixNano()}
}
