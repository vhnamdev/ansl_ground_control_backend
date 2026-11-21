// Package database opens PostgreSQL pools and applies per-service schema
// migrations.
//
// Ownership rule (ADR-002): every service owns exactly one schema and is the
// only writer to it. Migrations live next to the service code and are
// embedded into the binary.
package database

import (
	"context"
	"fmt"
	"hash/fnv"
	"io/fs"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Connect opens a pool and waits (with backoff) until the database answers or
// ctx is done. Containers routinely start before PostgreSQL is ready.
func Connect(ctx context.Context, log *slog.Logger, dsn string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	cfg.MaxConnLifetime = time.Hour
	cfg.HealthCheckPeriod = 30 * time.Second
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	backoff := 250 * time.Millisecond
	for {
		pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		err = pool.Ping(pingCtx)
		cancel()
		if err == nil {
			return pool, nil
		}
		log.Warn("database not ready, retrying", "err", err, "in", backoff)
		select {
		case <-ctx.Done():
			pool.Close()
			return nil, fmt.Errorf("database unreachable: %w", err)
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 5*time.Second)
	}
}

var (
	schemaRe    = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
	migrationRe = regexp.MustCompile(`^(\d{4})_[a-z0-9_]+\.sql$`)
)

// Migrate applies every *.sql file in migrations (sorted by numeric prefix)
// that is not yet recorded in <schema>.schema_migrations. Each file runs in
// its own transaction. A per-schema advisory lock makes concurrent replicas
// safe.
func Migrate(ctx context.Context, log *slog.Logger, pool *pgxpool.Pool, schema string, migrations fs.FS) error {
	if !schemaRe.MatchString(schema) {
		return fmt.Errorf("invalid schema name %q", schema)
	}
	entries, err := fs.ReadDir(migrations, ".")
	if err != nil {
		return fmt.Errorf("read migrations: %w", err)
	}
	var files []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if !migrationRe.MatchString(e.Name()) {
			return fmt.Errorf("migration %q must match NNNN_name.sql", e.Name())
		}
		files = append(files, e.Name())
	}
	slices.Sort(files)

	conn, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	lockID := advisoryLockID(schema)
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, lockID); err != nil {
		return fmt.Errorf("acquire migration lock: %w", err)
	}
	defer func() { _, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, lockID) }()

	ident := pgx.Identifier{schema}.Sanitize()
	// In deployment the schema is pre-created and owned by the service role
	// (deploy/postgres/init), which has no CREATE privilege on the database.
	var exists bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $1)`, schema).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		if _, err := conn.Exec(ctx, `CREATE SCHEMA `+ident); err != nil {
			return fmt.Errorf("create schema: %w", err)
		}
	}
	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS `+ident+`.schema_migrations (
		version    text PRIMARY KEY,
		applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	// Objects must belong to the schema owner (the service role) whoever runs
	// the migration: a superuser (tests, ops) would otherwise create tables
	// the service cannot read.
	var owner string
	if err := conn.QueryRow(ctx, `SELECT pg_get_userbyid(nspowner) FROM pg_namespace WHERE nspname = $1`, schema).Scan(&owner); err != nil {
		return err
	}
	var current string
	var super bool
	if err := conn.QueryRow(ctx, `SELECT current_user, rolsuper FROM pg_roles WHERE rolname = current_user`).Scan(&current, &super); err != nil {
		return err
	}
	asOwner := ""
	if owner != current && super {
		asOwner = `SET LOCAL ROLE ` + pgx.Identifier{owner}.Sanitize()
		if err := repairOwnership(ctx, conn, schema, owner); err != nil {
			return fmt.Errorf("repair ownership: %w", err)
		}
	}

	rows, err := conn.Query(ctx, `SELECT version FROM `+ident+`.schema_migrations`)
	if err != nil {
		return err
	}
	applied, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}

	for _, f := range files {
		version := strings.TrimSuffix(f, ".sql")
		if slices.Contains(applied, version) {
			continue
		}
		body, err := fs.ReadFile(migrations, f)
		if err != nil {
			return err
		}
		tx, err := conn.Begin(ctx)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SET LOCAL search_path TO `+ident+`, public`); err != nil {
			_ = tx.Rollback(ctx)
			return err
		}
		if asOwner != "" {
			if _, err := tx.Exec(ctx, asOwner); err != nil {
				_ = tx.Rollback(ctx)
				return err
			}
		}
		if _, err := tx.Exec(ctx, string(body)); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("migration %s.%s: %w", schema, f, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO `+ident+`.schema_migrations(version) VALUES ($1)`, version); err != nil {
			_ = tx.Rollback(ctx)
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
		log.Info("applied migration", "schema", schema, "version", version)
	}
	return nil
}

// repairOwnership gives tables and sequences in schema that belong to another
// role back to the schema owner (needs a superuser connection).
func repairOwnership(ctx context.Context, conn *pgxpool.Conn, schema, owner string) error {
	rows, err := conn.Query(ctx, `SELECT c.relname, c.relkind FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = $1 AND c.relkind IN ('r','p','S','v','m') AND pg_get_userbyid(c.relowner) <> $2`, schema, owner)
	if err != nil {
		return err
	}
	type obj struct{ name, kind string }
	var objs []obj
	for rows.Next() {
		var o obj
		if err := rows.Scan(&o.name, &o.kind); err != nil {
			rows.Close()
			return err
		}
		objs = append(objs, o)
	}
	rows.Close()
	for _, o := range objs {
		kind := map[string]string{"r": "TABLE", "p": "TABLE", "S": "SEQUENCE", "v": "VIEW", "m": "MATERIALIZED VIEW"}[o.kind]
		if _, err := conn.Exec(ctx, `ALTER `+kind+` `+pgx.Identifier{schema, o.name}.Sanitize()+` OWNER TO `+pgx.Identifier{owner}.Sanitize()); err != nil {
			return err
		}
	}
	return nil
}

func advisoryLockID(schema string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte("orgcs-migrate:" + schema))
	return int64(h.Sum64() & 0x7fffffffffffffff)
}

// ReadinessCheck returns a probe for server.AddReadinessCheck.
func ReadinessCheck(pool *pgxpool.Pool) func(context.Context) error {
	return func(ctx context.Context) error { return pool.Ping(ctx) }
}
