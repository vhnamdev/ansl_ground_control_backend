// Package users is the admin account-management service.
// Accounts live in Keycloak; this service is the only path to change them
// from the GCS, and it never creates or touches admin accounts.
package users

import (
	"context"
	"errors"
	"log/slog"
	"net/mail"
	"regexp"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/gen/orgcs/api/v1/apiv1connect"
	"github.com/ansl/ground-control/backend/internal/platform/apierr"
	"github.com/ansl/ground-control/backend/internal/platform/auditlog"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
	"github.com/ansl/ground-control/backend/internal/platform/keycloak"
)

// Directory is the account store (keycloak.Admin in production).
type Directory interface {
	ListUsers(ctx context.Context) ([]keycloak.User, error)
	CreateUser(ctx context.Context, username, role, password, email string) (keycloak.User, error)
	Resolve(ctx context.Context, username string) (string, error)
	RoleOf(ctx context.Context, subject string) (string, error)
	DeleteUser(ctx context.Context, username string) (string, error)
	ResetPassword(ctx context.Context, username, password string, temporary bool) error
	UserBySubject(ctx context.Context, subject string) (keycloak.User, error)
	SendUpdatePasswordEmail(ctx context.Context, subject string, lifespan time.Duration) error
}

var usernameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,31}$`)

const minPassword = 12

type handler struct {
	apiv1connect.UnimplementedUserServiceHandler
	dir         Directory
	audit       auditlog.Logger
	log         *slog.Logger
	resets      *resetStore // nil without a database
	preferences preferenceRepository
	// onDeleted runs the fleet cascade for a deleted member: grants and
	// leases revoked, owned robots quarantined and orphaned.
	onDeleted func(ctx context.Context, subject string) error
}

func toAPI(u keycloak.User) *apiv1.User {
	return &apiv1.User{Subject: u.Subject, Username: u.Username, Email: u.Email, Role: u.Role,
		Enabled: u.Enabled, CreatedAt: timestamppb.New(u.CreatedAt)}
}

func (h *handler) dirErr(ctx context.Context, op string, err error) error {
	switch {
	case errors.Is(err, keycloak.ErrNotFound):
		return apierr.NotFound("user not found")
	case errors.Is(err, keycloak.ErrExists):
		return connect.NewError(connect.CodeAlreadyExists, errors.New("username or email already in use"))
	}
	return apierr.Unavailable("account directory: %s failed", op)
}

func (h *handler) ListUsers(ctx context.Context, _ *connect.Request[apiv1.ListUsersRequest]) (*connect.Response[apiv1.ListUsersResponse], error) {
	if _, err := auth.Require(ctx, auth.PermUserManage); err != nil {
		return nil, err
	}
	us, err := h.dir.ListUsers(ctx)
	if err != nil {
		return nil, h.dirErr(ctx, "list", err)
	}
	out := &apiv1.ListUsersResponse{}
	for _, u := range us {
		out.Users = append(out.Users, toAPI(u))
	}
	return connect.NewResponse(out), nil
}

func (h *handler) CreateUser(ctx context.Context, req *connect.Request[apiv1.CreateUserRequest]) (*connect.Response[apiv1.CreateUserResponse], error) {
	p, err := auth.Require(ctx, auth.PermUserManage)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	switch {
	case !usernameRe.MatchString(m.GetUsername()):
		return nil, apierr.InvalidArgument("username must match %s", usernameRe)
	case m.GetRole() != auth.RoleMember && m.GetRole() != auth.RoleViewer:
		return nil, apierr.InvalidArgument("role must be member or viewer")
	case len(m.GetPassword()) < minPassword:
		return nil, apierr.InvalidArgument("password must be at least %d characters", minPassword)
	}
	if a, err := mail.ParseAddress(m.GetEmail()); err != nil || a.Address != m.GetEmail() {
		return nil, apierr.InvalidArgument("a valid email is required (used for password reset)")
	}
	u, err := h.dir.CreateUser(ctx, m.GetUsername(), m.GetRole(), m.GetPassword(), m.GetEmail())
	if err != nil {
		h.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "user.create", Resource: "user/" + m.GetUsername(),
			Outcome: apiv1.AuditOutcome_AUDIT_OUTCOME_FAILURE, Reason: err.Error()})
		return nil, h.dirErr(ctx, "create", err)
	}
	h.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "user.create", Resource: "user/" + u.Username,
		Outcome: apiv1.AuditOutcome_AUDIT_OUTCOME_SUCCESS, Details: map[string]any{"role": u.Role, "subject": u.Subject}})
	return connect.NewResponse(&apiv1.CreateUserResponse{User: toAPI(u)}), nil
}

// target resolves username and refuses admin accounts.
func (h *handler) target(ctx context.Context, p *auth.Principal, username string) (string, error) {
	sub, err := h.dir.Resolve(ctx, username)
	if err != nil {
		return "", h.dirErr(ctx, "resolve", err)
	}
	if sub == p.Subject {
		return "", apierr.PermissionDenied("you cannot do this to your own account here")
	}
	role, err := h.dir.RoleOf(ctx, sub)
	if err != nil {
		return "", h.dirErr(ctx, "role lookup", err)
	}
	if role == auth.RoleAdmin {
		return "", apierr.PermissionDenied("admin accounts are managed in Keycloak, not here")
	}
	return sub, nil
}

func (h *handler) DeleteUser(ctx context.Context, req *connect.Request[apiv1.DeleteUserRequest]) (*connect.Response[apiv1.DeleteUserResponse], error) {
	p, err := auth.Require(ctx, auth.PermUserManage)
	if err != nil {
		return nil, err
	}
	sub, err := h.target(ctx, p, req.Msg.GetUsername())
	if err != nil {
		return nil, err
	}
	if _, err := h.dir.DeleteUser(ctx, req.Msg.GetUsername()); err != nil {
		return nil, h.dirErr(ctx, "delete", err)
	}
	// The account is gone; make sure it can no longer reach any robot.
	cascadeErr := ""
	if h.onDeleted != nil {
		if err := h.onDeleted(ctx, sub); err != nil {
			cascadeErr = err.Error()
		}
	}
	h.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "user.delete", Resource: "user/" + req.Msg.GetUsername(),
		Outcome: apiv1.AuditOutcome_AUDIT_OUTCOME_SUCCESS, Reason: req.Msg.GetReason(),
		Details: map[string]any{"subject": sub, "fleet_cascade_error": cascadeErr}})
	if cascadeErr != "" {
		return nil, apierr.Unavailable("account deleted, but releasing its robots failed: %s (retry DeleteUser is not possible; ask the fleet service log)", cascadeErr)
	}
	return connect.NewResponse(&apiv1.DeleteUserResponse{}), nil
}

func (h *handler) ResetPassword(ctx context.Context, req *connect.Request[apiv1.ResetPasswordRequest]) (*connect.Response[apiv1.ResetPasswordResponse], error) {
	p, err := auth.Require(ctx, auth.PermUserManage)
	if err != nil {
		return nil, err
	}
	if len(req.Msg.GetPassword()) < minPassword {
		return nil, apierr.InvalidArgument("password must be at least %d characters", minPassword)
	}
	if _, err := h.target(ctx, p, req.Msg.GetUsername()); err != nil {
		return nil, err
	}
	if err := h.dir.ResetPassword(ctx, req.Msg.GetUsername(), req.Msg.GetPassword(), req.Msg.GetTemporary()); err != nil {
		return nil, h.dirErr(ctx, "reset password", err)
	}
	h.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "user.reset_password", Resource: "user/" + req.Msg.GetUsername(),
		Outcome: apiv1.AuditOutcome_AUDIT_OUTCOME_SUCCESS, Details: map[string]any{"temporary": req.Msg.GetTemporary()}})
	return connect.NewResponse(&apiv1.ResetPasswordResponse{}), nil
}
