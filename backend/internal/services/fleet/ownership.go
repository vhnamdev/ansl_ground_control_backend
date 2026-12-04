// Robot ownership: sharing, transfer, robot keys, and cleanup when an
// owner's account is deleted.

package fleet

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/internal/fleetview"
	"github.com/ansl/ground-control/backend/internal/platform/apierr"
	"github.com/ansl/ground-control/backend/internal/platform/auditlog"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
	"github.com/ansl/ground-control/backend/internal/platform/keycloak"
)

// directory resolves usernames for sharing and transfers (Keycloak in
// production, the dev user table with ORGCS_AUTH_MODE=dev).
type directory interface {
	Resolve(ctx context.Context, username string) (string, error)
	RoleOf(ctx context.Context, subject string) (string, error)
}

// devDirectory mirrors auth.DevUsers so dev tokens and resolved subjects agree.
type devDirectory struct{}

func (devDirectory) Resolve(_ context.Context, username string) (string, error) {
	if u, ok := auth.DevUsers[username]; ok {
		return u.Subject, nil
	}
	return "", keycloak.ErrNotFound
}

func (devDirectory) RoleOf(_ context.Context, subject string) (string, error) {
	for _, u := range auth.DevUsers {
		if u.Subject == subject && len(u.Roles) > 0 {
			return u.Roles[0], nil
		}
	}
	return "", keycloak.ErrNotFound
}

// resolveUser returns subject and role of username.
func (h *handler) resolveUser(ctx context.Context, username string) (string, string, error) {
	sub, err := h.svc.dir.Resolve(ctx, username)
	if errors.Is(err, keycloak.ErrNotFound) {
		return "", "", apierr.NotFound("user %q not found", username)
	}
	if err != nil {
		return "", "", apierr.Unavailable("account directory unavailable")
	}
	role, err := h.svc.dir.RoleOf(ctx, sub)
	if err != nil {
		return "", "", apierr.Unavailable("account directory unavailable")
	}
	return sub, role, nil
}

// ownedRobot returns the robot if the caller owns it. Invisible robots are
// not_found; visible robots owned by someone else are permission_denied.
func (h *handler) ownedRobot(p *auth.Principal, robotID string) (*apiv1.Robot, error) {
	r, ok := h.svc.get(robotID)
	if !ok || fleetview.Access(p, r) == fleetview.LevelNone {
		return nil, apierr.NotFound("robot %q not found", robotID)
	}
	if r.GetOwnerSubject() != p.Subject || !p.HasRole(auth.RoleMember) {
		return nil, apierr.PermissionDenied("only the robot's owner can do this")
	}
	return r, nil
}

func (h *handler) ShareRobot(ctx context.Context, req *connect.Request[apiv1.ShareRobotRequest]) (*connect.Response[apiv1.ShareRobotResponse], error) {
	p, err := auth.Require(ctx, auth.PermRobotView)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	if _, err := h.ownedRobot(p, m.GetRobotId()); err != nil {
		return nil, err
	}
	if m.GetLevel() != apiv1.AccessLevel_ACCESS_LEVEL_VIEW && m.GetLevel() != apiv1.AccessLevel_ACCESS_LEVEL_DRIVE {
		return nil, apierr.InvalidArgument("level must be VIEW or DRIVE")
	}
	sub, role, err := h.resolveUser(ctx, m.GetUsername())
	if err != nil {
		return nil, err
	}
	switch {
	case sub == p.Subject:
		return nil, apierr.InvalidArgument("you already own this robot")
	case role == auth.RoleAdmin:
		return nil, apierr.InvalidArgument("admins already see every robot")
	case m.GetLevel() == apiv1.AccessLevel_ACCESS_LEVEL_DRIVE && role != auth.RoleMember:
		return nil, apierr.InvalidArgument("drive access can only be shared with members")
	case role != auth.RoleMember && role != auth.RoleViewer:
		return nil, apierr.InvalidArgument("user %q has no GCS role", m.GetUsername())
	}
	r, err := h.svc.store.grant(ctx, m.GetRobotId(), sub, m.GetUsername(), m.GetLevel(), p.ActorID())
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "share robot", err)
	}
	r = h.svc.mergeRuntime(r)
	h.svc.upsert(ctx, r)
	h.svc.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "fleet.share", RobotID: r.GetRobotId(),
		Details: map[string]any{"username": m.GetUsername(), "level": m.GetLevel().String()}})
	return connect.NewResponse(&apiv1.ShareRobotResponse{Robot: r}), nil
}

func (h *handler) UnshareRobot(ctx context.Context, req *connect.Request[apiv1.UnshareRobotRequest]) (*connect.Response[apiv1.UnshareRobotResponse], error) {
	p, err := auth.Require(ctx, auth.PermRobotView)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	cur, err := h.ownedRobot(p, m.GetRobotId())
	if err != nil {
		return nil, err
	}
	sub := ""
	for _, g := range cur.GetGrants() {
		if g.GetUsername() == m.GetUsername() {
			sub = g.GetSubject()
		}
	}
	if sub == "" {
		return nil, apierr.NotFound("robot %q is not shared with %q", m.GetRobotId(), m.GetUsername())
	}
	r, err := h.svc.store.revokeGrant(ctx, m.GetRobotId(), sub)
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "unshare robot", err)
	}
	r = h.svc.mergeRuntime(r)
	h.svc.upsert(ctx, r)
	h.svc.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "fleet.unshare", RobotID: r.GetRobotId(),
		Details: map[string]any{"username": m.GetUsername()}})
	return connect.NewResponse(&apiv1.UnshareRobotResponse{Robot: r}), nil
}

func (h *handler) TransferRobot(ctx context.Context, req *connect.Request[apiv1.TransferRobotRequest]) (*connect.Response[apiv1.TransferRobotResponse], error) {
	p, err := auth.Require(ctx, auth.PermFleetMaintain)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	if _, ok := h.svc.get(m.GetRobotId()); !ok {
		return nil, apierr.NotFound("robot %q not found", m.GetRobotId())
	}
	sub, role, err := h.resolveUser(ctx, m.GetNewOwnerUsername())
	if err != nil {
		return nil, err
	}
	if role != auth.RoleMember {
		return nil, apierr.InvalidArgument("the new owner must be a member")
	}
	reason := strings.TrimSpace(m.GetReason())
	if reason == "" {
		reason = "transferred by admin"
	}
	r, err := h.svc.store.setOwner(ctx, m.GetRobotId(), sub, m.GetNewOwnerUsername(), p.ActorID(), reason)
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "transfer robot", err)
	}
	r = h.svc.mergeRuntime(r)
	h.svc.upsert(ctx, r)
	h.svc.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "fleet.transfer", RobotID: r.GetRobotId(), Reason: reason,
		Details: map[string]any{"new_owner": m.GetNewOwnerUsername()}})
	return connect.NewResponse(&apiv1.TransferRobotResponse{Robot: r}), nil
}

// onUserDeleted answers fleet.user.deleted (payload: subject) after the
// account was removed from Keycloak.
func (s *Service) onUserDeleted(msg *nats.Msg) {
	subject := strings.TrimSpace(string(msg.Data))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if subject == "" {
		_ = msg.Respond([]byte("error: empty subject"))
		return
	}
	orphaned, regranted, err := s.store.forgetUser(ctx, subject)
	if err != nil {
		s.log.Error("user deletion cascade failed", "subject", subject, "err", err)
		_ = msg.Respond([]byte("error: " + err.Error()))
		return
	}
	for _, id := range append(orphaned, regranted...) {
		if r, err := s.store.reload(ctx, id); err == nil {
			s.upsert(ctx, s.mergeRuntimeRobot(r))
		}
	}
	for _, id := range orphaned {
		if s.onOrphaned != nil {
			s.onOrphaned(ctx, id)
		}
		s.audit.Record(ctx, auditlog.Entry{Actor: "service:" + serviceName, Action: "fleet.orphan", RobotID: id,
			Reason: "owner account deleted", Details: map[string]any{"subject": subject}})
	}
	_ = msg.Respond([]byte(fmt.Sprintf("ok orphaned=%d grants=%d", len(orphaned), len(regranted))))
}

func (h *handler) SetRobotKey(ctx context.Context, req *connect.Request[apiv1.SetRobotKeyRequest]) (*connect.Response[apiv1.SetRobotKeyResponse], error) {
	p, err := auth.Require(ctx, auth.PermRobotView)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	if _, err := h.ownedRobot(p, m.GetRobotId()); err != nil {
		return nil, err
	}
	pub := strings.TrimSpace(m.GetPublicNkey())
	if !nkeys.IsValidPublicUserKey(pub) {
		return nil, apierr.InvalidArgument("public_nkey must be a NATS user public key (U...), e.g. from `orgcs-edge keygen`")
	}
	r, old, err := h.svc.store.setKey(ctx, m.GetRobotId(), pub, p.ActorID())
	if errors.Is(err, errKeyInUse) {
		return nil, connect.NewError(connect.CodeAlreadyExists, errors.New("this key is registered to another robot"))
	}
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "set robot key", err)
	}
	r = h.svc.mergeRuntime(r)
	h.svc.upsert(ctx, r)
	if old != "" && old != pub {
		h.svc.disconnectRobot(r.GetRobotId(), "key replaced")
	}
	h.svc.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "fleet.key.set", RobotID: r.GetRobotId(),
		Details: map[string]any{"public_nkey": pub, "replaced": old != "" && old != pub}})
	return connect.NewResponse(&apiv1.SetRobotKeyResponse{Robot: r}), nil
}

// RevokeRobotKey: the owner, or an admin (fleet.maintain) in an emergency.
func (h *handler) RevokeRobotKey(ctx context.Context, req *connect.Request[apiv1.RevokeRobotKeyRequest]) (*connect.Response[apiv1.RevokeRobotKeyResponse], error) {
	p, err := auth.Require(ctx, auth.PermRobotView)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	if !p.Has(auth.PermFleetMaintain) {
		if _, err := h.ownedRobot(p, m.GetRobotId()); err != nil {
			return nil, err
		}
	} else if _, ok := h.svc.get(m.GetRobotId()); !ok {
		return nil, apierr.NotFound("robot %q not found", m.GetRobotId())
	}
	if strings.TrimSpace(m.GetReason()) == "" {
		return nil, apierr.InvalidArgument("reason is required")
	}
	r, old, err := h.svc.store.deleteKey(ctx, m.GetRobotId())
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "revoke robot key", err)
	}
	if old == "" {
		return nil, apierr.FailedPrecondition("robot %q has no key", m.GetRobotId())
	}
	r = h.svc.mergeRuntime(r)
	h.svc.upsert(ctx, r)
	h.svc.disconnectRobot(r.GetRobotId(), "key revoked")
	h.svc.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "fleet.key.revoke", RobotID: r.GetRobotId(), Reason: m.GetReason(),
		Details: map[string]any{"public_nkey": old}})
	return connect.NewResponse(&apiv1.RevokeRobotKeyResponse{Robot: r}), nil
}
