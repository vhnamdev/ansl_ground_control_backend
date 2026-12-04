// 1 Hz telemetry history: batched writes into daily partitions, queries.

package telemetry

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/fleetview"
)

// history down-samples live state to the database and serves range queries.
type history struct {
	fleet     fleetview.Reader
	log       *slog.Logger
	db        *pgxpool.Pool
	interval  time.Duration
	retention int // days

	mu          sync.Mutex
	lastWritten map[string]time.Time
	buffer      [][]any
}

var sampleColumns = []string{"robot_id", "time", "latitude_deg", "longitude_deg", "altitude_m",
	"heading_deg", "ground_speed_mps", "battery_percent", "mode", "armed", "position_valid", "battery_availability", "quality", "simulated"}

// offer queues s if at least `interval` elapsed since the last sample of the
// robot. Uses the server receive time so a robot with a skewed clock cannot
// write into the past or future partitions.
func (h *history) offer(robotID string, s *urpv1.RobotState, receivedAt time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if last, ok := h.lastWritten[robotID]; ok && receivedAt.Sub(last) < h.interval {
		return
	}
	h.lastWritten[robotID] = receivedAt
	if len(h.buffer) >= 50000 { // DB down for a long time: shed oldest load
		h.buffer = h.buffer[1:]
	}
	simulated := s.GetQuality() == urpv1.DataQuality_DATA_QUALITY_SIMULATED
	if h.fleet != nil {
		if robot, ok := h.fleet.Get(robotID); ok {
			simulated = simulated || robot.GetIdentity().GetSimulated()
		}
	}
	p := s.GetPosition()
	h.buffer = append(h.buffer, []any{robotID, receivedAt, p.GetLatitudeDeg(), p.GetLongitudeDeg(), p.GetAltitudeM(),
		s.GetHeadingDeg(), s.GroundSpeedMps, s.GetBattery().GetPercent(), s.GetMode().GetMode(),
		s.GetMode().GetArmed(), s.GetPositionValid(), int32(s.GetBattery().GetAvailability()), int32(s.GetQuality()), simulated})
}

func (h *history) flush(ctx context.Context) {
	h.mu.Lock()
	rows := h.buffer
	h.buffer = nil
	h.mu.Unlock()
	if len(rows) == 0 {
		return
	}
	_, err := h.db.CopyFrom(ctx, pgx.Identifier{"telemetry", "state_samples"}, sampleColumns, pgx.CopyFromRows(rows))
	if err != nil {
		h.log.Error("history flush failed; samples dropped", "rows", len(rows), "err", err)
	}
}

func (h *history) run(ctx context.Context) {
	flushT := time.NewTicker(time.Second)
	maintT := time.NewTicker(time.Hour)
	defer flushT.Stop()
	defer maintT.Stop()
	for {
		select {
		case <-ctx.Done():
			h.flush(context.Background())
			return
		case <-flushT.C:
			h.flush(ctx)
		case <-maintT.C:
			if err := h.maintainPartitions(ctx, time.Now()); err != nil {
				h.log.Error("partition maintenance failed", "err", err)
			}
		}
	}
}

func partitionName(day time.Time) string { return "state_samples_" + day.UTC().Format("20060102") }

// maintainPartitions creates partitions for yesterday..+2 days and drops
// those older than the retention window.
func (h *history) maintainPartitions(ctx context.Context, now time.Time) error {
	today := now.UTC().Truncate(24 * time.Hour)
	for d := -1; d <= 2; d++ {
		day := today.AddDate(0, 0, d)
		q := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS telemetry.%s PARTITION OF telemetry.state_samples FOR VALUES FROM ('%s') TO ('%s')`,
			partitionName(day), day.Format(time.RFC3339), day.AddDate(0, 0, 1).Format(time.RFC3339))
		if _, err := h.db.Exec(ctx, q); err != nil {
			return fmt.Errorf("create partition %s: %w", partitionName(day), err)
		}
	}
	rows, err := h.db.Query(ctx, `SELECT c.relname FROM pg_inherits i
		JOIN pg_class c ON c.oid = i.inhrelid
		JOIN pg_class p ON p.oid = i.inhparent
		JOIN pg_namespace n ON n.oid = p.relnamespace
		WHERE n.nspname = 'telemetry' AND p.relname = 'state_samples'`)
	if err != nil {
		return err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	cutoff := today.AddDate(0, 0, -h.retention)
	for _, name := range names {
		day, err := time.Parse("20060102", strings.TrimPrefix(name, "state_samples_"))
		if err != nil || !day.Before(cutoff) {
			continue
		}
		if _, err := h.db.Exec(ctx, `DROP TABLE IF EXISTS telemetry.`+pgx.Identifier{name}.Sanitize()); err != nil {
			return err
		}
		h.log.Info("dropped expired telemetry partition", "partition", name)
	}
	return nil
}

// query returns samples in [start, end], evenly down-sampled to maxPoints.
func (h *history) query(ctx context.Context, robotID string, start, end time.Time, maxPoints int) ([]*apiv1.HistorySample, bool, error) {
	rows, err := h.db.Query(ctx, `
		WITH s AS (
			SELECT *, row_number() OVER (ORDER BY time) AS rn, count(*) OVER () AS total
			FROM telemetry.state_samples
			WHERE robot_id = $1 AND time >= $2 AND time <= $3
		)
		SELECT time, latitude_deg, longitude_deg, altitude_m, heading_deg, ground_speed_mps,
		       battery_percent, mode, armed, position_valid, battery_availability, quality, simulated, total
		FROM s
		WHERE (rn - 1) % GREATEST(1, CEIL(total::float8 / $4)::int) = 0
		ORDER BY time`, robotID, start, end, maxPoints)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var (
		out   []*apiv1.HistorySample
		total int64
	)
	for rows.Next() {
		var (
			t time.Time
			s apiv1.HistorySample
		)
		if err := rows.Scan(&t, &s.LatitudeDeg, &s.LongitudeDeg, &s.AltitudeM, &s.HeadingDeg, &s.GroundSpeedMps,
			&s.BatteryPercent, &s.Mode, &s.Armed, &s.PositionValid, &s.BatteryAvailability, &s.Quality, &s.Simulated, &total); err != nil {
			return nil, false, err
		}
		s.Time = timestamppb.New(t)
		out = append(out, &s)
	}
	return out, total > int64(len(out)), rows.Err()
}
