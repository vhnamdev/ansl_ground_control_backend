// Robot connectivity (ONLINE/STALE/OFFLINE) from heartbeats on the server clock.

package fleet

import (
	"time"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
)

// liveness derives connectivity from heartbeat arrival times measured on the
// server clock (robot clocks are never trusted for this). Not concurrency-safe;
// the service guards it with its mutex.
type liveness struct {
	staleAfter   time.Duration
	offlineAfter time.Duration
	lastSeen     map[string]time.Time
	state        map[string]apiv1.Connectivity
}

type transition struct {
	robotID string
	from    apiv1.Connectivity
	to      apiv1.Connectivity
}

func newLiveness(stale, offline time.Duration) *liveness {
	return &liveness{
		staleAfter:   stale,
		offlineAfter: offline,
		lastSeen:     map[string]time.Time{},
		state:        map[string]apiv1.Connectivity{},
	}
}

// init seeds the state for a robot loaded from the database.
func (l *liveness) init(robotID string, everSeen bool) {
	if everSeen {
		l.state[robotID] = apiv1.Connectivity_CONNECTIVITY_OFFLINE
	} else {
		l.state[robotID] = apiv1.Connectivity_CONNECTIVITY_NEVER_SEEN
	}
}

// seen records a heartbeat and returns a transition if the robot just came
// online (so the UI reacts immediately instead of at the next tick).
func (l *liveness) seen(robotID string, now time.Time) *transition {
	l.lastSeen[robotID] = now
	prev := l.state[robotID]
	if prev != apiv1.Connectivity_CONNECTIVITY_ONLINE {
		l.state[robotID] = apiv1.Connectivity_CONNECTIVITY_ONLINE
		return &transition{robotID: robotID, from: prev, to: apiv1.Connectivity_CONNECTIVITY_ONLINE}
	}
	return nil
}

func (l *liveness) classify(robotID string, now time.Time) apiv1.Connectivity {
	t, ok := l.lastSeen[robotID]
	if !ok {
		if s, known := l.state[robotID]; known {
			return s // NEVER_SEEN or OFFLINE from a previous process lifetime
		}
		return apiv1.Connectivity_CONNECTIVITY_NEVER_SEEN
	}
	age := now.Sub(t)
	switch {
	case age >= l.offlineAfter:
		return apiv1.Connectivity_CONNECTIVITY_OFFLINE
	case age >= l.staleAfter:
		return apiv1.Connectivity_CONNECTIVITY_STALE
	default:
		return apiv1.Connectivity_CONNECTIVITY_ONLINE
	}
}

// evaluate recomputes every known robot and returns state changes.
func (l *liveness) evaluate(now time.Time) []transition {
	var out []transition
	for id, prev := range l.state {
		next := l.classify(id, now)
		if next != prev {
			l.state[id] = next
			out = append(out, transition{robotID: id, from: prev, to: next})
		}
	}
	return out
}

func (l *liveness) get(robotID string) apiv1.Connectivity {
	if s, ok := l.state[robotID]; ok {
		return s
	}
	return apiv1.Connectivity_CONNECTIVITY_NEVER_SEEN
}

func (l *liveness) forget(robotID string) {
	delete(l.lastSeen, robotID)
	delete(l.state, robotID)
}
