#!/usr/bin/env bash
# Read-only monitoring role for postgres-exporter (deploy/observability).
# Idempotent: runs on first volume creation, and `make obs` runs it again so
# existing databases get the role too.
set -euo pipefail
: "${ORGCS_DB_MONITOR_PASSWORD:?ORGCS_DB_MONITOR_PASSWORD is not set}"

psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" \
  -v pw="$ORGCS_DB_MONITOR_PASSWORD" <<-'SQL'
  SELECT format('CREATE ROLE orgcs_monitor LOGIN PASSWORD %L', :'pw')
    WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'orgcs_monitor') \gexec
  SELECT format('ALTER ROLE orgcs_monitor LOGIN PASSWORD %L', :'pw') \gexec
  -- pg_monitor: read statistics views only, no table data.
  GRANT pg_monitor TO orgcs_monitor;
SQL
