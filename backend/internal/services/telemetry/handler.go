// TelemetryService RPCs: latest states, live stream, history.

package telemetry

import (
	"context"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/internal/fleetview"
	"github.com/ansl/ground-control/backend/internal/platform/apierr"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
)

const (
	defaultRateHz    = 10
	maxRateHz        = 50
	defaultMaxPoints = 2000
	maxMaxPoints     = 10000
	maxHistorySpan   = 7 * 24 * time.Hour
)

type handler struct{ svc *Service }

// visibleIDs resolves the requested robot IDs against the caller's access.
// Requesting an invisible robot is NotFound (no existence leak).
func (h *handler) visibleIDs(p *auth.Principal, requested []string) ([]string, error) {
	if len(requested) == 0 {
		var out []string
		for _, r := range h.svc.fleet.List() {
			if fleetview.Access(p, r) >= fleetview.LevelView {
				out = append(out, r.GetRobotId())
			}
		}
		slices.Sort(out)
		return out, nil
	}
	for _, id := range requested {
		if _, err := fleetview.Authorize(h.svc.fleet, p, id, fleetview.LevelView); err != nil {
			return nil, apierr.NotFound("robot %q not found", id)
		}
	}
	return requested, nil
}

func (h *handler) GetLatestStates(ctx context.Context, req *connect.Request[apiv1.GetLatestStatesRequest]) (*connect.Response[apiv1.GetLatestStatesResponse], error) {
	p, err := auth.Require(ctx, auth.PermRobotView)
	if err != nil {
		return nil, err
	}
	ids, err := h.visibleIDs(p, req.Msg.GetRobotIds())
	if err != nil {
		return nil, err
	}
	now := h.svc.nowFunc()
	out := make([]*apiv1.StateSnapshot, 0, len(ids))
	for _, id := range ids {
		out = append(out, h.svc.snapshot(id, now))
	}
	return connect.NewResponse(&apiv1.GetLatestStatesResponse{States: out}), nil
}

func (h *handler) WatchTelemetry(ctx context.Context, req *connect.Request[apiv1.WatchTelemetryRequest], stream *connect.ServerStream[apiv1.WatchTelemetryResponse]) error {
	p, err := auth.Require(ctx, auth.PermRobotView)
	if err != nil {
		return err
	}
	m := req.Msg
	rate := m.GetMaxRateHz()
	switch {
	case rate == 0:
		rate = defaultRateHz
	case rate < 0 || rate > maxRateHz:
		return apierr.InvalidArgument("max_rate_hz must be in (0, %d]", maxRateHz)
	}
	if len(m.GetRobotIds()) > 0 {
		if _, err := h.visibleIDs(p, m.GetRobotIds()); err != nil {
			return err
		}
	}
	// Access is re-evaluated on every update so revoking a group takes
	// effect on open streams without reconnecting.
	canSee := func(id string) bool {
		_, err := fleetview.Authorize(h.svc.fleet, p, id, fleetview.LevelView)
		return err == nil
	}
	// Recheck again at handoff: permissions may change after a batch drains.
	sendVisible := func(message *apiv1.WatchTelemetryResponse) error {
		id := ""
		switch value := message.GetUpdate().(type) {
		case *apiv1.WatchTelemetryResponse_State:
			id = value.State.GetRobotId()
		case *apiv1.WatchTelemetryResponse_Health:
			id = value.Health.GetRobotId()
		case *apiv1.WatchTelemetryResponse_Freshness:
			id = value.Freshness.GetRobotId()
		}
		if !canSee(id) {
			return nil
		}
		return stream.Send(message)
	}
	sub := newSubscriber(m.GetRobotIds(), rate, m.GetIncludeHealth(), canSee)
	h.svc.addSubscriber(sub)
	defer h.svc.removeSubscriber(sub)

	// Initial snapshot: latest known state for every robot in scope.
	ids, _ := h.visibleIDs(p, m.GetRobotIds())
	now := h.svc.nowFunc()
	for _, id := range ids {
		snap := h.svc.snapshot(id, now)
		if snap.GetState() == nil {
			if err := sendVisible(&apiv1.WatchTelemetryResponse{Update: &apiv1.WatchTelemetryResponse_Freshness{
				Freshness: &apiv1.FreshnessChange{RobotId: id, Freshness: apiv1.Freshness_FRESHNESS_OFFLINE},
			}}); err != nil {
				return err
			}
			continue
		}
		if err := sendVisible(&apiv1.WatchTelemetryResponse{Update: &apiv1.WatchTelemetryResponse_State{State: snap}}); err != nil {
			return err
		}
	}

	var timer *time.Timer
	var timerC <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-sub.signal:
		case <-timerC:
			timerC = nil
		}
		out, wait, overflow := sub.drain(h.svc.nowFunc(), h.svc.ageOf)
		if overflow {
			return apierr.Unavailable("telemetry stream lagging; reconnect")
		}
		for _, msg := range out {
			if err := sendVisible(msg); err != nil {
				return err
			}
		}
		if wait > 0 && timerC == nil {
			if timer == nil {
				timer = time.NewTimer(wait)
			} else {
				timer.Reset(wait)
			}
			timerC = timer.C
		}
	}
}

func (h *handler) GetStateHistory(ctx context.Context, req *connect.Request[apiv1.GetStateHistoryRequest]) (*connect.Response[apiv1.GetStateHistoryResponse], error) {
	p, err := auth.Require(ctx, auth.PermRobotView)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	if _, err := fleetview.Authorize(h.svc.fleet, p, m.GetRobotId(), fleetview.LevelView); err != nil {
		return nil, apierr.NotFound("robot %q not found", m.GetRobotId())
	}
	if m.GetStart() == nil || m.GetEnd() == nil {
		return nil, apierr.InvalidArgument("start and end are required")
	}
	start, end := m.GetStart().AsTime(), m.GetEnd().AsTime()
	if !end.After(start) {
		return nil, apierr.InvalidArgument("end must be after start")
	}
	if end.Sub(start) > maxHistorySpan {
		return nil, apierr.InvalidArgument("range must not exceed %s", maxHistorySpan)
	}
	maxPoints := int(m.GetMaxPoints())
	if maxPoints == 0 {
		maxPoints = defaultMaxPoints
	}
	if maxPoints > maxMaxPoints {
		return nil, apierr.InvalidArgument("max_points must be <= %d", maxMaxPoints)
	}
	samples, down, err := h.svc.history.query(ctx, m.GetRobotId(), start, end, maxPoints)
	if err != nil {
		if strings.Contains(err.Error(), "context canceled") {
			return nil, connect.NewError(connect.CodeCanceled, err)
		}
		return nil, apierr.Internal(ctx, h.svc.log, "history query", err)
	}
	return connect.NewResponse(&apiv1.GetStateHistoryResponse{Samples: samples, Downsampled: down}), nil
}
