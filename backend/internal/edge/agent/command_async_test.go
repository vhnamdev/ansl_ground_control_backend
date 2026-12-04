package agent

import (
	"context"
	"testing"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
)

type pendingBoundedAdapter struct {
	*transitionAdapter
	entered chan context.Context
	exited  chan struct{}
	stopped chan struct{}
}

func (s *pendingBoundedAdapter) Capabilities() *urpv1.CapabilitySet {
	caps := s.transitionAdapter.Capabilities()
	caps.Controls = append(caps.Controls, &urpv1.ControlCapability{Kind: urpv1.CommandKind_COMMAND_KIND_SET_MODE}, &urpv1.ControlCapability{Kind: urpv1.CommandKind_COMMAND_KIND_DISARM})
	return caps
}
func (s *pendingBoundedAdapter) Execute(ctx context.Context, env *urpv1.CommandEnvelope) adapter.Result {
	if env.GetStopMotion() != nil {
		s.stopped <- struct{}{}
		return adapter.Accepted("isolated STOP")
	}
	s.entered <- ctx
	<-ctx.Done()
	s.exited <- struct{}{}
	return adapter.Result{Status: urpv1.AckStatus_ACK_STATUS_FAILED, Message: ctx.Err().Error()}
}
func waitAgentCommands(t *testing.T, a *Agent) {
	t.Helper()
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		a.ctlMu.Lock()
		clean := len(a.commandCancels) == 0 && a.manualTransitions == 0 && a.motionCancel == nil
		a.ctlMu.Unlock()
		if clean {
			return
		}
		time.Sleep(time.Millisecond)
	}
	a.ctlMu.Lock()
	defer a.ctlMu.Unlock()
	t.Fatalf("command cleanup leaked map=%d transitions=%d motion=%v", len(a.commandCancels), a.manualTransitions, a.motionCancel != nil)
}
func boundedCommand(env *urpv1.CommandEnvelope, kind string) {
	switch kind {
	case "mode":
		env.Command = &urpv1.CommandEnvelope_SetMode{SetMode: &urpv1.SetModeCommand{Mode: "MANUAL"}}
	case "operating-mode":
		env.Command = &urpv1.CommandEnvelope_SetOperatingMode{SetOperatingMode: &urpv1.SetOperatingModeCommand{Mode: urpv1.OperatingMode_OPERATING_MODE_MISSION}}
	case "disarm":
		env.Command = &urpv1.CommandEnvelope_Disarm{Disarm: &urpv1.DisarmCommand{}}
	}
}

func TestBoundedCommandsFreeSerializedSubscriberForStop(t *testing.T) {
	for _, kind := range []string{"mode", "operating-mode", "disarm"} {
		for _, reason := range []string{"STOP", "lease revoke", "deadline"} {
			t.Run(kind+"/"+reason, func(t *testing.T) {
				a, base, env := transitionFixture(t)
				stub := &pendingBoundedAdapter{transitionAdapter: base, entered: make(chan context.Context, 2), exited: make(chan struct{}, 2), stopped: make(chan struct{}, 1)}
				a.adapter = stub
				t.Cleanup(func() { a.failSafe("isolated test cleanup", "test.cleanup"); waitAgentCommands(t, a) })
				first := env(1)
				boundedCommand(first, kind)
				if reason == "deadline" {
					first.ExpiresAtUnixNs = time.Now().Add(50 * time.Millisecond).UnixNano()
				}
				returned := make(chan struct{})
				go func() { a.onCommand(sendEnv(t, first)); close(returned) }()
				var commandCtx context.Context
				select {
				case commandCtx = <-stub.entered:
				case <-time.After(time.Second):
					t.Fatal("bounded command not dispatched")
				}
				// onCommand is the serialized NATS callback. It must finish before Execute's
				// ACK/heartbeat wait, so the next callback can process STOP immediately.
				select {
				case <-returned:
				case <-time.After(100 * time.Millisecond):
					t.Fatal("bounded command blocked the serialized subscriber")
				}
				if reason != "deadline" && commandCtx.Err() != nil {
					t.Fatal("command cancelled itself before interruption")
				}
				switch reason {
				case "STOP":
					stop := env(2)
					stop.Command = &urpv1.CommandEnvelope_StopMotion{StopMotion: &urpv1.StopMotionCommand{}}
					a.onCommand(sendEnv(t, stop))
					select {
					case <-stub.stopped:
					default:
						t.Fatal("next serialized STOP callback did not execute")
					}
				case "lease revoke":
					a.onLease(isolatedMsg(t, &urpv1.ControlLease{RobotId: a.cfg.RobotID, LeaseId: first.LeaseId, Action: urpv1.LeaseAction_LEASE_ACTION_REVOKE}))
				}
				select {
				case <-commandCtx.Done():
				case <-time.After(time.Second):
					t.Fatal("pending bounded command was not cancelled")
				}
				select {
				case <-stub.exited:
				case <-time.After(time.Second):
					t.Fatal("bounded command did not exit")
				}
				waitAgentCommands(t, a)
			})
		}
	}
}

func TestSupersedingBoundedCommandDoesNotCancelItself(t *testing.T) {
	a, base, env := transitionFixture(t)
	stub := &pendingBoundedAdapter{transitionAdapter: base, entered: make(chan context.Context, 2), exited: make(chan struct{}, 2), stopped: make(chan struct{}, 1)}
	a.adapter = stub
	t.Cleanup(func() { a.failSafe("isolated test cleanup", "test.cleanup"); waitAgentCommands(t, a) })
	first := env(1)
	boundedCommand(first, "mode")
	a.onCommand(sendEnv(t, first))
	var oldCtx context.Context
	select {
	case oldCtx = <-stub.entered:
	case <-time.After(time.Second):
		t.Fatal("first mode command not dispatched")
	}
	second := env(2)
	boundedCommand(second, "mode")
	a.onCommand(sendEnv(t, second))
	var newCtx context.Context
	select {
	case newCtx = <-stub.entered:
	case <-time.After(time.Second):
		t.Fatal("superseding mode command not dispatched")
	}
	select {
	case <-oldCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("old mode command not cancelled")
	}
	if newCtx.Err() != nil {
		t.Fatal("superseding command cancelled itself")
	}
	stop := env(3)
	stop.Command = &urpv1.CommandEnvelope_StopMotion{StopMotion: &urpv1.StopMotionCommand{}}
	a.onCommand(sendEnv(t, stop))
	select {
	case <-newCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("STOP did not cancel newest mode command")
	}
	waitAgentCommands(t, a)
}
