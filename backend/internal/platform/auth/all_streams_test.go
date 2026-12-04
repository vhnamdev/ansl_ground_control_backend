package auth

import (
	"connectrpc.com/connect"
	"context"
	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/gen/orgcs/api/v1/apiv1connect"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type streamReceiver interface {
	Receive() bool
	Err() error
	Close() error
}
type tokenDeadlines map[string]time.Time

func (d tokenDeadlines) Verify(_ context.Context, raw string) (*Principal, error) {
	expiry, ok := d[raw]
	if !ok || !time.Now().Before(expiry) {
		return nil, ErrUnauthenticated
	}
	return &Principal{Subject: "viewer", Roles: []string{RoleViewer}, ExpiresAt: expiry}, nil
}

type allStreamSources struct {
	expirySource
	apiv1connect.UnimplementedFleetServiceHandler
	apiv1connect.UnimplementedControlServiceHandler
	apiv1connect.UnimplementedAlertServiceHandler
}

func emitUntilCancelled(ctx context.Context, send func() error) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := send(); err != nil {
				return err
			}
		}
	}
}
func (*allStreamSources) WatchFleet(ctx context.Context, _ *connect.Request[apiv1.WatchFleetRequest], s *connect.ServerStream[apiv1.WatchFleetResponse]) error {
	return emitUntilCancelled(ctx, func() error { return s.Send(&apiv1.WatchFleetResponse{}) })
}
func (*allStreamSources) WatchControl(ctx context.Context, _ *connect.Request[apiv1.WatchControlRequest], s *connect.ServerStream[apiv1.WatchControlResponse]) error {
	return emitUntilCancelled(ctx, func() error { return s.Send(&apiv1.WatchControlResponse{}) })
}
func (*allStreamSources) WatchLidar(ctx context.Context, _ *connect.Request[apiv1.WatchLidarRequest], s *connect.ServerStream[apiv1.WatchLidarResponse]) error {
	return emitUntilCancelled(ctx, func() error { return s.Send(&apiv1.WatchLidarResponse{}) })
}
func (*allStreamSources) WatchAlerts(ctx context.Context, _ *connect.Request[apiv1.WatchAlertsRequest], s *connect.ServerStream[apiv1.WatchAlertsResponse]) error {
	return emitUntilCancelled(ctx, func() error { return s.Send(&apiv1.WatchAlertsResponse{}) })
}
func bearerRequest[T any](body *T, token string) *connect.Request[T] {
	r := connect.NewRequest(body)
	r.Header().Set("Authorization", "Bearer "+token)
	return r
}

func TestEveryStreamingRPCEnforcesExpiryAndAllowsRenewedCredentials(t *testing.T) {
	source := &allStreamSources{}
	fixtures := []struct {
		name    string
		handler func(connect.HandlerOption) http.Handler
		open    func(context.Context, string, string) (streamReceiver, error)
	}{
		{"WatchFleet", func(o connect.HandlerOption) http.Handler {
			_, h := apiv1connect.NewFleetServiceHandler(source, o)
			return h
		}, func(ctx context.Context, u, token string) (streamReceiver, error) {
			return apiv1connect.NewFleetServiceClient(http.DefaultClient, u).WatchFleet(ctx, bearerRequest(&apiv1.WatchFleetRequest{}, token))
		}},
		{"WatchTelemetry", func(o connect.HandlerOption) http.Handler {
			_, h := apiv1connect.NewTelemetryServiceHandler(source, o)
			return h
		}, func(ctx context.Context, u, token string) (streamReceiver, error) {
			return apiv1connect.NewTelemetryServiceClient(http.DefaultClient, u).WatchTelemetry(ctx, bearerRequest(&apiv1.WatchTelemetryRequest{}, token))
		}},
		{"WatchLidar", func(o connect.HandlerOption) http.Handler {
			_, h := apiv1connect.NewTelemetryServiceHandler(source, o)
			return h
		}, func(ctx context.Context, u, token string) (streamReceiver, error) {
			return apiv1connect.NewTelemetryServiceClient(http.DefaultClient, u).WatchLidar(ctx, bearerRequest(&apiv1.WatchLidarRequest{RobotId: "ugv-001"}, token))
		}},
		{"WatchControl", func(o connect.HandlerOption) http.Handler {
			_, h := apiv1connect.NewControlServiceHandler(source, o)
			return h
		}, func(ctx context.Context, u, token string) (streamReceiver, error) {
			return apiv1connect.NewControlServiceClient(http.DefaultClient, u).WatchControl(ctx, bearerRequest(&apiv1.WatchControlRequest{}, token))
		}},
		{"WatchAlerts", func(o connect.HandlerOption) http.Handler {
			_, h := apiv1connect.NewAlertServiceHandler(source, o)
			return h
		}, func(ctx context.Context, u, token string) (streamReceiver, error) {
			return apiv1connect.NewAlertServiceClient(http.DefaultClient, u).WatchAlerts(ctx, bearerRequest(&apiv1.WatchAlertsRequest{}, token))
		}},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			expiry := time.Now().Add(250 * time.Millisecond)
			verifier := tokenDeadlines{"valid": expiry, "renewed": expiry.Add(time.Minute), "expired": expiry.Add(-time.Minute)}
			server := httptest.NewServer(fixture.handler(connect.WithInterceptors(NewInterceptor(verifier))))
			defer server.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			rejected, err := fixture.open(ctx, server.URL, "expired")
			if err == nil {
				_ = rejected.Receive()
				err = rejected.Err()
				_ = rejected.Close()
			}
			if connect.CodeOf(err) != connect.CodeUnauthenticated {
				t.Fatalf("expired token opened stream: %v", err)
			}
			stream, err := fixture.open(ctx, server.URL, "valid")
			if err != nil {
				t.Fatal(err)
			}
			delivered := 0
			for stream.Receive() {
				delivered++
				if time.Now().After(expiry.Add(300 * time.Millisecond)) {
					t.Fatal("stream survived expiration")
				}
			}
			if delivered == 0 || connect.CodeOf(stream.Err()) != connect.CodeUnauthenticated {
				t.Fatalf("lifecycle: received=%d err=%v", delivered, stream.Err())
			}
			_ = stream.Close()
			renewed, err := fixture.open(ctx, server.URL, "renewed")
			if err != nil {
				t.Fatal(err)
			}
			if !renewed.Receive() {
				t.Fatalf("renewed credentials failed: %v", renewed.Err())
			}
			_ = renewed.Close()
		})
	}
}
