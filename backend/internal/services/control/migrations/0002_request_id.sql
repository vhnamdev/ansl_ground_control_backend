-- Idempotent commands (spec §7.4): a client retry with the same request id
-- returns the first command instead of sending it again.
ALTER TABLE commands
    ADD COLUMN request_id   text NOT NULL DEFAULT '' CHECK (request_id ~ '^[A-Za-z0-9-]{0,64}$'),
    ADD COLUMN request_hash text NOT NULL DEFAULT '';
CREATE UNIQUE INDEX commands_operator_request ON commands (operator_id, request_id) WHERE request_id <> '';
