-- Audit trail, robot event log and alerts. Owned by the audit worker.
-- Rows in `entries` and `robot_events` are append-only by design: the code
-- never updates them and only the retention job deletes expired rows.
-- (DB-enforced immutability, e.g. a separate INSERT-only role, is a Stage 14
-- hardening item; see docs/SECURITY.md.)

CREATE TABLE entries (
    entry_id   uuid PRIMARY KEY,
    time       timestamptz NOT NULL,
    actor      text        NOT NULL,
    actor_name text        NOT NULL DEFAULT '',
    action     text        NOT NULL,
    robot_id   text        NOT NULL DEFAULT '',
    resource   text        NOT NULL DEFAULT '',
    outcome    smallint    NOT NULL,
    reason     text        NOT NULL DEFAULT '',
    details    jsonb       NOT NULL DEFAULT '{}',
    service    text        NOT NULL,
    trace_id   text        NOT NULL DEFAULT ''
);
CREATE INDEX entries_time_idx ON entries (time DESC, entry_id DESC);
CREATE INDEX entries_robot_idx ON entries (robot_id, time DESC);
CREATE INDEX entries_action_idx ON entries (action text_pattern_ops);

CREATE TABLE robot_events (
    event_id    text PRIMARY KEY,
    robot_id    text        NOT NULL,
    source_time timestamptz NOT NULL,
    received_at timestamptz NOT NULL DEFAULT now(),
    severity    smallint    NOT NULL,
    category    smallint    NOT NULL,
    code        text        NOT NULL,
    message     text        NOT NULL DEFAULT '',
    -- Full orgcs.urp.v1.RobotEvent (protobuf).
    event       bytea       NOT NULL
);
CREATE INDEX robot_events_robot_idx ON robot_events (robot_id, received_at DESC);

CREATE TABLE alerts (
    alert_id        uuid PRIMARY KEY,
    robot_id        text        NOT NULL,
    code            text        NOT NULL,
    severity        smallint    NOT NULL,
    message         text        NOT NULL,
    state           smallint    NOT NULL,
    source          text        NOT NULL,
    raised_at       timestamptz NOT NULL,
    updated_at      timestamptz NOT NULL,
    cleared_at      timestamptz,
    acknowledged_by text        NOT NULL DEFAULT ''
);
-- At most one open (active or acknowledged) alert per robot and rule.
CREATE UNIQUE INDEX alerts_open_uniq ON alerts (robot_id, code) WHERE state IN (1, 2);
CREATE INDEX alerts_robot_idx ON alerts (robot_id, raised_at DESC);
