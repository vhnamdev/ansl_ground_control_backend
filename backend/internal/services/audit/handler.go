// AuditService and AlertService RPCs.

package audit

import (
	"context"
	"errors"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/internal/fleetview"
	"github.com/ansl/ground-control/backend/internal/platform/apierr"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
)

const (
	defaultPage = 100
	maxPage     = 500
)

type handler struct{ svc *Service }

func pageSize(n uint32) int {
	if n == 0 {
		return defaultPage
	}
	return min(int(n), maxPage)
}

func (h *handler) visibleRobots(p *auth.Principal) []string {
	ids := []string{}
	for _, r := range h.svc.fleet.List() {
		if fleetview.Access(p, r) >= fleetview.LevelView {
			ids = append(ids, r.GetRobotId())
		}
	}
	return ids
}

func (h *handler) ListAuditEntries(ctx context.Context, req *connect.Request[apiv1.ListAuditEntriesRequest]) (*connect.Response[apiv1.ListAuditEntriesResponse], error) {
	p, err := auth.Require(ctx, auth.PermAuditView)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	f := entryFilter{robotID: m.GetRobotId(), actor: m.GetActor(), actionPrefix: m.GetActionPrefix(), limit: pageSize(m.GetPageSize())}
	if m.GetRobotId() != "" {
		if _, err := fleetview.Authorize(h.svc.fleet, p, m.GetRobotId(), fleetview.LevelView); err != nil {
			return nil, apierr.NotFound("robot %q not found", m.GetRobotId())
		}
	}
	if !p.HasRole(auth.RoleAdmin) {
		f.robotIDs, f.includeFleet = h.visibleRobots(p), false
	}
	if m.GetSince() != nil {
		f.since = m.GetSince().AsTime()
	}
	if m.GetUntil() != nil {
		f.until = m.GetUntil().AsTime()
	}
	if tok := m.GetPageToken(); tok != "" {
		ts, id, ok := strings.Cut(tok, "|")
		t, terr := time.Parse(time.RFC3339Nano, ts)
		uid, uerr := uuid.Parse(id)
		if !ok || terr != nil || uerr != nil {
			return nil, apierr.InvalidArgument("invalid page_token")
		}
		f.cursorTime, f.cursorID = t, uid
	}
	entries, err := h.svc.store.listEntries(ctx, f)
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "list audit", err)
	}
	resp := &apiv1.ListAuditEntriesResponse{Entries: entries}
	if len(entries) == f.limit {
		last := entries[len(entries)-1]
		resp.NextPageToken = last.GetTime().AsTime().Format(time.RFC3339Nano) + "|" + last.GetEntryId()
	}
	return connect.NewResponse(resp), nil
}

func (h *handler) ListRobotEvents(ctx context.Context, req *connect.Request[apiv1.ListRobotEventsRequest]) (*connect.Response[apiv1.ListRobotEventsResponse], error) {
	p, err := auth.Require(ctx, auth.PermRobotView)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	if _, err := fleetview.Authorize(h.svc.fleet, p, m.GetRobotId(), fleetview.LevelView); err != nil {
		return nil, apierr.NotFound("robot %q not found", m.GetRobotId())
	}
	since := time.Unix(0, 0)
	if m.GetSince() != nil {
		since = m.GetSince().AsTime()
	}
	before := time.Now().Add(time.Hour)
	if tok := m.GetPageToken(); tok != "" {
		if before, err = time.Parse(time.RFC3339Nano, tok); err != nil {
			return nil, apierr.InvalidArgument("invalid page_token")
		}
	}
	limit := pageSize(m.GetPageSize())
	evs, err := h.svc.store.listEvents(ctx, m.GetRobotId(), m.GetMinSeverity(), since, before, limit)
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "list events", err)
	}
	resp := &apiv1.ListRobotEventsResponse{Events: evs}
	if len(evs) == limit {
		resp.NextPageToken = evs[len(evs)-1].GetReceivedAt().AsTime().Format(time.RFC3339Nano)
	}
	return connect.NewResponse(resp), nil
}

func (h *handler) ListAlerts(ctx context.Context, req *connect.Request[apiv1.ListAlertsRequest]) (*connect.Response[apiv1.ListAlertsResponse], error) {
	p, err := auth.Require(ctx, auth.PermAlertView)
	if err != nil {
		return nil, err
	}
	ids := h.visibleRobots(p)
	if id := req.Msg.GetRobotId(); id != "" {
		if _, err := fleetview.Authorize(h.svc.fleet, p, id, fleetview.LevelView); err != nil {
			return nil, apierr.NotFound("robot %q not found", id)
		}
		ids = []string{id}
	}
	alerts, err := h.svc.store.listAlerts(ctx, ids, req.Msg.GetActiveOnly(), pageSize(req.Msg.GetLimit()))
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "list alerts", err)
	}
	return connect.NewResponse(&apiv1.ListAlertsResponse{Alerts: alerts}), nil
}

func (h *handler) AcknowledgeAlert(ctx context.Context, req *connect.Request[apiv1.AcknowledgeAlertRequest]) (*connect.Response[apiv1.AcknowledgeAlertResponse], error) {
	p, err := auth.Require(ctx, auth.PermAlertAck)
	if err != nil {
		return nil, err
	}
	cur, err := h.svc.store.getAlert(ctx, req.Msg.GetAlertId())
	if errors.Is(err, errNotFound) {
		return nil, apierr.NotFound("alert not found")
	}
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "get alert", err)
	}
	if _, err := fleetview.Authorize(h.svc.fleet, p, cur.GetRobotId(), fleetview.LevelView); err != nil {
		return nil, apierr.NotFound("alert not found")
	}
	if cur.GetState() != apiv1.AlertState_ALERT_STATE_ACTIVE {
		return connect.NewResponse(&apiv1.AcknowledgeAlertResponse{Alert: cur}), nil
	}
	a, err := h.svc.store.ackAlert(ctx, cur.GetAlertId(), p.ActorID())
	if errors.Is(err, errNotFound) { // raced with clear
		a, err = h.svc.store.getAlert(ctx, cur.GetAlertId())
	}
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "ack alert", err)
	}
	h.svc.mu.Lock()
	if a.GetState() != apiv1.AlertState_ALERT_STATE_CLEARED {
		h.svc.setOpen(a)
	}
	h.svc.mu.Unlock()
	// Event-driven alerts have no clearing condition: acknowledging closes them.
	if strings.HasPrefix(a.GetCode(), "event.") {
		h.svc.clear(ctx, a.GetRobotId(), a.GetCode())
	} else {
		h.svc.hub.Publish(a)
	}
	return connect.NewResponse(&apiv1.AcknowledgeAlertResponse{Alert: a}), nil
}

func (h *handler) WatchAlerts(ctx context.Context, req *connect.Request[apiv1.WatchAlertsRequest], stream *connect.ServerStream[apiv1.WatchAlertsResponse]) error {
	p, err := auth.Require(ctx, auth.PermAlertView)
	if err != nil {
		return err
	}
	filter := req.Msg.GetRobotId()
	if filter != "" {
		if _, err := fleetview.Authorize(h.svc.fleet, p, filter, fleetview.LevelView); err != nil {
			return apierr.NotFound("robot %q not found", filter)
		}
	}
	sub := h.svc.hub.Subscribe(256)
	defer sub.Close()
	visible := func(a *apiv1.Alert) bool {
		if filter != "" && a.GetRobotId() != filter {
			return false
		}
		_, err := fleetview.Authorize(h.svc.fleet, p, a.GetRobotId(), fleetview.LevelView)
		return err == nil
	}
	h.svc.mu.Lock()
	var snapshot []*apiv1.Alert
	for _, m := range h.svc.open {
		for _, a := range m {
			snapshot = append(snapshot, a)
		}
	}
	h.svc.mu.Unlock()
	for _, a := range snapshot {
		if visible(a) {
			if err := stream.Send(&apiv1.WatchAlertsResponse{Alert: a}); err != nil {
				return err
			}
		}
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case a, ok := <-sub.C:
			if !ok {
				return apierr.Unavailable("alert stream lagging; reconnect")
			}
			if visible(a) {
				if err := stream.Send(&apiv1.WatchAlertsResponse{Alert: a}); err != nil {
					return err
				}
			}
		}
	}
}
