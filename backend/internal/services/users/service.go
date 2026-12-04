// Wiring of the users service: Keycloak admin client, database and handler.

package users

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/ansl/ground-control/backend/gen/orgcs/api/v1/apiv1connect"
	"github.com/ansl/ground-control/backend/internal/app"
	"github.com/ansl/ground-control/backend/internal/platform/auditlog"
	"github.com/ansl/ground-control/backend/internal/platform/database"
	"github.com/ansl/ground-control/backend/internal/platform/keycloak"
)

const serviceName = "users"

// The users module is co-deployed with Fleet and already owns password-reset
// state in this schema. Keeping the same role/schema preserves upgrades for
// existing least-privilege installations.
const schema = "fleet"

//go:embed migrations/*.sql
var migrationsFS embed.FS

// SubjectUserDeleted is the NATS request the fleet service answers with the
// ownership cascade for a deleted account (payload: the subject).
const SubjectUserDeleted = "fleet.user.deleted"

// Module registers the user-management service.
var Module = app.Module{Name: serviceName, Register: Register}

// Register implements app.Module.
func Register(ctx context.Context, d *app.Deps) error {
	kc := d.Cfg.Keycloak
	if kc.ClientSecret == "" {
		d.Log.Warn("ORGCS_KEYCLOAK_ADMIN_CLIENT_SECRET not set: user management will fail with UNAVAILABLE")
	}
	// Reset requests live in fleet.password_reset_requests (fleet migration
	// 0004): register the fleet module first (it does in every deployment).
	pool, err := database.Connect(ctx, d.Log, d.Cfg.Database.URLFor(serviceName))
	if err != nil {
		return err
	}
	sub, _ := fs.Sub(migrationsFS, "migrations")
	if err := database.Migrate(ctx, d.Log, pool, schema, sub); err != nil {
		return err
	}
	d.Server.AddReadinessCheck("users-db", database.ReadinessCheck(pool))
	h := &handler{
		dir:         keycloak.NewAdmin(kc.AdminURL, kc.Realm, kc.ClientID, kc.ClientSecret, nil),
		audit:       auditlog.NewPublisher(d.JS, serviceName, d.Log),
		log:         d.Log.With("component", serviceName),
		resets:      &resetStore{db: pool},
		preferences: &preferenceStore{db: pool},
		onDeleted: func(ctx context.Context, subject string) error {
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			reply, err := d.NC.RequestWithContext(rctx, SubjectUserDeleted, []byte(subject))
			if err != nil {
				return fmt.Errorf("fleet cascade: %w", err)
			}
			if strings.HasPrefix(string(reply.Data), "error") {
				return fmt.Errorf("fleet cascade: %s", reply.Data)
			}
			return nil
		},
	}
	d.Server.Handle(apiv1connect.NewUserServiceHandler(h, d.HandlerOptions()))
	return nil
}
