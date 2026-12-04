package control

import (
	"connectrpc.com/connect"
	"context"
	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
	"github.com/ansl/ground-control/backend/internal/platform/pubsub"
	"sync"
	"testing"
	"time"
)

type changingFleet struct {
	mu    sync.RWMutex
	robot *apiv1.Robot
}

func (f *changingFleet) Get(id string) (*apiv1.Robot, bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.robot, f.robot != nil && f.robot.RobotId == id
}
func (f *changingFleet) List() []*apiv1.Robot {
	r, ok := f.Get("robot")
	if !ok {
		return nil
	}
	return []*apiv1.Robot{r}
}
func (f *changingFleet) revoke() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.robot = &apiv1.Robot{RobotId: "robot", OwnerSubject: "other"}
}
func TestWatchControlRevokesAccessBeforeDeliveryAndWhileIdle(t *testing.T) {
	for _, publish := range []bool{true, false} {
		t.Run(map[bool]string{true: "queued event", false: "idle stream"}[publish], func(t *testing.T) {
			fleet := &changingFleet{robot: &apiv1.Robot{RobotId: "robot", OwnerSubject: "other", Grants: []*apiv1.RobotGrant{{Subject: "viewer", Level: apiv1.AccessLevel_ACCESS_LEVEL_VIEW}}}}
			h := &handler{svc: &Service{fleet: fleet, hub: pubsub.New[controlEvent]()}}
			p := &auth.Principal{Subject: "viewer", Roles: []string{auth.RoleViewer}}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			delivered := make(chan *apiv1.WatchControlResponse, 10)
			done := make(chan error, 1)
			go func() {
				done <- h.watchControl(ctx, p, "robot", nil, func(r *apiv1.WatchControlResponse) error { delivered <- r; return nil })
			}()
			select {
			case <-delivered:
			case <-ctx.Done():
				t.Fatal("initial snapshot missing")
			}
			fleet.revoke()
			if publish {
				h.svc.hub.Publish(controlEvent{robotID: "robot", resp: &apiv1.WatchControlResponse{}})
			}
			select {
			case err := <-done:
				if connect.CodeOf(err) != connect.CodeNotFound {
					t.Fatalf("want hidden robot, got %v", err)
				}
			case <-ctx.Done():
				t.Fatal("revoked stream remained open")
			}
			if len(delivered) != 0 {
				t.Fatal("control event leaked after revocation")
			}
			if h.svc.hub.Len() != 0 {
				t.Fatal("subscription leaked")
			}
		})
	}
}

func TestWatchControlCancellationAndCrossRobotSubscribe(t *testing.T) {
	fleet := &changingFleet{robot: &apiv1.Robot{RobotId: "robot", OwnerSubject: "viewer"}}
	h := &handler{svc: &Service{fleet: fleet, hub: pubsub.New[controlEvent]()}}
	p := &auth.Principal{Subject: "viewer", Roles: []string{auth.RoleMember}}
	ctx := auth.WithPrincipal(context.Background(), p)
	if _, err := h.robotFor(p, "hidden", 0); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("cross-robot access: %v", err)
	}
	if err := h.WatchControl(ctx, connect.NewRequest(&apiv1.WatchControlRequest{RobotId: "hidden"}), nil); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("cross-robot subscription: %v", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	received := make(chan *apiv1.WatchControlResponse, 4)
	done := make(chan error, 1)
	go func() {
		done <- h.watchControl(ctx, p, "robot", nil, func(r *apiv1.WatchControlResponse) error { received <- r; return nil })
	}()
	select {
	case <-received:
	case <-time.After(time.Second):
		t.Fatal("no initial lease")
	}
	h.svc.hub.Publish(controlEvent{robotID: "robot", resp: &apiv1.WatchControlResponse{Event: &apiv1.WatchControlResponse_Command{Command: &apiv1.CommandRecord{CommandId: "permitted"}}}})
	select {
	case r := <-received:
		if r.GetCommand().GetCommandId() != "permitted" {
			t.Fatal("authorized event missing")
		}
	case <-time.After(time.Second):
		t.Fatal("authorized delivery timed out")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancelled stream did not close")
	}
	if h.svc.hub.Len() != 0 {
		t.Fatal("cancelled subscription leaked")
	}
}

func TestWatchControlTransferAndConcurrentDelivery(t *testing.T) {
	fleet := &changingFleet{robot: &apiv1.Robot{RobotId: "robot", OwnerSubject: "member"}}
	h := &handler{svc: &Service{fleet: fleet, hub: pubsub.New[controlEvent]()}}
	p := &auth.Principal{Subject: "member", Roles: []string{auth.RoleMember}}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	initial := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- h.watchControl(ctx, p, "robot", nil, func(r *apiv1.WatchControlResponse) error {
			if r.GetLease() != nil {
				close(initial)
			}
			if r.GetCommand().GetCommandId() == "after-transfer" {
				t.Error("post-transfer event disclosed")
			}
			return nil
		})
	}()
	<-initial
	var writers sync.WaitGroup
	writers.Add(1)
	go func() {
		defer writers.Done()
		for i := 0; i < 100; i++ {
			h.svc.hub.Publish(controlEvent{robotID: "robot", resp: &apiv1.WatchControlResponse{Event: &apiv1.WatchControlResponse_Command{Command: &apiv1.CommandRecord{CommandId: "before-transfer"}}}})
		}
	}()
	fleet.revoke() // Copy-on-write ownership transfer is visible before these events are queued.
	for i := 0; i < 20; i++ {
		h.svc.hub.Publish(controlEvent{robotID: "robot", resp: &apiv1.WatchControlResponse{Event: &apiv1.WatchControlResponse_Command{Command: &apiv1.CommandRecord{CommandId: "after-transfer"}}}})
	}
	writers.Wait()
	select {
	case err := <-done:
		if connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("transfer did not close access: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("obsolete owner kept stream")
	}
}
