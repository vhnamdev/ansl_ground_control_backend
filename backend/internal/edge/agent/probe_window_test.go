package agent

import "testing"

func TestProbeWindow(t *testing.T) {
	var w probeWindow
	for i := 0; i < 4; i++ {
		if _, ok := w.record(true); ok {
			t.Fatal("loss reported before 5 probes")
		}
	}
	if loss, ok := w.record(false); !ok || loss != 20 {
		t.Fatalf("5 probes, 1 failed: got %v %v", loss, ok)
	}
	for i := 0; i < 100; i++ {
		w.record(true)
	}
	if loss, _ := w.record(true); loss != 0 {
		t.Fatalf("old failure should have left the window, got %v", loss)
	}
}
