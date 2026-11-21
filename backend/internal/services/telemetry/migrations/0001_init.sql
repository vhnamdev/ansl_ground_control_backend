-- Down-sampled state history (default 1 Hz per robot). Partitioned by day so
-- retention is a cheap DROP TABLE; partitions are managed by the service.
CREATE TABLE state_samples (
    robot_id         text             NOT NULL,
    time             timestamptz      NOT NULL,
    latitude_deg     double precision NOT NULL,
    longitude_deg    double precision NOT NULL,
    altitude_m       double precision NOT NULL,
    heading_deg      double precision NOT NULL,
    ground_speed_mps double precision NOT NULL,
    battery_percent  double precision NOT NULL,
    mode             text             NOT NULL DEFAULT '',
    armed            boolean          NOT NULL DEFAULT false,
    position_valid   boolean          NOT NULL DEFAULT false
) PARTITION BY RANGE (time);

CREATE INDEX state_samples_robot_time_idx ON state_samples (robot_id, time);
