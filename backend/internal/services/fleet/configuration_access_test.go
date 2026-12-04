package fleet

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/gen/orgcs/api/v1/apiv1connect"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
)

type configurationSpy struct {
	mu     sync.Mutex
	writes int
}

func (*configurationSpy) getConfiguration(_ context.Context, _ *auth.Principal, id string, _ uint64) (*apiv1.RobotConfiguration, error) {
	return &apiv1.RobotConfiguration{RobotId: id, Modules: configurationFixture()}, nil
}
func (*configurationSpy) listConfigurations(context.Context, *auth.Principal, string, uint32, uint64) ([]*apiv1.RobotConfiguration, uint64, error) {
	return nil, 0, nil
}
func (s *configurationSpy) writeConfiguration(_ context.Context, _ *auth.Principal, id string, _ uint64, c *apiv1.ConfigurationModules, source uint64, note string) (*apiv1.RobotConfiguration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	return &apiv1.RobotConfiguration{RobotId: id, Revision: uint64(s.writes), Modules: c, RestoredFromRevision: source, Note: note}, nil
}

func TestConfigurationRPCAuthenticationAndOwnerPolicy(t *testing.T) {
	r := configurationRobotFixture()
	r.OwnerSubject = "dev-member1"
	r.Grants = []*apiv1.RobotGrant{{Subject: "dev-viewer1", Level: 1}, {Subject: "dev-member2", Level: 2}}
	spy := &configurationSpy{}
	svc := &Service{log: slog.New(slog.NewTextHandler(io.Discard, nil)), robots: map[string]*apiv1.Robot{r.RobotId: r}, live: newLiveness(time.Second, 3*time.Second), configurations: spy}
	_, rpc := apiv1connect.NewFleetServiceHandler(&handler{svc: svc}, connect.WithInterceptors(auth.NewInterceptor(auth.DevVerifier{})))
	server := httptest.NewServer(rpc)
	defer server.Close()
	client := apiv1connect.NewFleetServiceClient(http.DefaultClient, server.URL)
	for _, user := range []string{"", "viewer1", "member2", "admin", "member1"} {
		t.Run(user, func(t *testing.T) {
			token := ""
			if user != "" {
				token = "Bearer dev:" + user
			}
			read := connect.NewRequest(&apiv1.GetRobotConfigurationRequest{RobotId: r.RobotId})
			read.Header().Set("Authorization", token)
			_, err := client.GetRobotConfiguration(context.Background(), read)
			if user == "" {
				if connect.CodeOf(err) != connect.CodeUnauthenticated {
					t.Fatalf("missing authentication accepted: %v", err)
				}
			} else if err != nil {
				t.Fatalf("permitted read rejected: %v", err)
			}
			save := connect.NewRequest(&apiv1.SaveRobotConfigurationRequest{RobotId: r.RobotId, Modules: configurationFixture()})
			save.Header().Set("Authorization", token)
			_, err = client.SaveRobotConfiguration(context.Background(), save)
			if user == "member1" {
				if err != nil {
					t.Fatal(err)
				}
			} else if user == "" {
				if connect.CodeOf(err) != connect.CodeUnauthenticated {
					t.Fatal(err)
				}
			} else if connect.CodeOf(err) != connect.CodePermissionDenied {
				t.Fatalf("non-owner edited: %v", err)
			}
		})
	}
	spy.mu.Lock()
	writes := spy.writes
	spy.mu.Unlock()
	if writes != 1 {
		t.Fatalf("unauthorized request reached storage: %d writes", writes)
	}
	req := connect.NewRequest(&apiv1.GetRobotConfigurationRequest{RobotId: "cross-robot"})
	req.Header().Set("Authorization", "Bearer dev:member1")
	if _, err := client.GetRobotConfiguration(context.Background(), req); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("cross-robot leaked: %v", err)
	}
	bad := configurationFixture()
	bad.Telemetry.MaxRateHz = 51
	validation := connect.NewRequest(&apiv1.ValidateRobotConfigurationRequest{RobotId: r.RobotId, Modules: bad})
	validation.Header().Set("Authorization", "Bearer dev:viewer1")
	result, err := client.ValidateRobotConfiguration(context.Background(), validation)
	if err != nil || result.Msg.Valid || len(result.Msg.Issues) == 0 {
		t.Fatalf("invalid configuration accepted: %v", err)
	}
}
