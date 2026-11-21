-- Ownership and per-robot access (spec §7.2). Replaces access_groups.

CREATE TABLE robot_owners (
    robot_id       text        NOT NULL REFERENCES robots (robot_id) ON DELETE CASCADE,
    owner_subject  text        NOT NULL,
    owner_username text        NOT NULL,
    assigned_by    text        NOT NULL,
    assigned_at    timestamptz NOT NULL DEFAULT now(),
    revoked_at     timestamptz,
    revoke_reason  text        NOT NULL DEFAULT ''
);
-- Exactly one active owner per robot.
CREATE UNIQUE INDEX robot_owners_one_active ON robot_owners (robot_id) WHERE revoked_at IS NULL;
CREATE INDEX robot_owners_subject_idx ON robot_owners (owner_subject) WHERE revoked_at IS NULL;

CREATE TABLE robot_grants (
    robot_id   text        NOT NULL REFERENCES robots (robot_id) ON DELETE CASCADE,
    subject    text        NOT NULL,
    username   text        NOT NULL,
    level      smallint    NOT NULL CHECK (level IN (1, 2)), -- 1 view, 2 drive
    granted_by text        NOT NULL,
    granted_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (robot_id, subject)
);
CREATE INDEX robot_grants_subject_idx ON robot_grants (subject);
