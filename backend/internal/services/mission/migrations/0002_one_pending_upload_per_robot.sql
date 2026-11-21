-- One upload in flight per robot (stress test 2026-11-20: 20 concurrent
-- uploads to one robot deadlocked on the supersede update and left the
-- server's "live" upload different from the mission the robot stored).
-- The partial unique index makes the rule hold across service replicas.

-- Uploads left PENDING by a crash can never complete: close them first.
UPDATE uploads SET status = 4, reason = 'closed by migration: left pending', updated_at = now()
 WHERE status = 1;  -- 1 = PENDING, 4 = TIMEOUT

CREATE UNIQUE INDEX uploads_one_pending_per_robot ON uploads (robot_id) WHERE status = 1;
