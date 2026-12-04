// "Forgot password" requests that wait for an admin's approval.

package users

import (
	"context"
	"errors"
	"net"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/internal/platform/apierr"
	"github.com/ansl/ground-control/backend/internal/platform/auditlog"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
	"github.com/ansl/ground-control/backend/internal/platform/keycloak"
)

// "Forgot password" through an admin:
// the user asks without signing in, an admin approves, and only then does
// Keycloak email a link to set a new password. Rejecting changes nothing.
// The GCS never handles the new password.

// resetLinkLifespan: how long the emailed link works.
const resetLinkLifespan = time.Hour

// resetMinLatency pads every RequestPasswordReset answer (see there).
const resetMinLatency = 400 * time.Millisecond

// resetStore persists requests (table fleet.password_reset_requests).
type resetStore struct{ db *pgxpool.Pool }

const resetCols = `request_id::text, username, email, status, requested_at, decided_by, decided_at, reason`

func scanReset(row pgx.Row) (*apiv1.PasswordResetRequest, error) {
	var (
		r         apiv1.PasswordResetRequest
		status    int16
		requested time.Time
		decided   *time.Time
	)
	if err := row.Scan(&r.RequestId, &r.Username, &r.Email, &status, &requested, &r.DecidedBy, &decided, &r.Reason); err != nil {
		return nil, err
	}
	r.Status, r.RequestedAt = apiv1.PasswordResetStatus(status), timestamppb.New(requested)
	if decided != nil {
		r.DecidedAt = timestamppb.New(*decided)
	}
	return &r, nil
}

// open records a pending request unless one is already open for subject.
func (s *resetStore) open(ctx context.Context, username, subject, email, ip string) (created bool, err error) {
	tag, err := s.db.Exec(ctx, `INSERT INTO fleet.password_reset_requests (request_id, username, subject, email, requester_ip)
		VALUES ($1,$2,$3,$4,$5) ON CONFLICT (subject) WHERE status = 1 DO NOTHING`, uuid.New(), username, subject, email, ip)
	return err == nil && tag.RowsAffected() == 1, err
}

func (s *resetStore) list(ctx context.Context, includeDecided bool) ([]*apiv1.PasswordResetRequest, error) {
	q := `SELECT ` + resetCols + ` FROM fleet.password_reset_requests WHERE status = 1`
	if includeDecided {
		q += ` OR requested_at > now() - interval '7 days'`
	}
	rows, err := s.db.Query(ctx, q+` ORDER BY requested_at DESC LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*apiv1.PasswordResetRequest
	for rows.Next() {
		r, err := scanReset(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

var errAlreadyDecided = errors.New("request already decided")

// decide moves a pending request to approved/rejected; returns it and the
// account subject. Only one admin wins a race.
func (s *resetStore) decide(ctx context.Context, id string, approve bool, by, reason string) (*apiv1.PasswordResetRequest, string, error) {
	uid, err := uuid.Parse(id)
	if err != nil {
		return nil, "", errNotFoundReq
	}
	status := int16(apiv1.PasswordResetStatus_PASSWORD_RESET_STATUS_REJECTED)
	if approve {
		status = int16(apiv1.PasswordResetStatus_PASSWORD_RESET_STATUS_APPROVED)
	}
	var subject string
	row := s.db.QueryRow(ctx, `UPDATE fleet.password_reset_requests SET status=$2, decided_by=$3, decided_at=now(), reason=$4
		WHERE request_id=$1 AND status=1 RETURNING `+resetCols+`, subject`, uid, status, by, reason)
	var (
		r         apiv1.PasswordResetRequest
		st        int16
		requested time.Time
		decided   *time.Time
	)
	err = row.Scan(&r.RequestId, &r.Username, &r.Email, &st, &requested, &r.DecidedBy, &decided, &r.Reason, &subject)
	if errors.Is(err, pgx.ErrNoRows) {
		var exists bool
		_ = s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM fleet.password_reset_requests WHERE request_id=$1)`, uid).Scan(&exists)
		if exists {
			return nil, "", errAlreadyDecided
		}
		return nil, "", errNotFoundReq
	}
	if err != nil {
		return nil, "", err
	}
	r.Status, r.RequestedAt = apiv1.PasswordResetStatus(st), timestamppb.New(requested)
	if decided != nil {
		r.DecidedAt = timestamppb.New(*decided)
	}
	return &r, subject, nil
}

// reopen puts an approved request back to pending (the email could not be sent).
func (s *resetStore) reopen(ctx context.Context, id string) {
	_, _ = s.db.Exec(ctx, `UPDATE fleet.password_reset_requests SET status=1, decided_by='', decided_at=NULL, reason='' WHERE request_id=$1`, uuid.MustParse(id))
}

var errNotFoundReq = errors.New("no such request")

func clientIP(h interface{ Get(string) string }, peer string) string {
	if xff := h.Get("X-Forwarded-For"); xff != "" {
		return strings.TrimSpace(strings.Split(xff, ",")[0])
	}
	if host, _, err := net.SplitHostPort(peer); err == nil {
		return host
	}
	return peer
}

// RequestPasswordReset is public (auth.PublicPasswordResetProcedure). It
// answers identically whatever happens, so it reveals nothing about which
// accounts exist; only member/viewer accounts with an email get a request.
func (h *handler) RequestPasswordReset(ctx context.Context, req *connect.Request[apiv1.RequestPasswordResetRequest]) (*connect.Response[apiv1.RequestPasswordResetResponse], error) {
	ok := connect.NewResponse(&apiv1.RequestPasswordResetResponse{})
	name := strings.ToLower(strings.TrimSpace(req.Msg.GetUsername()))
	if !usernameRe.MatchString(name) || h.resets == nil {
		return ok, nil
	}
	ip := clientIP(req.Header(), req.Peer().Addr)
	// Every answer takes at least resetMinLatency, so timing does not tell
	// whether the account exists.
	defer func(t0 time.Time) { time.Sleep(time.Until(t0.Add(resetMinLatency))) }(time.Now())
	func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		sub, err := h.dir.Resolve(ctx, name)
		if err != nil {
			return
		}
		u, err := h.dir.UserBySubject(ctx, sub)
		if err != nil || (u.Role != auth.RoleMember && u.Role != auth.RoleViewer) || u.Email == "" {
			return
		}
		created, err := h.resets.open(ctx, u.Username, sub, u.Email, ip)
		if err != nil {
			h.log.Error("store password reset request", "err", err)
			return
		}
		if created {
			h.audit.Record(ctx, auditlog.Entry{Actor: "anonymous:" + ip, Action: "user.reset_request", Resource: "user/" + u.Username,
				Outcome: apiv1.AuditOutcome_AUDIT_OUTCOME_SUCCESS, Details: map[string]any{"subject": sub}})
		}
	}()
	return ok, nil
}

func (h *handler) ListPasswordResetRequests(ctx context.Context, req *connect.Request[apiv1.ListPasswordResetRequestsRequest]) (*connect.Response[apiv1.ListPasswordResetRequestsResponse], error) {
	if _, err := auth.Require(ctx, auth.PermUserManage); err != nil {
		return nil, err
	}
	if h.resets == nil {
		return nil, apierr.Unavailable("password reset requests need the database")
	}
	rs, err := h.resets.list(ctx, req.Msg.GetIncludeDecided())
	if err != nil {
		return nil, apierr.Internal(ctx, h.log, "list reset requests", err)
	}
	return connect.NewResponse(&apiv1.ListPasswordResetRequestsResponse{Requests: rs}), nil
}

func (h *handler) DecidePasswordReset(ctx context.Context, req *connect.Request[apiv1.DecidePasswordResetRequest]) (*connect.Response[apiv1.DecidePasswordResetResponse], error) {
	p, err := auth.Require(ctx, auth.PermUserManage)
	if err != nil {
		return nil, err
	}
	if h.resets == nil {
		return nil, apierr.Unavailable("password reset requests need the database")
	}
	m := req.Msg
	r, subject, err := h.resets.decide(ctx, m.GetRequestId(), m.GetApprove(), p.ActorID(), strings.TrimSpace(m.GetReason()))
	switch {
	case errors.Is(err, errNotFoundReq):
		return nil, apierr.NotFound("password reset request not found")
	case errors.Is(err, errAlreadyDecided):
		return nil, apierr.FailedPrecondition("this request was already decided")
	case err != nil:
		return nil, apierr.Internal(ctx, h.log, "decide reset request", err)
	}
	action := "user.reset_reject"
	if m.GetApprove() {
		action = "user.reset_approve"
		if err := h.dir.SendUpdatePasswordEmail(ctx, subject, resetLinkLifespan); err != nil {
			h.resets.reopen(context.WithoutCancel(ctx), r.GetRequestId())
			if errors.Is(err, keycloak.ErrNotFound) {
				return nil, apierr.NotFound("the account no longer exists")
			}
			return nil, apierr.Unavailable("could not send the reset email (check SMTP); the request is still pending")
		}
	}
	h.audit.Record(ctx, auditlog.Entry{Principal: p, Action: action, Resource: "user/" + r.GetUsername(), Reason: r.GetReason(),
		Outcome: apiv1.AuditOutcome_AUDIT_OUTCOME_SUCCESS, Details: map[string]any{"request_id": r.GetRequestId()}})
	return connect.NewResponse(&apiv1.DecidePasswordResetResponse{Request: r}), nil
}
