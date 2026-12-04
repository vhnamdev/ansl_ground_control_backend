-- Preserve missing/simulated readings. Legacy rows deliberately remain UNSPECIFIED.
ALTER TABLE state_samples
    ADD COLUMN battery_availability integer NOT NULL DEFAULT 0,
    ADD COLUMN quality integer NOT NULL DEFAULT 0,
    ADD COLUMN simulated boolean NOT NULL DEFAULT false;
