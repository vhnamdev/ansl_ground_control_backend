package agent

import (
	"context"
	"log/slog"
	"testing"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
)

type pendingMotionAdapter struct {
	adapter.Adapter
	entered chan context.Context
	exited  chan struct{}
	held    chan struct{}
}

func (s *pendingMotionAdapter) Identity() *urpv1.RobotIdentity {
	return &urpv1.RobotIdentity{RobotId: "isolated-pending-velocity"}
}

func (s *pendingMotionAdapter) Capabilities() *urpv1.CapabilitySet {
	return &urpv1.CapabilitySet{Controls: []*urpv1.ControlCapability{{Kind: urpv1.CommandKind_COMMAND_KIND_MISSION_START}}}
}
func (s *pendingMotionAdapter) State() *urpv1.RobotState {
	return &urpv1.RobotState{Mode: &urpv1.ModeState{Mode: "HOLD", OperatingMode: urpv1.OperatingMode_OPERATING_MODE_MISSION}}
}
func (s *pendingMotionAdapter) Hold(string) {
	select {
	case s.held <- struct{}{}:
	default:
	}
}
func (s *pendingMotionAdapter) Execute(ctx context.Context, env *urpv1.CommandEnvelope) adapter.Result {
	if env.GetMissionStart() == nil {
		return adapter.Accepted("isolated stop")
	}
	s.entered <- ctx
	<-ctx.Done()
	close(s.exited)
	return adapter.Result{Status: urpv1.AckStatus_ACK_STATUS_FAILED, Message: ctx.Err().Error()}
}
func isolatedMsg(t *testing.T, p proto.Message) *nats.Msg {
	t.Helper()
	b, err := proto.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return &nats.Msg{Data: b}
}

func TestAgentPendingMissionCancellation(t *testing.T) {
	for _, reason := range []string{"STOP", "lease revoke", "lease expiry"} {
		t.Run(reason, func(t *testing.T) {
			stub := &pendingMotionAdapter{entered: make(chan context.Context, 1), exited: make(chan struct{}), held: make(chan struct{}, 1)}
			a := New(Config{RobotID: "isolated-pending-velocity"}, slog.New(slog.DiscardHandler), stub)
			now := time.Now()
			ttl := time.Second
			if reason == "lease expiry" {
				ttl = 60 * time.Millisecond
			}
			a.guard.OnLease(&urpv1.ControlLease{RobotId: a.cfg.RobotID, LeaseId: "isolated-lease", OperatorId: "op", TtlMs: uint32(ttl.Milliseconds()), ExpiresAtUnixNs: now.Add(ttl).UnixNano(), Action: urpv1.LeaseAction_LEASE_ACTION_GRANT}, now)
			env := &urpv1.CommandEnvelope{RobotId: a.cfg.RobotID, LeaseId: "isolated-lease", OperatorId: "op", Sequence: 1, IssuedAtUnixNs: now.UnixNano(), ExpiresAtUnixNs: now.Add(time.Second).UnixNano(), Command: &urpv1.CommandEnvelope_MissionStart{MissionStart: &urpv1.MissionStartCommand{}}}
			// This must return while Execute waits, freeing the subscriber for STOP.
			returned := make(chan struct{})
			go func() { a.onCommand(isolatedMsg(t, env)); close(returned) }()
			var commandCtx context.Context
			select {
			case commandCtx = <-stub.entered:
			case <-time.After(time.Second):
				t.Fatal("mission not dispatched")
			}
			select {
			case <-returned:
			case <-time.After(time.Second):
				t.Fatal("mission blocked command subscriber")
			}
			switch reason {
			case "STOP":
				stop := proto.Clone(env).(*urpv1.CommandEnvelope)
				stop.Sequence = 2
				stop.Command = &urpv1.CommandEnvelope_StopMotion{StopMotion: &urpv1.StopMotionCommand{}}
				a.onCommand(isolatedMsg(t, stop))
			case "lease revoke":
				a.onLease(isolatedMsg(t, &urpv1.ControlLease{RobotId: a.cfg.RobotID, LeaseId: env.LeaseId, Action: urpv1.LeaseAction_LEASE_ACTION_REVOKE}))
				select {
				case <-stub.held:
				case <-time.After(time.Second):
					t.Fatal("lease loss did not request hold for pending mission")
				}
			case "lease expiry":
				deadline, ok := commandCtx.Deadline()
				if !ok || deadline.After(now.Add(ttl)) {
					t.Fatal("command outlives lease")
				}
			}
			select {
			case <-stub.exited:
			case <-time.After(time.Second):
				t.Fatal("pending mission not cancelled")
			}
		})
	}
}
