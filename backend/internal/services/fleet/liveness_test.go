package fleet

import (
	"testing"
	"time"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
)

func TestLivenessTransitions(t *testing.T) {
	l := newLiveness(3*time.Second, 10*time.Second)
	l.init("a", false)
	l.init("b", true)
	t0 := time.Unix(1000, 0)
	if l.get("a") != apiv1.Connectivity_CONNECTIVITY_NEVER_SEEN || l.get("b") != apiv1.Connectivity_CONNECTIVITY_OFFLINE {
		t.Fatal("initial states wrong")
	}
	if tr := l.seen("a", t0); tr == nil || tr.to != apiv1.Connectivity_CONNECTIVITY_ONLINE {
		t.Fatal("first heartbeat must transition to ONLINE immediately")
	}
	if tr := l.seen("a", t0.Add(time.Second)); tr != nil {
		t.Fatal("no transition expected while online")
	}
	step := func(at time.Duration, want apiv1.Connectivity) {
		t.Helper()
		l.evaluate(t0.Add(at))
		if got := l.get("a"); got != want {
			t.Fatalf("at %v: %v, want %v", at, got, want)
		}
	}
	step(3*time.Second, apiv1.Connectivity_CONNECTIVITY_ONLINE)
	step(4*time.Second+time.Millisecond, apiv1.Connectivity_CONNECTIVITY_STALE)
	step(11*time.Second, apiv1.Connectivity_CONNECTIVITY_OFFLINE)
	if l.get("b") != apiv1.Connectivity_CONNECTIVITY_OFFLINE {
		t.Fatal("robot never seen in this process must stay OFFLINE, not flap")
	}
}
