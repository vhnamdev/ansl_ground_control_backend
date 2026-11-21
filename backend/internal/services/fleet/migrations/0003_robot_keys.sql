-- NATS identity of each robot (spec §7.2). The fleet service's
-- auth callout admits a connection only for a registered key whose robot is
-- enabled and has an active owner. Only public keys are stored.
CREATE TABLE robot_keys (
    robot_id    text        PRIMARY KEY REFERENCES robots (robot_id) ON DELETE CASCADE,
    public_nkey text        NOT NULL UNIQUE CHECK (public_nkey ~ '^U[A-Z2-7]{55}$'),
    created_by  text        NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);
