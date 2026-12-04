package fleet

import (
	"connectrpc.com/connect"
	"context"
	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/gen/orgcs/api/v1/apiv1connect"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
	"github.com/ansl/ground-control/backend/internal/platform/pubsub"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestWatchFleetRechecksStaleQueuedGrantsAndTransfer(t *testing.T) {
	for _, transfer := range []bool{false, true} {
		t.Run(map[bool]string{false: "unshare", true: "transfer"}[transfer], func(t *testing.T) {
			user, subject := "viewer1", "dev-viewer1"
			robot := func(id string) *apiv1.Robot {
				return &apiv1.Robot{RobotId: id, OwnerSubject: "owner", Grants: []*apiv1.RobotGrant{{Subject: subject, Level: apiv1.AccessLevel_ACCESS_LEVEL_VIEW}}}
			}
			if transfer {
				user, subject = "member1", "dev-member1"
			}
			a, b := robot("a"), robot("b")
			if transfer {
				a.OwnerSubject = subject
				b.OwnerSubject = subject
			}
			svc := &Service{robots: map[string]*apiv1.Robot{"a": a, "b": b}, live: newLiveness(time.Second, 2*time.Second), hub: pubsub.New[*apiv1.WatchFleetResponse]()}
			_, handler := apiv1connect.NewFleetServiceHandler(&handler{svc: svc}, connect.WithInterceptors(auth.NewInterceptor(auth.DevVerifier{})))
			server := httptest.NewServer(handler)
			defer server.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			req := connect.NewRequest(&apiv1.WatchFleetRequest{})
			req.Header().Set("Authorization", "Bearer dev:"+user)
			stream, err := apiv1connect.NewFleetServiceClient(http.DefaultClient, server.URL).WatchFleet(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Close()
			initial := map[string]bool{}
			for i := 0; i < 2; i++ {
				if !stream.Receive() {
					t.Fatal(stream.Err())
				}
				initial[stream.Msg().GetUpsert().GetRobotId()] = true
			}
			if !initial["a"] || !initial["b"] {
				t.Fatal("initial permitted robots missing")
			}
			svc.mu.Lock()
			svc.robots["a"] = &apiv1.Robot{RobotId: "a", OwnerSubject: "someone-else"}
			svc.mu.Unlock()
			// Deliberately enqueue the old authorized row after the cache has changed.
			svc.hub.Publish(&apiv1.WatchFleetResponse{Event: &apiv1.WatchFleetResponse_Upsert{Upsert: a}})
			if !stream.Receive() {
				t.Fatal(stream.Err())
			}
			if stream.Msg().GetRemovedRobotId() != "a" {
				t.Fatalf("old grants disclosed: %v", stream.Msg())
			}
			svc.hub.Publish(&apiv1.WatchFleetResponse{Event: &apiv1.WatchFleetResponse_Upsert{Upsert: b}})
			if !stream.Receive() || stream.Msg().GetUpsert().GetRobotId() != "b" {
				t.Fatal("revoking a must not stop permitted b")
			}
			cancel()
			_ = stream.Close()
			deadline := time.Now().Add(time.Second)
			for svc.hub.Len() != 0 && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			if svc.hub.Len() != 0 {
				t.Fatal("fleet subscription not cleaned up")
			}
		})
	}
}
