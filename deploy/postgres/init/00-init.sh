#!/usr/bin/env bash
# Runs once when the PostgreSQL volume is first created.
# One login role per service, each owning exactly one schema (ADR-002).
# Passwords come from the container environment (see .env.example).
set -euo pipefail

psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" <<-SQL
  CREATE EXTENSION IF NOT EXISTS postgis;

  CREATE ROLE fleet_svc     LOGIN PASSWORD '${ORGCS_DB_FLEET_PASSWORD}';
  CREATE ROLE telemetry_svc LOGIN PASSWORD '${ORGCS_DB_TELEMETRY_PASSWORD}';
  CREATE ROLE mission_svc   LOGIN PASSWORD '${ORGCS_DB_MISSION_PASSWORD}';
  CREATE ROLE control_svc   LOGIN PASSWORD '${ORGCS_DB_CONTROL_PASSWORD}';
  CREATE ROLE audit_svc     LOGIN PASSWORD '${ORGCS_DB_AUDIT_PASSWORD}';

  CREATE SCHEMA fleet     AUTHORIZATION fleet_svc;
  CREATE SCHEMA telemetry AUTHORIZATION telemetry_svc;
  CREATE SCHEMA mission   AUTHORIZATION mission_svc;
  CREATE SCHEMA control   AUTHORIZATION control_svc;
  CREATE SCHEMA audit     AUTHORIZATION audit_svc;

  -- No service may touch another service's schema.
  REVOKE ALL ON SCHEMA public FROM PUBLIC;
  GRANT USAGE ON SCHEMA public TO mission_svc;   -- PostGIS types/functions
  GRANT CONNECT ON DATABASE "$POSTGRES_DB" TO fleet_svc, telemetry_svc, mission_svc, control_svc, audit_svc;
SQL
