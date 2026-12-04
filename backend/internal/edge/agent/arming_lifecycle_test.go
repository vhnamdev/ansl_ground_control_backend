package agent

import (
	"context"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
	"testing"
	"time"
)

type armLifecycleAdapter struct {
	*transitionAdapter
	entered  chan context.Context
	finished chan struct{}
}

func (s *armLifecycleAdapter) Capabilities() *urpv1.CapabilitySet {
	c := s.transitionAdapter.Capabilities()
	c.Controls = append(c.Controls, &urpv1.ControlCapability{Kind: urpv1.CommandKind_COMMAND_KIND_ARM})
	return c
}
func (s *armLifecycleAdapter) Execute(ctx context.Context, env *urpv1.CommandEnvelope) adapter.Result {
	if env.GetArm() != nil {
		s.entered <- ctx
		<-ctx.Done()
		close(s.finished)
		return adapter.Rejected(urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED, ctx.Err().Error())
	}
	return s.transitionAdapter.Execute(ctx, env)
}
func TestManualArmDoesNotCancelItselfAndLeaseRevokeCancelsIt(t *testing.T) {
	a, base, envelope := transitionFixture(t)
	s := &armLifecycleAdapter{transitionAdapter: base, entered: make(chan context.Context, 1), finished: make(chan struct{})}
	a.adapter = s
	env := envelope(1)
	env.Command = &urpv1.CommandEnvelope_Arm{Arm: &urpv1.ArmCommand{}}
	a.onCommand(sendEnv(t, env))
	var ctx context.Context
	select {
	case ctx = <-s.entered:
	case <-time.After(time.Second):
		t.Fatal("ARM did not start")
	}
	if err := ctx.Err(); err != nil {
		t.Fatal("ARM cancelled its own registration", err)
	}
	lease := &urpv1.ControlLease{RobotId: a.cfg.RobotID, LeaseId: env.LeaseId, Action: urpv1.LeaseAction_LEASE_ACTION_REVOKE}
	data, err := proto.Marshal(lease)
	if err != nil {
		t.Fatal(err)
	}
	a.onLease(&nats.Msg{Data: data})
	select {
	case <-s.finished:
	case <-time.After(time.Second):
		t.Fatal("revoked lease left ARM running")
	}
}
