package agent

// probeWindow tracks the outcome of the last N link probes.
type probeWindow struct {
	ok   [60]bool
	n    int // probes recorded so far, capped at len(ok)
	next int
}

// record adds one probe outcome and returns the loss percentage over the window.
// It reports ok=false until enough probes exist for the figure to mean anything.
func (w *probeWindow) record(success bool) (float64, bool) {
	w.ok[w.next] = success
	w.next = (w.next + 1) % len(w.ok)
	if w.n < len(w.ok) {
		w.n++
	}
	if w.n < 5 {
		return 0, false
	}
	failed := 0
	for i := 0; i < w.n; i++ {
		if !w.ok[i] {
			failed++
		}
	}
	return 100 * float64(failed) / float64(w.n), true
}
