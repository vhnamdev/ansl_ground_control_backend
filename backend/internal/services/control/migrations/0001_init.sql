-- Control authority. Owned exclusively by the control service.

-- At most one row per robot: the PRIMARY KEY is the single-controller
-- invariant. A row with expires_at <= now() is dead and is swept.
CREATE TABLE active_leases (
    robot_id      text PRIMARY KEY,
    lease_id      uuid        NOT NULL UNIQUE,
    operator_id   text        NOT NULL,
    operator_name text        NOT NULL,
    acquired_at   timestamptz NOT NULL,
    expires_at    timestamptz NOT NULL,
    -- Last command sequence issued under this lease (strictly increasing).
    sequence      bigint      NOT NULL DEFAULT 0
);

CREATE TABLE lease_history (
    lease_id      uuid PRIMARY KEY,
    robot_id      text        NOT NULL,
    operator_id   text        NOT NULL,
    operator_name text        NOT NULL,
    acquired_at   timestamptz NOT NULL,
    ended_at      timestamptz NOT NULL DEFAULT now(),
    -- released | expired | revoked | superseded
    end_reason    text        NOT NULL,
    ended_by      text        NOT NULL DEFAULT ''
);
CREATE INDEX lease_history_robot_idx ON lease_history (robot_id, ended_at DESC);

-- Discrete command lifecycle (velocity setpoints are not stored one by one;
-- see docs/SAFETY_BOUNDARY.md §Audit).
CREATE TABLE commands (
    command_id    uuid PRIMARY KEY,
    robot_id      text        NOT NULL,
    lease_id      text        NOT NULL DEFAULT '',
    operator_id   text        NOT NULL,
    kind          smallint    NOT NULL,
    status        smallint    NOT NULL,
    reject_reason smallint    NOT NULL DEFAULT 0,
    message       text        NOT NULL DEFAULT '',
    payload       jsonb       NOT NULL DEFAULT '{}',
    issued_at     timestamptz NOT NULL,
    expires_at    timestamptz NOT NULL,
    completed_at  timestamptz
);
CREATE INDEX commands_robot_idx ON commands (robot_id, issued_at DESC);
