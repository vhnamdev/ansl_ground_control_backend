-- Fleet registry. Owned exclusively by the fleet service.
CREATE TABLE robots (
    robot_id         text PRIMARY KEY CHECK (robot_id ~ '^[a-z0-9][a-z0-9-]{1,62}$'),
    display_name     text        NOT NULL,
    vehicle_type     smallint    NOT NULL CHECK (vehicle_type > 0),
    model            text        NOT NULL DEFAULT '',
    site             text        NOT NULL DEFAULT '',
    access_groups    text[]      NOT NULL DEFAULT '{}',
    tags             text[]      NOT NULL DEFAULT '{}',
    enabled          boolean     NOT NULL DEFAULT true,
    -- Last announced orgcs.urp.v1.RobotIdentity / CapabilitySet (protobuf).
    identity         bytea,
    capabilities     bytea,
    last_seen_at     timestamptz,
    last_announce_at timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX robots_site_idx ON robots (site);
CREATE INDEX robots_access_groups_idx ON robots USING gin (access_groups);
