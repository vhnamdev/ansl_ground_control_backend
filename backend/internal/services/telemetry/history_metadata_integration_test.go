//go:build integration

package telemetry

import (
	"context"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/platform/database"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// Opt-in, metadata-only integration against a disposable database, never NATS/robots.
func TestHistoryMetadataMigrationAndRoundTrip(t *testing.T) {
	dsn := os.Getenv("ORGCS_TEST_HISTORY_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires an isolated ORGCS_TEST_HISTORY_DATABASE_URL")
	}
	if !strings.Contains(dsn, "/ansl_history_audit") {
		t.Fatal("refusing a non-audit database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	initial, err := fs.ReadFile(migrationsFS, "migrations/0001_init.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err = database.Migrate(ctx, log, pool, "telemetry", fstest.MapFS{"0001_init.sql": &fstest.MapFile{Data: initial}}); err != nil {
		t.Fatal(err)
	}
	h := &history{db: pool, log: log, interval: time.Second, lastWritten: map[string]time.Time{}}
	now := time.Now().UTC().Truncate(time.Second)
	if err = h.maintainPartitions(ctx, now); err != nil {
		t.Fatal(err)
	}
	// Existing partition + row must survive the forward migration with unknown metadata.
	_, err = pool.Exec(ctx, `INSERT INTO telemetry.state_samples(robot_id,time,latitude_deg,longitude_deg,altitude_m,heading_deg,ground_speed_mps,battery_percent) VALUES ('legacy',$1,0,0,0,0,0,50)`, now)
	if err != nil {
		t.Fatal(err)
	}
	all, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	if err = database.Migrate(ctx, log, pool, "telemetry", all); err != nil {
		t.Fatal(err)
	}
	if err = database.Migrate(ctx, log, pool, "telemetry", all); err != nil {
		t.Fatal("migration is not idempotent:", err)
	}
	h.offer("unknown", &urpv1.RobotState{}, now)
	h.offer("measured-zero", &urpv1.RobotState{Quality: urpv1.DataQuality_DATA_QUALITY_MEASURED, Battery: &urpv1.BatteryState{Availability: urpv1.Availability_AVAILABILITY_AVAILABLE, Percent: 0}, GroundSpeedMps: proto.Float64(0)}, now)
	h.offer("simulated", &urpv1.RobotState{Quality: urpv1.DataQuality_DATA_QUALITY_SIMULATED}, now)
	h.flush(ctx)
	read := func(id string) *HistoryResult {
		t.Helper()
		samples, _, err := h.query(ctx, id, now.Add(-time.Second), now.Add(time.Second), 100)
		if err != nil {
			t.Fatal(err)
		}
		if len(samples) != 1 {
			t.Fatalf("%s round trip got %d samples", id, len(samples))
		}
		return &HistoryResult{availability: samples[0].BatteryAvailability, quality: samples[0].Quality, simulated: samples[0].Simulated, percent: samples[0].BatteryPercent, speed: samples[0].GroundSpeedMps}
	}
	legacy := read("legacy")
	if legacy.availability != 0 || legacy.quality != 0 || legacy.percent != 50 {
		t.Fatalf("legacy metadata fabricated: %+v", legacy)
	}
	unknown := read("unknown")
	if unknown.availability != 0 || unknown.speed != nil {
		t.Fatal("missing battery/speed became measured zero")
	}
	zero := read("measured-zero")
	if zero.availability != urpv1.Availability_AVAILABILITY_AVAILABLE || zero.percent != 0 || zero.quality != urpv1.DataQuality_DATA_QUALITY_MEASURED || zero.speed == nil || *zero.speed != 0 {
		t.Fatalf("measured zero lost: %+v", zero)
	}
	simulated := read("simulated")
	if !simulated.simulated || simulated.quality != urpv1.DataQuality_DATA_QUALITY_SIMULATED {
		t.Fatalf("SIM provenance lost: %+v", simulated)
	}
}

type HistoryResult struct {
	availability urpv1.Availability
	quality      urpv1.DataQuality
	simulated    bool
	percent      float64
	speed        *float64
}
