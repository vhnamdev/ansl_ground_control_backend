package telemetry

import (
	"connectrpc.com/connect"
	"context"
	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/gen/orgcs/api/v1/apiv1connect"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

type changingTelemetryFleet struct {
	mu     sync.RWMutex
	robots map[string]*apiv1.Robot
}

func (f *changingTelemetryFleet) Get(id string) (*apiv1.Robot, bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	r, ok := f.robots[id]
	return r, ok
}
func (f *changingTelemetryFleet) List() []*apiv1.Robot {
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := []*apiv1.Robot{}
	for _, r := range f.robots {
		out = append(out, r)
	}
	return out
}
func TestTelemetryStreamKeepsPermittedRobotsAndCleansUp(t *testing.T) {
	robot := func(id string) *apiv1.Robot {
		return &apiv1.Robot{RobotId: id, OwnerSubject: "owner", Grants: []*apiv1.RobotGrant{{Subject: "dev-viewer1", Level: apiv1.AccessLevel_ACCESS_LEVEL_VIEW}}}
	}
	fleet := &changingTelemetryFleet{robots: map[string]*apiv1.Robot{"a": robot("a"), "b": robot("b")}}
	svc := newService(slog.New(slog.NewTextHandler(io.Discard, nil)), fleet, time.Second, 2*time.Second)
	state := func(id string, seq uint64) *urpv1.RobotState {
		return &urpv1.RobotState{Header: &urpv1.Header{RobotId: id, SessionId: "isolated", Sequence: seq, SourceTimeUnixNs: 1}, Quality: urpv1.DataQuality_DATA_QUALITY_SIMULATED}
	}
	for _, id := range []string{"a", "b"} {
		if !svc.ingestState(id, state(id, 1)) {
			t.Fatal("fixture rejected")
		}
	}
	_, handler := apiv1connect.NewTelemetryServiceHandler(&handler{svc: svc}, connect.WithInterceptors(auth.NewInterceptor(auth.DevVerifier{})))
	server := httptest.NewServer(handler)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req := connect.NewRequest(&apiv1.WatchTelemetryRequest{})
	req.Header().Set("Authorization", "Bearer dev:viewer1")
	stream, err := apiv1connect.NewTelemetryServiceClient(http.DefaultClient, server.URL).WatchTelemetry(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	initial := map[string]bool{}
	for i := 0; i < 2; i++ {
		if !stream.Receive() {
			t.Fatal(stream.Err())
		}
		initial[stream.Msg().GetState().GetRobotId()] = true
	}
	if !initial["a"] || !initial["b"] {
		t.Fatal("initial scope incomplete")
	}
	fleet.mu.Lock()
	fleet.robots["a"] = &apiv1.Robot{RobotId: "a", OwnerSubject: "other"}
	fleet.mu.Unlock()
	svc.ingestState("a", state("a", 2))
	svc.ingestState("b", state("b", 2))
	if !stream.Receive() || stream.Msg().GetState().GetRobotId() != "b" {
		t.Fatalf("unauthorized robot event or missing permitted event: %v", stream.Msg())
	}
	cancel()
	_ = stream.Close()
	count := func() int { svc.subsMu.RLock(); defer svc.subsMu.RUnlock(); return len(svc.subs) }
	deadline := time.Now().Add(time.Second)
	for count() != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if count() != 0 {
		t.Fatal("telemetry subscription leaked")
	}
}
