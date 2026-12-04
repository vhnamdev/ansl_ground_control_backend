// FleetService and IdentityService RPCs.

package fleet

import (
	"context"
	"errors"
	"slices"
	"strings"

	"connectrpc.com/connect"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/gen/orgcs/api/v1/apiv1connect"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/fleetview"
	"github.com/ansl/ground-control/backend/internal/platform/apierr"
	"github.com/ansl/ground-control/backend/internal/platform/auditlog"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
	"github.com/ansl/ground-control/backend/internal/urp"
)

type handler struct {
	// Share/transfer/key RPCs land in ownership.go (plan tasks 5-6).
	apiv1connect.UnimplementedFleetServiceHandler
	svc *Service
}

func (h *handler) ListRobots(ctx context.Context, req *connect.Request[apiv1.ListRobotsRequest]) (*connect.Response[apiv1.ListRobotsResponse], error) {
	p, err := auth.Require(ctx, auth.PermRobotView)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	var out []*apiv1.Robot
	for _, r := range h.svc.list() {
		if fleetview.Access(p, r) < fleetview.LevelView {
			continue
		}
		if m.GetVehicleType() != urpv1.VehicleType_VEHICLE_TYPE_UNSPECIFIED && r.GetVehicleType() != m.GetVehicleType() {
			continue
		}
		if m.GetSite() != "" && r.GetSite() != m.GetSite() {
			continue
		}
		if m.GetTag() != "" && !slices.Contains(r.GetTags(), m.GetTag()) {
			continue
		}
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b *apiv1.Robot) int { return strings.Compare(a.GetRobotId(), b.GetRobotId()) })
	return connect.NewResponse(&apiv1.ListRobotsResponse{Robots: out}), nil
}

func (h *handler) GetRobot(ctx context.Context, req *connect.Request[apiv1.GetRobotRequest]) (*connect.Response[apiv1.GetRobotResponse], error) {
	p, err := auth.Require(ctx, auth.PermRobotView)
	if err != nil {
		return nil, err
	}
	r, ok := h.svc.get(req.Msg.GetRobotId())
	if !ok || fleetview.Access(p, r) < fleetview.LevelView {
		return nil, apierr.NotFound("robot %q not found", req.Msg.GetRobotId())
	}
	return connect.NewResponse(&apiv1.GetRobotResponse{Robot: r}), nil
}

func (h *handler) RegisterRobot(ctx context.Context, req *connect.Request[apiv1.RegisterRobotRequest]) (*connect.Response[apiv1.RegisterRobotResponse], error) {
	p, err := auth.Require(ctx, auth.PermRobotCreate)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	if err := validateRegistration(m.GetRobotId(), m.GetDisplayName(), m.GetVehicleType()); err != nil {
		return nil, err
	}
	// The caller becomes the owner; access groups are ignored.
	r, err := h.svc.store.insertOwned(ctx, &apiv1.Robot{
		RobotId: m.GetRobotId(), DisplayName: m.GetDisplayName(), VehicleType: m.GetVehicleType(),
		Model: m.GetModel(), Site: m.GetSite(), Tags: m.GetTags(),
	}, p.Subject, p.Username)
	if errors.Is(err, errExists) {
		return nil, apierr.AlreadyExists("robot %q already registered", m.GetRobotId())
	}
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "register robot", err)
	}
	h.svc.liveMu.Lock()
	h.svc.live.init(r.GetRobotId(), false)
	h.svc.liveMu.Unlock()
	h.svc.upsert(ctx, r)
	h.svc.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "fleet.robot.register", RobotID: r.GetRobotId(),
		Details: map[string]any{"vehicle_type": r.GetVehicleType().String(), "site": r.GetSite(), "owner": p.Username}})
	return connect.NewResponse(&apiv1.RegisterRobotResponse{Robot: r}), nil
}

func (h *handler) UpdateRobot(ctx context.Context, req *connect.Request[apiv1.UpdateRobotRequest]) (*connect.Response[apiv1.UpdateRobotResponse], error) {
	p, err := auth.Require(ctx, auth.PermRobotCreate)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	if _, err := h.ownedRobot(p, m.GetRobotId()); err != nil {
		return nil, err
	}
	if strings.TrimSpace(m.GetDisplayName()) == "" {
		return nil, apierr.InvalidArgument("display_name is required")
	}
	m.AccessGroups = nil // deprecated; ownership decides access
	stored, err := h.svc.store.update(ctx, m)
	if errors.Is(err, errNotFound) {
		return nil, apierr.NotFound("robot %q not found", m.GetRobotId())
	}
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "update robot", err)
	}
	r := h.svc.mergeRuntime(stored)
	h.svc.upsert(ctx, r)
	h.svc.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "fleet.robot.update", RobotID: r.GetRobotId(),
		Details: map[string]any{"site": r.GetSite(), "tags": r.GetTags()}})
	return connect.NewResponse(&apiv1.UpdateRobotResponse{Robot: r}), nil
}

func (h *handler) SetRobotEnabled(ctx context.Context, req *connect.Request[apiv1.SetRobotEnabledRequest]) (*connect.Response[apiv1.SetRobotEnabledResponse], error) {
	p, err := auth.Require(ctx, auth.PermFleetMaintain)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	if cur, ok := h.svc.get(m.GetRobotId()); !ok || fleetview.Access(p, cur) < fleetview.LevelView {
		return nil, apierr.NotFound("robot %q not found", m.GetRobotId())
	}
	if !m.GetEnabled() && strings.TrimSpace(m.GetReason()) == "" {
		return nil, apierr.InvalidArgument("reason is required when disabling a robot")
	}
	stored, err := h.svc.store.setEnabled(ctx, m.GetRobotId(), m.GetEnabled())
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "set enabled", err)
	}
	r := h.svc.mergeRuntime(stored)
	h.svc.upsert(ctx, r)
	action := "fleet.robot.enable"
	if !m.GetEnabled() {
		action = "fleet.robot.quarantine"
		if r.GetHasKey() {
			h.svc.disconnectRobot(r.GetRobotId(), "quarantined")
		}
	}
	h.svc.audit.Record(ctx, auditlog.Entry{Principal: p, Action: action, RobotID: r.GetRobotId(), Reason: m.GetReason()})
	return connect.NewResponse(&apiv1.SetRobotEnabledResponse{Robot: r}), nil
}

func (h *handler) WatchFleet(ctx context.Context, _ *connect.Request[apiv1.WatchFleetRequest], stream *connect.ServerStream[apiv1.WatchFleetResponse]) error {
	p, err := auth.Require(ctx, auth.PermRobotView)
	if err != nil {
		return err
	}
	// Subscribe before the snapshot so no change is lost in between.
	sub := h.svc.hub.Subscribe(256)
	defer sub.Close()

	visible := map[string]bool{}
	for _, snapshot := range h.svc.list() {
		r, ok := h.svc.get(snapshot.GetRobotId())
		if ok && fleetview.Access(p, r) >= fleetview.LevelView {
			visible[r.GetRobotId()] = true
			if err := stream.Send(&apiv1.WatchFleetResponse{Event: &apiv1.WatchFleetResponse_Upsert{Upsert: r}}); err != nil {
				return err
			}
		}
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case ev, ok := <-sub.C:
			if !ok {
				return apierr.Unavailable("stream lagging; reconnect")
			}
			r := ev.GetUpsert()
			if r == nil {
				continue
			}
			id := r.GetRobotId()
			// Hub entries may predate a revoke/transfer. Authorize and send the
			// current copy-on-write registry value rather than a queued old grant.
			current, exists := h.svc.get(id)
			switch {
			case exists && fleetview.Access(p, current) >= fleetview.LevelView:
				visible[id] = true
				err = stream.Send(&apiv1.WatchFleetResponse{Event: &apiv1.WatchFleetResponse_Upsert{Upsert: current}})
			case visible[id]: // access revoked
				delete(visible, id)
				err = stream.Send(&apiv1.WatchFleetResponse{Event: &apiv1.WatchFleetResponse_RemovedRobotId{RemovedRobotId: id}})
			}
			if err != nil {
				return err
			}
		}
	}
}

// mergeRuntimeRobot is mergeRuntime for service-side callers.
func (s *Service) mergeRuntimeRobot(r *apiv1.Robot) *apiv1.Robot { return s.mergeRuntime(r) }

// mergeRuntime keeps runtime fields (announce data, connectivity) on a row
// freshly returned from the database.
func (s *Service) mergeRuntime(stored *apiv1.Robot) *apiv1.Robot {
	if cur, ok := s.get(stored.GetRobotId()); ok {
		if stored.GetIdentity() == nil {
			stored.Identity = cur.GetIdentity()
		}
		if stored.GetCapabilities() == nil {
			stored.Capabilities = cur.GetCapabilities()
		}
		if cur.GetLastSeenAt() != nil {
			stored.LastSeenAt = cur.GetLastSeenAt()
		}
	}
	return stored
}

func validateRegistration(id, name string, vt urpv1.VehicleType) error {
	if err := urp.CheckRobotID(id); err != nil {
		return apierr.InvalidArgument("%v", err)
	}
	if strings.TrimSpace(name) == "" {
		return apierr.InvalidArgument("display_name is required")
	}
	if vt == urpv1.VehicleType_VEHICLE_TYPE_UNSPECIFIED {
		return apierr.InvalidArgument("vehicle_type is required")
	}
	if _, ok := urpv1.VehicleType_name[int32(vt)]; !ok {
		return apierr.InvalidArgument("unknown vehicle_type %d", vt)
	}
	return nil
}

func normalizeGroups(in []string) []string {
	out := make([]string, 0, len(in))
	for _, g := range in {
		if g = auth.NormalizeGroup(g); g != "" && !slices.Contains(out, g) {
			out = append(out, g)
		}
	}
	return out
}

// identityHandler serves IdentityService.GetMe.
type identityHandler struct{}

func (identityHandler) GetMe(ctx context.Context, _ *connect.Request[apiv1.GetMeRequest]) (*connect.Response[apiv1.GetMeResponse], error) {
	p := auth.FromContext(ctx)
	if p == nil {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("no principal"))
	}
	return connect.NewResponse(&apiv1.GetMeResponse{Principal: &apiv1.Principal{
		Subject:     p.Subject,
		Username:    p.Username,
		DisplayName: p.Name(),
		Email:       p.Email,
		Roles:       p.Roles,
		Groups:      p.Groups,
		Permissions: p.Permissions(),
	}}), nil
}
