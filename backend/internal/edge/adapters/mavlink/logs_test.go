package mavlink

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/ansl/ground-control/backend/internal/edge/adapters/mavlink/fakepx4"
)

func TestVehicleLogDownloadRecoversLostPacket(t *testing.T) {
	want := make([]byte, 90*80+17)
	for i := range want {
		want[i] = byte(i*31 + 7)
	}
	r := newRig(t, Config{}, fakepx4.Options{Logs: map[uint16][]byte{7: want}, DropLogPacketOnce: map[uint32]bool{180: true, 90 * 67: true}})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	logs, err := r.a.ListVehicleLogs(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 1 || logs[0].ID != 7 || logs[0].SizeBytes != uint64(len(want)) {
		t.Fatalf("logs = %+v", logs)
	}
	got := make([]byte, len(want))
	if err := r.a.DownloadVehicleLog(ctx, logs[0], func(offset uint64, data []byte) error { copy(got[offset:], data); return nil }); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("download did not recover the dropped LOG_DATA packets")
	}
}

func TestVehicleLogRefusedAndAbortedWhenArmed(t *testing.T) {
	r := newRig(t, Config{}, fakepx4.Options{Logs: map[uint16][]byte{1: make([]byte, 90*128)}})
	r.px4.SetArmed(true)
	time.Sleep(1100 * time.Millisecond)
	if _, err := r.a.ListVehicleLogs(context.Background(), nil); err == nil {
		t.Fatal("armed list was allowed")
	}
	r.px4.SetArmed(false)
	r.a.Handle(1, componentAutopilot, hb(px4Loiter, false))
	armed := false
	err := r.a.DownloadVehicleLog(context.Background(), adapter.VehicleLog{ID: 1, SizeBytes: 90 * 128}, func(uint64, []byte) error {
		if !armed {
			armed = true
			r.a.Handle(1, componentAutopilot, hb(px4Loiter, true))
		}
		return nil
	})
	if !errors.Is(err, adapter.ErrLogArmed) {
		t.Fatalf("mid-download arm error = %v", err)
	}
}

func TestVehicleLogListStreamsEntriesIncrementally(t *testing.T) {
	logs := map[uint16][]byte{}
	for i := uint16(1); i <= 4; i++ {
		logs[i] = make([]byte, 100)
	}
	r := newRig(t, Config{}, fakepx4.Options{Logs: logs, LogEntryInterval: 300 * time.Millisecond})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	start := time.Now()
	var firstAt time.Duration
	seen := 0
	out, err := r.a.ListVehicleLogs(ctx, func(_ adapter.VehicleLog, total int) {
		if seen == 0 {
			firstAt = time.Since(start)
		}
		if seen++; total != 4 {
			t.Errorf("total = %d", total)
		}
	})
	if err != nil || len(out) != 4 || seen != 4 {
		t.Fatalf("out=%d seen=%d err=%v", len(out), seen, err)
	}
	if whole := time.Since(start); firstAt > whole-600*time.Millisecond {
		t.Fatalf("first entry at %v, whole list at %v: not incremental", firstAt, whole)
	}
}
