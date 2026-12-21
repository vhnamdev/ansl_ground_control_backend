package agent

import (
	"context"
	"time"

	"github.com/ansl/ground-control/backend/internal/edge/adapter"
)

const navDwell = 10 * time.Second
const navNoGPS = 30 * time.Second
const navCooldown = 60 * time.Second

// navigationDecision is pure: each healthy interval is supplied by its stream
// tracker so short bad samples and gaps between ticks cannot count as continuity.
func navigationDecision(now time.Time, current string, gpsSince, slamSince, lastAttempt time.Time, armed, ready, slamAllowed bool) string {
	if armed || !ready || (!lastAttempt.IsZero() && now.Sub(lastAttempt) < navCooldown) {
		return current
	}
	if !gpsSince.IsZero() && now.Sub(gpsSince) >= navDwell {
		return "gps"
	}
	if slamAllowed && !slamSince.IsZero() && now.Sub(slamSince) >= navDwell {
		return "slam"
	}
	return current
}

// slamAllowed: after an edge restart SLAM can qualify before the first GPS
// message is processed, so SLAM needs GPS received and not good for navDwell,
// or no GPS message at all for navNoGPS since start (robot without GPS).
func slamAllowed(now time.Time, s adapter.NavigationState) bool {
	if s.GPSSeen {
		// A GPS that went silent (unplugged, PX4 reboot) counts like no GPS after navNoGPS.
		return (!s.GPSBadSince.IsZero() && now.Sub(s.GPSBadSince) >= navDwell) || now.Sub(s.GPSAt) >= navNoGPS
	}
	return !s.StartedAt.IsZero() && now.Sub(s.StartedAt) >= navNoGPS
}

func (a *Agent) navAuto() bool { return a.cfg.NavAuto && a.cfg.EVMode == EVModeSend }

// gpsActive: automatic profiles are on and PX4 runs the GPS profile (onboard waypoints anchor on the GPS fix).
func (a *Agent) gpsActive() bool {
	if !a.navAuto() {
		return false
	}
	n, ok := a.adapter.(adapter.NavigationSource)
	if !ok {
		return false
	}
	s := n.NavigationState()
	return s.Ready && s.Profile == "gps"
}

func (a *Agent) slamActive() bool {
	if !a.navAuto() {
		return true
	}
	n, ok := a.adapter.(adapter.NavigationSource)
	if !ok {
		return false
	}
	s := n.NavigationState()
	return s.Ready && s.Profile == "slam"
}

func (t *evTracker) healthySince(now time.Time) time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.arrivals) == 0 || now.Sub(t.arrivals[len(t.arrivals)-1]) > evStale {
		return time.Time{}
	}
	return t.goodSince
}

func (a *Agent) runNavigation(ctx context.Context) {
	n := a.adapter.(adapter.NavigationSource)
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	var lastAttempt time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			s := n.NavigationState()
			desired := navigationDecision(now, s.Profile, s.GPSGoodSince, a.ev.healthySince(now), lastAttempt, s.Armed, s.Ready, slamAllowed(now, s))
			if desired == s.Profile || (desired != "gps" && desired != "slam") {
				continue
			}
			reason := "SLAM good continuously for 10 s; GPS not qualified"
			if desired == "gps" {
				reason = "GPS good continuously for 10 s"
			}
			lastAttempt = now
			if err := n.ApplyNavigationProfile(ctx, desired, reason); err != nil {
				a.log.Warn("navigation source switch failed", "to", desired, "err", err)
			}
			// Cooldown also starts at completion: a slow failed readback must not
			// consume the retry interval while the transaction is still running.
			lastAttempt = time.Now()
		}
	}
}
