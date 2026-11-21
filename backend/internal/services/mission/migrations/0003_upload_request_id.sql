-- Idempotent uploads (spec §7.4): a retry with the same request id returns
-- the first upload instead of sending the mission again.
ALTER TABLE uploads
    ADD COLUMN request_id text NOT NULL DEFAULT '' CHECK (request_id ~ '^[A-Za-z0-9-]{0,64}$');
CREATE UNIQUE INDEX uploads_requested_by_request ON uploads (requested_by, request_id) WHERE request_id <> '';
