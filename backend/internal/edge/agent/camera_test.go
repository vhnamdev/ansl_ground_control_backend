package agent

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Stopping a camera publisher must stop the whole pipeline (e.g. the
// gst-launch feeding orgcs-camera), or the orphan keeps /dev/video0 busy and
// the next start fails.
func TestPublisherStopKillsWholePipeline(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- runPublisher(ctx, `sleep 60 & echo $! > "$PIDFILE"; sleep 60 | cat`, []string{"PIDFILE=" + pidFile})
	}()
	var pid int
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end) && pid == 0; time.Sleep(20 * time.Millisecond) {
		b, _ := os.ReadFile(pidFile)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	if pid == 0 {
		t.Fatal("pipeline did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("runPublisher did not return after cancel")
	}
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if syscall.Kill(pid, 0) != nil {
			return
		}
	}
	t.Fatalf("child %d still running after the publisher was stopped", pid)
}
