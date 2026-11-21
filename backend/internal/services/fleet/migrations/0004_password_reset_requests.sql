-- "Forgot password" requests waiting for an admin (spec §7.5, 2026-11-21).
-- Owned by the users module, kept in the fleet schema because both run as
-- the fleet service role. No password is ever stored here.
CREATE TABLE password_reset_requests (
    request_id   uuid        PRIMARY KEY,
    username     text        NOT NULL,
    subject      text        NOT NULL,
    email        text        NOT NULL,
    status       smallint    NOT NULL DEFAULT 1 CHECK (status IN (1, 2, 3)), -- pending, approved, rejected
    requested_at timestamptz NOT NULL DEFAULT now(),
    requester_ip text        NOT NULL DEFAULT '',
    decided_by   text        NOT NULL DEFAULT '',
    decided_at   timestamptz,
    reason       text        NOT NULL DEFAULT ''
);
-- One open request per account: repeated clicks do not pile up.
CREATE UNIQUE INDEX password_reset_one_pending ON password_reset_requests (subject) WHERE status = 1;
CREATE INDEX password_reset_requested_idx ON password_reset_requests (requested_at DESC);
