-- Mission planning. Owned exclusively by the mission service.
-- PostGIS is installed by the database administrator (deploy/postgres/init);
-- in development the superuser DSN lets this create it on first run.
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'postgis') THEN
        CREATE EXTENSION postgis WITH SCHEMA public;
    END IF;
END $$;

CREATE TABLE missions (
    mission_id      uuid PRIMARY KEY,
    name            text        NOT NULL,
    vehicle_type    smallint    NOT NULL,
    robot_id        text        NOT NULL DEFAULT '',
    -- orgcs.api.v1.MissionPlan (protobuf) of the current draft revision.
    plan            bytea       NOT NULL,
    revision        integer     NOT NULL DEFAULT 1,
    status          smallint    NOT NULL,
    latest_version  integer     NOT NULL DEFAULT 0,
    -- orgcs.api.v1.ValidationResult for the current revision, if run.
    last_validation bytea,
    created_by      text        NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    deleted_at      timestamptz
);
CREATE INDEX missions_robot_idx ON missions (robot_id) WHERE deleted_at IS NULL;
CREATE INDEX missions_updated_idx ON missions (updated_at DESC) WHERE deleted_at IS NULL;

-- Immutable published versions. Never updated or deleted.
CREATE TABLE versions (
    mission_id      uuid        NOT NULL REFERENCES missions (mission_id),
    version         integer     NOT NULL,
    source_revision integer     NOT NULL,
    -- orgcs.urp.v1.Mission (protobuf) exactly as sent to robots.
    mission         bytea       NOT NULL,
    checksum        text        NOT NULL,
    route           public.geometry(LineString, 4326),
    published_by    text        NOT NULL,
    published_at    timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (mission_id, version)
);
CREATE INDEX versions_route_gix ON versions USING gist (route);

CREATE TABLE uploads (
    upload_id    uuid PRIMARY KEY,
    mission_id   uuid        NOT NULL,
    version      integer     NOT NULL,
    robot_id     text        NOT NULL,
    checksum     text        NOT NULL,
    status       smallint    NOT NULL,
    reason       text        NOT NULL DEFAULT '',
    requested_by text        NOT NULL,
    requested_at timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (mission_id, version) REFERENCES versions (mission_id, version)
);
CREATE INDEX uploads_robot_idx ON uploads (robot_id, requested_at DESC);

-- Idempotency for robot events consumed from JetStream (at-least-once).
CREATE TABLE processed_events (
    event_id     text PRIMARY KEY,
    processed_at timestamptz NOT NULL DEFAULT now()
);
