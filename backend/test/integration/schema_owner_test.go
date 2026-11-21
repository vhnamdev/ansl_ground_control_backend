//go:build integration

package integration

import (
	"context"
	"testing"
)

// TestTablesOwnedBySchemaOwner: whoever runs a migration (the service role in
// deployment, the superuser in these tests), every object must belong to the
// role that owns the schema, or the service cannot read its own tables.
// Regression: fleet 0002 applied by the test superuser left robot_owners
// unreadable for fleet_svc (2026-11-20).
func TestTablesOwnedBySchemaOwner(t *testing.T) {
	e := setup(t)
	rows, err := e.db.Query(context.Background(), `
		SELECT t.schemaname, t.tablename, t.tableowner, pg_get_userbyid(n.nspowner)
		FROM pg_tables t JOIN pg_namespace n ON n.nspname = t.schemaname
		WHERE t.schemaname IN ('fleet','telemetry','mission','control','audit')
		  AND t.tableowner <> pg_get_userbyid(n.nspowner)`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var schema, table, owner, want string
		_ = rows.Scan(&schema, &table, &owner, &want)
		t.Errorf("%s.%s is owned by %s, want %s", schema, table, owner, want)
	}
}
