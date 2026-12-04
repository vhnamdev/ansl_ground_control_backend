-- Desired configuration only. Immutable snapshots are never sent to an edge.
CREATE TABLE robot_configuration_revisions (
    robot_id text NOT NULL REFERENCES robots(robot_id) ON DELETE CASCADE,
    revision bigint NOT NULL CHECK (revision > 0),
    modules jsonb NOT NULL CHECK (jsonb_typeof(modules) = 'object'),
    created_at timestamptz NOT NULL DEFAULT now(),
    created_by text NOT NULL,
    note text NOT NULL DEFAULT '',
    restored_from_revision bigint NOT NULL DEFAULT 0 CHECK (restored_from_revision >= 0),
    PRIMARY KEY (robot_id, revision)
);
