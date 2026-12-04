-- NULL = speed not measured (e.g. no position fix). Legacy rows keep their stored 0; metadata-only change.
ALTER TABLE state_samples ALTER COLUMN ground_speed_mps DROP NOT NULL;
