//go:build integration

package fleet

import (
	"context"
	"io"
	"io/fs"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"connectrpc.com/connect"
	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/gen/orgcs/api/v1/apiv1connect"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
	"github.com/ansl/ground-control/backend/internal/platform/database"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"
)

func configurationHTTPRequest[T any](message *T, user string) *connect.Request[T] {
	req := connect.NewRequest(message)
	if user != "" {
		req.Header().Set("Authorization", "Bearer dev:"+user)
	}
	return req
}

// This tests real generated routes + auth + SQL persistence together. It never
// connects to NATS, initializes a robot adapter or uses the development database.
func TestConfigurationAPIHTTPPersistence(t *testing.T) {
	dsn := os.Getenv("ORGCS_TEST_CONFIGURATION_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires a disposable configuration audit database")
	}
	u, err := url.Parse(dsn)
	if err != nil || u.Path != "/ansl_configuration_audit" || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") {
		t.Fatal("refusing a non-isolated configuration database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	migrations, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	if err = database.Migrate(ctx, log, pool, "fleet", migrations); err != nil {
		t.Fatal(err)
	}
	store := &store{db: pool}
	for _, format := range []string{"binary", "json"} {
		t.Run(format, func(t *testing.T) {
			r := configurationRobotFixture()
			r.RobotId = "isolated-http-" + format
			if _, err := store.insertOwned(ctx, r, "dev-member1", "member1"); err != nil {
				t.Fatal(err)
			}
			if err := store.saveAnnounce(ctx, r.RobotId, nil, r.Capabilities, time.Now()); err != nil {
				t.Fatal(err)
			}
			r, err = store.grant(ctx, r.RobotId, "dev-viewer1", "viewer1", apiv1.AccessLevel_ACCESS_LEVEL_VIEW, "dev-member1")
			if err != nil {
				t.Fatal(err)
			}
			svc := &Service{log: log, store: store, live: newLiveness(time.Second, 3*time.Second), robots: map[string]*apiv1.Robot{r.RobotId: r}}
			_, rpc := apiv1connect.NewFleetServiceHandler(&handler{svc: svc}, connect.WithInterceptors(auth.NewInterceptor(auth.DevVerifier{})))
			server := httptest.NewServer(rpc)
			defer server.Close()
			var options []connect.ClientOption
			if format == "json" {
				options = append(options, connect.WithProtoJSON())
			}
			client := apiv1connect.NewFleetServiceClient(server.Client(), server.URL, options...)
			id := r.RobotId
			if _, err := client.GetRobotConfiguration(ctx, configurationHTTPRequest(&apiv1.GetRobotConfigurationRequest{RobotId: id}, "")); connect.CodeOf(err) != connect.CodeUnauthenticated {
				t.Fatalf("anonymous request accepted: %v", err)
			}
			initial, err := client.GetRobotConfiguration(ctx, configurationHTTPRequest(&apiv1.GetRobotConfigurationRequest{RobotId: id}, "member1"))
			if err != nil {
				t.Fatal(err)
			}
			if initial.Msg.GetConfiguration().GetRevision() != 0 || initial.Msg.GetConfiguration().GetModules().GetSchemaVersion() != 1 {
				t.Fatal("initial HTTP document is invalid")
			}
			invalid := configurationFixture()
			invalid.Telemetry.MaxRateHz = 51
			validation, err := client.ValidateRobotConfiguration(ctx, configurationHTTPRequest(&apiv1.ValidateRobotConfigurationRequest{RobotId: id, Modules: invalid}, "member1"))
			if err != nil || validation.Msg.GetValid() || len(validation.Msg.GetIssues()) == 0 {
				t.Fatalf("invalid config validation: %v", err)
			}
			if _, err := client.SaveRobotConfiguration(ctx, configurationHTTPRequest(&apiv1.SaveRobotConfigurationRequest{RobotId: id, Modules: invalid}, "member1")); connect.CodeOf(err) != connect.CodeInvalidArgument {
				t.Fatalf("invalid config persisted: %v", err)
			}
			valid := configurationFixture()
			validation, err = client.ValidateRobotConfiguration(ctx, configurationHTTPRequest(&apiv1.ValidateRobotConfigurationRequest{RobotId: id, Modules: valid}, "member1"))
			if err != nil || !validation.Msg.GetValid() {
				t.Fatalf("valid config rejected: %v", err)
			}
			first, err := client.SaveRobotConfiguration(ctx, configurationHTTPRequest(&apiv1.SaveRobotConfigurationRequest{RobotId: id, Modules: valid, Note: "HTTP first"}, "member1"))
			if err != nil {
				t.Fatal(err)
			}
			if first.Msg.GetConfiguration().GetRevision() != 1 {
				t.Fatal("first saved HTTP revision is not 1")
			}
			if _, err := client.SaveRobotConfiguration(ctx, configurationHTTPRequest(&apiv1.SaveRobotConfigurationRequest{RobotId: id, ExpectedRevision: 0, Modules: valid}, "member1")); connect.CodeOf(err) != connect.CodeAborted {
				t.Fatalf("stale revision was accepted: %v", err)
			}
			changed := proto.Clone(valid).(*apiv1.ConfigurationModules)
			changed.Mission.DefaultSpeedMps = 1.5
			if _, err := client.SaveRobotConfiguration(ctx, configurationHTTPRequest(&apiv1.SaveRobotConfigurationRequest{RobotId: id, ExpectedRevision: 1, Modules: changed}, "member1")); err != nil {
				t.Fatal(err)
			}
			history, err := client.ListRobotConfigurationRevisions(ctx, configurationHTTPRequest(&apiv1.ListRobotConfigurationRevisionsRequest{RobotId: id, PageSize: 1}, "member1"))
			if err != nil {
				t.Fatal(err)
			}
			if len(history.Msg.GetConfigurations()) != 1 || history.Msg.GetConfigurations()[0].GetRevision() != 2 || history.Msg.GetNextBeforeRevision() != 2 {
				t.Fatal("HTTP pagination failed")
			}
			last, err := client.ListRobotConfigurationRevisions(ctx, configurationHTTPRequest(&apiv1.ListRobotConfigurationRevisionsRequest{RobotId: id, PageSize: 1, BeforeRevision: 2}, "viewer1"))
			if err != nil || len(last.Msg.GetConfigurations()) != 1 || !proto.Equal(last.Msg.GetConfigurations()[0], first.Msg.GetConfiguration()) {
				t.Fatalf("viewer history roundtrip: %v", err)
			}
			restored, err := client.RestoreRobotConfiguration(ctx, configurationHTTPRequest(&apiv1.RestoreRobotConfigurationRequest{RobotId: id, ExpectedRevision: 2, SourceRevision: 1, Note: "HTTP restore"}, "member1"))
			if err != nil {
				t.Fatal(err)
			}
			c := restored.Msg.GetConfiguration()
			if c.GetRevision() != 3 || c.GetRestoredFromRevision() != 1 || !proto.Equal(c.GetModules(), valid) {
				t.Fatal("HTTP restore failed")
			}
			latest, err := client.GetRobotConfiguration(ctx, configurationHTTPRequest(&apiv1.GetRobotConfigurationRequest{RobotId: id}, "viewer1"))
			if err != nil || !proto.Equal(latest.Msg.GetConfiguration(), c) {
				t.Fatalf("SQL-backed HTTP read failed: %v", err)
			}
			for _, user := range []string{"viewer1", "member2", "admin"} {
				_, err := client.SaveRobotConfiguration(ctx, configurationHTTPRequest(&apiv1.SaveRobotConfigurationRequest{RobotId: id, ExpectedRevision: 3, Modules: valid}, user))
				code := connect.CodeOf(err)
				if code != connect.CodePermissionDenied && code != connect.CodeNotFound {
					t.Fatalf("%s wrote another owner's config: %v", user, err)
				}
			}
			if _, err := client.GetRobotConfiguration(ctx, configurationHTTPRequest(&apiv1.GetRobotConfigurationRequest{RobotId: id}, "member2")); connect.CodeOf(err) != connect.CodeNotFound {
				t.Fatalf("cross-user config leaked: %v", err)
			}
			if _, err := client.GetRobotConfiguration(ctx, configurationHTTPRequest(&apiv1.GetRobotConfigurationRequest{RobotId: id, Revision: ^uint64(0)}, "member1")); connect.CodeOf(err) != connect.CodeInvalidArgument {
				t.Fatalf("revision overflow accepted: %v", err)
			}
		})
	}
}
