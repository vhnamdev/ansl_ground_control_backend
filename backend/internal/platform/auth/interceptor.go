// Connect interceptor that authenticates every request and puts the
// principal in the context.

package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"connectrpc.com/connect"
)

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

// PublicPasswordResetProcedure is callable without a token so a locked-out
// user can ask an admin for help. A token, if sent, is still verified.
const PublicPasswordResetProcedure = "/orgcs.api.v1.UserService/RequestPasswordReset"

const PublicEnrollmentProcedure = "/orgcs.api.v1.EnrollmentService/Enroll"

// Interceptor authenticates every Connect RPC and stores the Principal in the
// request context. Only the explicitly listed bootstrap RPCs are anonymous;
// health/metrics endpoints are plain HTTP handlers outside Connect.
type Interceptor struct {
	verifier Verifier
}

// NewInterceptor returns a Connect interceptor backed by v.
func NewInterceptor(v Verifier) *Interceptor { return &Interceptor{verifier: v} }

func (i *Interceptor) authenticate(ctx context.Context, h http.Header) (context.Context, error) {
	raw, ok := bearer(h.Get("Authorization"))
	if !ok {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("missing bearer token"))
	}
	p, err := i.verifier.Verify(ctx, raw)
	if err != nil {
		return nil, connect.NewError(connect.CodeUnauthenticated, err)
	}
	return WithPrincipal(ctx, p), nil
}

// WrapUnary implements connect.Interceptor.
func (i *Interceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		if req.Spec().IsClient {
			return next(ctx, req)
		}
		if (req.Spec().Procedure == PublicPasswordResetProcedure || req.Spec().Procedure == PublicEnrollmentProcedure) && req.Header().Get("Authorization") == "" {
			return next(ctx, req)
		}
		ctx, err := i.authenticate(ctx, req.Header())
		if err != nil {
			return nil, err
		}
		return next(ctx, req)
	}
}

// WrapStreamingClient implements connect.Interceptor (no-op server side).
func (i *Interceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

// WrapStreamingHandler implements connect.Interceptor.
func (i *Interceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		ctx, err := i.authenticate(ctx, conn.RequestHeader())
		if err != nil {
			return err
		}
		expiry := FromContext(ctx).ExpiresAt
		if !expiry.IsZero() {
			var cancel context.CancelFunc
			ctx, cancel = context.WithDeadline(ctx, expiry)
			defer cancel()
		}
		if !expiry.IsZero() {
			conn = &expiringStream{StreamingHandlerConn: conn, expiry: expiry}
		}
		err = next(ctx, conn)
		if !expiry.IsZero() && !time.Now().Before(expiry) {
			return connect.NewError(connect.CodeUnauthenticated, errors.New("access token expired; reconnect with a refreshed token"))
		}
		return err
	}
}

func bearer(h string) (string, bool) {
	scheme, tok, ok := strings.Cut(h, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(tok) == "" {
		return "", false
	}
	return strings.TrimSpace(tok), true
}

// Require returns the principal if it holds perm, or a PermissionDenied error.
// Handlers call this first; it also covers the (impossible in practice) case
// of a missing principal.
func Require(ctx context.Context, perm Permission) (*Principal, error) {
	p := FromContext(ctx)
	if p == nil {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("no principal"))
	}
	if !p.Has(perm) {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("missing permission "+string(perm)))
	}
	return p, nil
}

// Deadline cancellation also wakes idle handlers; this guard prevents a ready
// event winning a select race and being handed off after token expiry.
type expiringStream struct {
	connect.StreamingHandlerConn
	expiry time.Time
}

func (s *expiringStream) Send(message any) error {
	if !time.Now().Before(s.expiry) {
		return connect.NewError(connect.CodeUnauthenticated, errors.New("access token expired"))
	}
	return s.StreamingHandlerConn.Send(message)
}
