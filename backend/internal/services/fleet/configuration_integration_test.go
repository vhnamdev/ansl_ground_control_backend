//go:build integration

package fleet

import (
	"context"
	"io"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"connectrpc.com/connect"
	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
	"github.com/ansl/ground-control/backend/internal/platform/database"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"
)

func TestConfigurationPersistenceIsolationAndConcurrency(t *testing.T) {
	dsn := os.Getenv("ORGCS_TEST_CONFIGURATION_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires a disposable configuration audit database")
	}
	u, err := url.Parse(dsn)
	if err != nil || u.Path != "/ansl_configuration_audit" || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") {
		t.Fatal("refusing a non-isolated configuration database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	old := fstest.MapFS{}
	for _, name := range []string{"0001_init.sql", "0002_ownership.sql", "0003_robot_keys.sql", "0004_password_reset_requests.sql"} {
		data, err := fs.ReadFile(migrationsFS, "migrations/"+name)
		if err != nil {
			t.Fatal(err)
		}
		old[name] = &fstest.MapFile{Data: data}
	}
	if err = database.Migrate(ctx, log, pool, "fleet", old); err != nil {
		t.Fatal(err)
	}
	store := &store{db: pool}
	r := configurationRobotFixture()
	if _, err = store.insertOwned(ctx, r, "owner", "owner"); err != nil {
		t.Fatal(err)
	}
	if err = store.saveAnnounce(ctx, r.RobotId, nil, r.Capabilities, time.Now()); err != nil {
		t.Fatal(err)
	}
	all, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = database.Migrate(ctx, log, pool, "fleet", all); err != nil {
			t.Fatal(err)
		}
	}
	owner := &auth.Principal{Subject: "owner", Roles: []string{auth.RoleMember}}
	r, err = store.configurationRobot(ctx, owner, r.RobotId, nil, false)
	if err != nil {
		t.Fatal("legacy robot lost during migration:", err)
	}
	h := &handler{svc: &Service{log: log, store: store, live: newLiveness(time.Second, 3*time.Second), robots: map[string]*apiv1.Robot{r.RobotId: r}}}
	ownerCtx := auth.WithPrincipal(ctx, owner)
	initial, err := h.GetRobotConfiguration(ownerCtx, connect.NewRequest(&apiv1.GetRobotConfigurationRequest{RobotId: r.RobotId}))
	if err != nil || initial.Msg.Configuration.Revision != 0 {
		t.Fatalf("initial configuration: %v %v", initial, err)
	}
	first, err := h.SaveRobotConfiguration(ownerCtx, connect.NewRequest(&apiv1.SaveRobotConfigurationRequest{RobotId: r.RobotId, Modules: configurationFixture(), Note: "first"}))
	if err != nil {
		t.Fatal(err)
	}
	if first.Msg.Configuration.Revision != 1 {
		t.Fatal("first revision is not 1")
	}
	var wg sync.WaitGroup
	out := make(chan error, 2)
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := configurationFixture()
			c.Telemetry.HistoryWindowMinutes = uint32(30 + i)
			_, err := h.SaveRobotConfiguration(ownerCtx, connect.NewRequest(&apiv1.SaveRobotConfigurationRequest{RobotId: r.RobotId, ExpectedRevision: 1, Modules: c}))
			out <- err
		}()
	}
	wg.Wait()
	close(out)
	successes, conflicts := 0, 0
	for err := range out {
		if err == nil {
			successes++
		} else if connect.CodeOf(err) == connect.CodeAborted {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("CAS: success=%d conflict=%d", successes, conflicts)
	}
	restored, err := h.RestoreRobotConfiguration(ownerCtx, connect.NewRequest(&apiv1.RestoreRobotConfigurationRequest{RobotId: r.RobotId, ExpectedRevision: 2, SourceRevision: 1, Note: "restore"}))
	if err != nil {
		t.Fatal(err)
	}
	if restored.Msg.Configuration.Revision != 3 || restored.Msg.Configuration.RestoredFromRevision != 1 || !proto.Equal(first.Msg.Configuration.Modules, restored.Msg.Configuration.Modules) {
		t.Fatal("restore did not append a matching snapshot")
	}
	history, err := h.ListRobotConfigurationRevisions(ownerCtx, connect.NewRequest(&apiv1.ListRobotConfigurationRevisionsRequest{RobotId: r.RobotId, PageSize: 2}))
	if err != nil {
		t.Fatal(err)
	}
	if len(history.Msg.Configurations) != 2 || history.Msg.NextBeforeRevision != 2 {
		t.Fatal("invalid first history page")
	}
	last, err := h.ListRobotConfigurationRevisions(ownerCtx, connect.NewRequest(&apiv1.ListRobotConfigurationRevisionsRequest{RobotId: r.RobotId, PageSize: 2, BeforeRevision: history.Msg.NextBeforeRevision}))
	if err != nil || len(last.Msg.Configurations) != 1 || last.Msg.Configurations[0].Revision != 1 {
		t.Fatalf("invalid second page: %v", err)
	}
	if !proto.Equal(first.Msg.Configuration, last.Msg.Configurations[0]) {
		t.Fatal("historical snapshot was mutated")
	}
	// Read sharing is independent of edit ownership, and DB revocation wins
	// even when an API process still has an older registry snapshot.
	viewer := &auth.Principal{Subject: "isolated-viewer", Roles: []string{auth.RoleViewer}}
	if _, err = store.grant(ctx, r.RobotId, viewer.Subject, "viewer", apiv1.AccessLevel_ACCESS_LEVEL_VIEW, owner.Subject); err != nil {
		t.Fatal(err)
	}
	if _, err = store.getConfiguration(ctx, viewer, r.RobotId, 0); err != nil {
		t.Fatalf("shared viewer cannot read: %v", err)
	}
	if _, err = store.writeConfiguration(ctx, viewer, r.RobotId, 3, &apiv1.ConfigurationModules{SchemaVersion: 1}, 0, ""); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("viewer edited configuration: %v", err)
	}
	if _, err = store.revokeGrant(ctx, r.RobotId, viewer.Subject); err != nil {
		t.Fatal(err)
	}
	if _, err = store.getConfiguration(ctx, viewer, r.RobotId, 0); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("revoked viewer read history: %v", err)
	}
	// Current capabilities, not the old cached declaration or snapshot, govern restore.
	changed := proto.Clone(r.Capabilities).(*urpv1.CapabilitySet)
	changed.Cameras = nil
	if err = store.saveAnnounce(ctx, r.RobotId, nil, changed, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err = h.RestoreRobotConfiguration(ownerCtx, connect.NewRequest(&apiv1.RestoreRobotConfigurationRequest{RobotId: r.RobotId, ExpectedRevision: 3, SourceRevision: 1})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("restore bypassed current camera contract: %v", err)
	}
	// DB ownership check defeats a deliberately stale owner in the handler cache.
	if _, err = store.setOwner(ctx, r.RobotId, "new-owner", "new-owner", "admin", "test transfer"); err != nil {
		t.Fatal(err)
	}
	if _, err = h.SaveRobotConfiguration(ownerCtx, connect.NewRequest(&apiv1.SaveRobotConfigurationRequest{RobotId: r.RobotId, ExpectedRevision: 3, Modules: &apiv1.ConfigurationModules{SchemaVersion: 1}})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("old owner wrote after transfer: %v", err)
	}
	newOwner := &auth.Principal{Subject: "new-owner", Roles: []string{auth.RoleMember}}
	latest, err := store.getConfiguration(ctx, newOwner, r.RobotId, 0)
	if err != nil || latest.Revision != 3 {
		t.Fatalf("failed writes changed head: %v", err)
	}
	actual, err := store.configurationRobot(ctx, newOwner, r.RobotId, nil, false)
	if err != nil || !proto.Equal(actual.Capabilities, changed) {
		t.Fatalf("configuration write mutated capabilities: %v", err)
	}
}
