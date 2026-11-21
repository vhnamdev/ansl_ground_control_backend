package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"connectrpc.com/connect"
)

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

// PublicPasswordResetProcedure is the only RPC callable without a token: a
// user who forgot the password asks an admin for a reset (it stores a
// request, nothing more). A token, if sent, is still verified.
const PublicPasswordResetProcedure = "/orgcs.api.v1.UserService/RequestPasswordReset"

// Interceptor authenticates every Connect RPC and stores the Principal in the
// request context. The only anonymous RPC is PublicPasswordResetProcedure;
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
		if req.Spec().Procedure == PublicPasswordResetProcedure && req.Header().Get("Authorization") == "" {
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
		return next(ctx, conn)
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
