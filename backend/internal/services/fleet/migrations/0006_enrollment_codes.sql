-- Short-lived robot enrollment codes. Only SHA-256 hashes are persisted.
CREATE TABLE enrollment_codes (
    code_id     text        PRIMARY KEY,
    robot_id   text        NOT NULL REFERENCES robots (robot_id) ON DELETE CASCADE,
    code_hash  bytea       NOT NULL UNIQUE CHECK (octet_length(code_hash) = 32),
    expires_at timestamptz NOT NULL,
    consumed_at timestamptz,
    created_by text        NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX enrollment_codes_active_idx
    ON enrollment_codes (robot_id, expires_at) WHERE consumed_at IS NULL;
