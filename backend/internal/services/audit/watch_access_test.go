package audit

import (
	"connectrpc.com/connect"
	"context"
	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/gen/orgcs/api/v1/apiv1connect"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
	"github.com/ansl/ground-control/backend/internal/platform/pubsub"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

type alertFleet struct {
	mu     sync.RWMutex
	robots map[string]*apiv1.Robot
}

func (f *alertFleet) Get(id string) (*apiv1.Robot, bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	r, ok := f.robots[id]
	return r, ok
}
func (f *alertFleet) List() []*apiv1.Robot { return nil }
func TestAlertStreamRechecksCurrentAccessAndKeepsOtherRobots(t *testing.T) {
	visible := func(id string) *apiv1.Robot {
		return &apiv1.Robot{RobotId: id, OwnerSubject: "owner", Grants: []*apiv1.RobotGrant{{Subject: "dev-viewer1", Level: apiv1.AccessLevel_ACCESS_LEVEL_VIEW}}}
	}
	fleet := &alertFleet{robots: map[string]*apiv1.Robot{"a": visible("a"), "b": visible("b")}}
	a, b := &apiv1.Alert{RobotId: "a", AlertId: "initial-a"}, &apiv1.Alert{RobotId: "b", AlertId: "initial-b"}
	svc := &Service{fleet: fleet, hub: pubsub.New[*apiv1.Alert](), open: map[string]map[string]*apiv1.Alert{"a": {"test": a}, "b": {"test": b}}}
	_, handler := apiv1connect.NewAlertServiceHandler(&handler{svc: svc}, connect.WithInterceptors(auth.NewInterceptor(auth.DevVerifier{})))
	server := httptest.NewServer(handler)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	client := apiv1connect.NewAlertServiceClient(http.DefaultClient, server.URL)
	hidden := connect.NewRequest(&apiv1.WatchAlertsRequest{RobotId: "hidden"})
	hidden.Header().Set("Authorization", "Bearer dev:viewer1")
	denied, err := client.WatchAlerts(ctx, hidden)
	if err == nil {
		_ = denied.Receive()
		err = denied.Err()
		_ = denied.Close()
	}
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("hidden subscription: %v", err)
	}
	req := connect.NewRequest(&apiv1.WatchAlertsRequest{})
	req.Header().Set("Authorization", "Bearer dev:viewer1")
	stream, err := client.WatchAlerts(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	for i := 0; i < 2; i++ {
		if !stream.Receive() {
			t.Fatal(stream.Err())
		}
	}
	fleet.mu.Lock()
	fleet.robots["a"] = &apiv1.Robot{RobotId: "a", OwnerSubject: "other"}
	fleet.mu.Unlock()
	svc.hub.Publish(&apiv1.Alert{RobotId: "a", AlertId: "private-after-revoke"})
	svc.hub.Publish(&apiv1.Alert{RobotId: "b", AlertId: "allowed-after-revoke"})
	if !stream.Receive() || stream.Msg().GetAlert().GetAlertId() != "allowed-after-revoke" {
		t.Fatalf("cross-robot leak or permitted stream stopped: %v", stream.Msg())
	}
	cancel()
	_ = stream.Close()
	deadline := time.Now().Add(time.Second)
	for svc.hub.Len() != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if svc.hub.Len() != 0 {
		t.Fatal("alert subscription leaked")
	}
}
