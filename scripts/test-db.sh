#!/usr/bin/env bash
# Recreates the isolated database used by `make test-integration`, so
# tests never write into the development database (owners seeded with dev
# subjects, leftover robots). Prints its URL for the test run.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
COMPOSE=(docker compose -f "$ROOT/deploy/compose/docker-compose.yml" --env-file "$ROOT/.env")
set -a
# shellcheck disable=SC1091
source "$ROOT/.env"
set +a
DB="${ORGCS_TEST_DB:-orgcs_test}"
[[ "$DB" =~ ^[a-z_][a-z0-9_]*$ ]] || { echo "bad db name $DB" >&2; exit 1; }
psql_() { "${COMPOSE[@]}" exec -T postgres psql -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" "$@"; }
[[ "$DB" != "${POSTGRES_DB:-}" ]] || { echo "refusing to recreate the development database $DB" >&2; exit 1; }
# Fresh every run: tests change ownership of the seed robots, and the seed
# never overrides an existing owner.
psql_ -d postgres -c "DROP DATABASE IF EXISTS $DB WITH (FORCE)" >/dev/null
psql_ -d postgres -c "CREATE DATABASE $DB" >/dev/null
psql_ -d "$DB" -c "CREATE EXTENSION IF NOT EXISTS postgis" >/dev/null 2>&1
echo "postgres://$POSTGRES_USER:$POSTGRES_PASSWORD@localhost:5432/$DB?sslmode=disable"
