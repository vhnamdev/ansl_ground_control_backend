package agent

import (
	"context"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"testing"
	"time"
)

func TestNavigationDecision(t *testing.T) {
	start := time.Unix(1800000000, 0)
	zero := time.Time{}
	for _, tc := range []struct {
		name, current, want  string
		elapsed              time.Duration
		gps, slam, attempt   time.Time
		armed, ready, noSLAM bool
	}{
		{"GPS dwell", "slam", "slam", 9 * time.Second, start, start, zero, false, true, false},
		{"GPS preferred", "slam", "gps", 10 * time.Second, start, start, zero, false, true, false},
		{"SLAM fallback", "gps", "slam", 10 * time.Second, zero, start, zero, false, true, false},
		{"neither qualified", "gps", "gps", 20 * time.Second, zero, zero, zero, false, true, false},
		{"unknown needs switch", "unknown", "slam", 10 * time.Second, zero, start, zero, false, true, false},
		{"armed GPS", "slam", "slam", 70 * time.Second, start, start, zero, true, true, false},
		{"armed SLAM", "gps", "gps", 70 * time.Second, zero, start, zero, true, true, false},
		{"armed unknown", "unknown", "unknown", 70 * time.Second, start, start, zero, true, true, false},
		{"cooldown", "gps", "gps", 59 * time.Second, zero, start, start, false, true, false},
		{"cooldown boundary", "gps", "slam", 60 * time.Second, zero, start, start, false, true, false},
		{"SLAM not allowed", "gps", "gps", 20 * time.Second, zero, start, zero, false, true, true},
		{"disconnected", "slam", "slam", 70 * time.Second, start, start, zero, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := navigationDecision(start.Add(tc.elapsed), tc.current, tc.gps, tc.slam, tc.attempt, tc.armed, tc.ready, !tc.noSLAM); got != tc.want {
				t.Fatalf("got %s want %s", got, tc.want)
			}
		})
	}
}

func TestSLAMGoodContinuity(t *testing.T) {
	var ev evTracker
	start := time.Unix(1800000000, 0)
	s, err := parseEVDatagram(evDatagram(nil))
	if err != nil {
		t.Fatal(err)
	}
	ev.accept(s, start)
	ev.accept(s, start.Add(500*time.Millisecond))
	if got := ev.healthySince(start.Add(time.Second)); got != start {
		t.Fatalf("fresh boundary: %v", got)
	}
	if !ev.healthySince(start.Add(time.Second + time.Nanosecond)).IsZero() {
		t.Fatal("stale stream qualified")
	}
	ev.accept(s, start.Add(time.Second+time.Nanosecond))
	if got := ev.healthySince(start.Add(time.Second + time.Nanosecond)); got == start {
		t.Fatal("gap did not reset dwell")
	}
	s.Quality = 0
	ev.accept(s, start.Add(1100*time.Millisecond))
	if !ev.healthySince(start.Add(1100 * time.Millisecond)).IsZero() {
		t.Fatal("quality zero qualified")
	}
}

type navAdapterForEV struct {
	adapter.Adapter
	state adapter.NavigationState
}

func (n *navAdapterForEV) NavigationState() adapter.NavigationState                     { return n.state }
func (n *navAdapterForEV) ApplyNavigationProfile(context.Context, string, string) error { return nil }

func TestAgentEVNavigationGating(t *testing.T) {
	n := &navAdapterForEV{state: adapter.NavigationState{Profile: "gps", Ready: true}}
	a := &Agent{cfg: Config{NavAuto: true, EVMode: EVModeSend}, adapter: n}
	f := &fakeFwd{}
	a.handleEV(evDatagram(nil), f, time.Now())
	if f.n != 0 || !a.frame.last.IsZero() {
		t.Fatal("GPS forwarded EV or transformed its frame")
	}
	if a.ev.healthySince(time.Now()).IsZero() {
		t.Fatal("GPS must still track SLAM quality")
	}
	n.state.Profile = "slam"
	a.handleEV(evDatagram(nil), f, time.Now())
	if f.n != 1 {
		t.Fatal("SLAM did not forward EV")
	}
	n.state.Profile = "gps"
	a.cfg.NavAuto = false
	a.handleEV(evDatagram(nil), f, time.Now())
	if f.n != 2 {
		t.Fatal("disabled nav auto changed legacy EV behavior")
	}
}

func TestNavigationStateIntoDecision(t *testing.T) {
	st := time.Unix(1800000000, 0)
	s := adapter.NavigationState{Profile: "gps", Ready: true, StartedAt: st}
	now := st.Add(15 * time.Second) // SLAM healthy 10 s, no GPS yet, < 30 s
	if got := navigationDecision(now, s.Profile, s.GPSGoodSince, st.Add(5*time.Second), time.Time{}, s.Armed, s.Ready, slamAllowed(now, s)); got != "gps" {
		t.Fatalf("switched too early: %s", got)
	}
	now = st.Add(30 * time.Second)
	if got := navigationDecision(now, s.Profile, s.GPSGoodSince, st.Add(5*time.Second), time.Time{}, s.Armed, s.Ready, slamAllowed(now, s)); got != "slam" {
		t.Fatalf("got %s", got)
	}
}

func TestSLAMAllowed(t *testing.T) {
	st := time.Unix(1800000000, 0)
	at := func(d time.Duration) time.Time { return st.Add(d) }
	for _, tc := range []struct {
		name string
		s    adapter.NavigationState
		now  time.Duration
		want bool
	}{
		{"fresh start, no GPS yet", adapter.NavigationState{StartedAt: st}, 29 * time.Second, false},
		{"GPS good", adapter.NavigationState{StartedAt: st, GPSSeen: true, GPSAt: at(59 * time.Second), GPSGoodSince: st}, 60 * time.Second, false},
		{"GPS bad 9 s", adapter.NavigationState{StartedAt: st, GPSSeen: true, GPSAt: at(9 * time.Second), GPSBadSince: at(time.Second)}, 10 * time.Second, false},
		{"GPS bad 10 s", adapter.NavigationState{StartedAt: st, GPSSeen: true, GPSAt: at(10 * time.Second), GPSBadSince: at(time.Second)}, 11 * time.Second, true},
		{"good then silent 10 s", adapter.NavigationState{StartedAt: st, GPSSeen: true, GPSAt: st, GPSGoodSince: st}, 10 * time.Second, false},
		{"good then silent 30 s", adapter.NavigationState{StartedAt: st, GPSSeen: true, GPSAt: st, GPSGoodSince: st}, 30 * time.Second, true},
		{"no GPS for 30 s", adapter.NavigationState{StartedAt: st}, 30 * time.Second, true},
	} {
		if got := slamAllowed(at(tc.now), tc.s); got != tc.want {
			t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}
