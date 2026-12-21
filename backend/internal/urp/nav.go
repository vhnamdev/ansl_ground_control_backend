package urp

import (
	"strings"
	"time"
	"unicode/utf8"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

func navText(s string, max int) bool {
	return strings.TrimSpace(s) != "" && len(s) <= max && utf8.ValidString(s)
}

// ValidateNavTask is applied independently at the API and edge boundaries.
func ValidateNavTask(t *urpv1.NavTaskCommand, now time.Time) error {
	if t == nil || !navText(t.GetTaskId(), 128) {
		return invalid("nav task_id must contain 1..128 bytes")
	}
	if err := CheckFinite(t); err != nil {
		return err
	}
	switch t.Kind {
	case urpv1.NavTaskKind_NAV_TASK_KIND_EXPLORE, urpv1.NavTaskKind_NAV_TASK_KIND_RETURN_HOME, urpv1.NavTaskKind_NAV_TASK_KIND_HOLD:
	case urpv1.NavTaskKind_NAV_TASK_KIND_GOTO:
		if t.Goal == nil {
			return invalid("goto requires a goal")
		}
	default:
		return invalid("unknown nav task kind")
	}
	if t.SpeedMps <= 0 || t.SpeedMps > 0.25 {
		return invalid("nav speed_mps must be in (0, 0.25]")
	}
	if g := t.Goal; g != nil && (g.TolM < 0.1 || g.TolM > 2) {
		return invalid("nav goal tol_m must be in [0.1, 2]")
	}
	if t.MaxTimeS != nil && t.GetMaxTimeS() == 0 {
		return invalid("nav max_time_s must be positive when provided")
	}
	if t.ExpiresUnixMs <= now.UnixMilli() {
		return invalid("nav task expired")
	}
	return nil
}

func ValidateNavProgress(p *urpv1.NavProgress) error {
	if p == nil || p.Pose == nil || len(p.TaskId) > 128 || !utf8.ValidString(p.TaskId) || !navText(p.Version, 128) || p.UnixMs <= 0 || p.DistLeftM < 0 || len(p.Path) > 50 {
		return invalid("invalid nav progress fields")
	}
	switch p.State {
	case "idle", "planning", "driving", "recovering", "waiting", "returning", "holding", "junction", "stalled", "reversing":
	default:
		return invalid("unknown nav progress state")
	}
	if p.JunctionDecision != nil && !navText(p.GetJunctionDecision(), 512) {
		return invalid("invalid junction decision")
	}
	for _, point := range p.Path {
		if point == nil {
			return invalid("missing nav path point")
		}
	}
	return CheckFinite(p)
}

func ValidateNavRequest(r *urpv1.NavRequest) error {
	if r == nil || !navText(r.RequestId, 128) || len(r.TaskId) > 128 || !utf8.ValidString(r.TaskId) || !navText(r.Reason, 1024) || r.Pose == nil || len(r.Options) > 50 {
		return invalid("invalid nav request fields")
	}
	switch r.Kind {
	case "done", "stuck", "decide", "battery", "link_lost_returning", "error", "reverse":
	default:
		return invalid("unknown nav request kind")
	}
	ids := map[string]bool{}
	for _, o := range r.Options {
		if o == nil || !navText(o.Id, 128) || !navText(o.Label, 256) || ids[o.Id] {
			return invalid("invalid or duplicate nav option")
		}
		ids[o.Id] = true
	}
	if len(r.Gaps) > 8 {
		return invalid("too many nav gaps")
	}
	gapIDs := map[string]bool{}
	for _, g := range r.Gaps {
		if g == nil || !navText(g.Id, 16) || gapIDs[g.Id] || !navText(g.Reason, 64) || g.WidthM < 0 || g.WidthM > 50 {
			return invalid("invalid or duplicate nav gap")
		}
		gapIDs[g.Id] = true
	}
	return CheckFinite(r)
}
