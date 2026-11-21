package auth

import (
	"context"
	"net/http"
	"testing"

	"connectrpc.com/connect"
)

// Exactly one RPC may be called without a token: the password-reset request
// (the caller has forgotten their password). Everything else stays closed.
func TestOnlyPasswordResetRequestIsPublic(t *testing.T) {
	i := NewInterceptor(DevVerifier{})
	call := func(procedure, authz string) (ok bool, hasPrincipal bool) {
		var seen *Principal
		next := connect.UnaryFunc(func(ctx context.Context, _ connect.AnyRequest) (connect.AnyResponse, error) {
			seen = FromContext(ctx)
			return nil, nil
		})
		req := &fakeReq{procedure: procedure, header: http.Header{}}
		if authz != "" {
			req.header.Set("Authorization", authz)
		}
		_, err := i.WrapUnary(next)(context.Background(), req)
		return err == nil, seen != nil
	}
	if ok, p := call(PublicPasswordResetProcedure, ""); !ok || p {
		t.Fatalf("public reset request without token: ok=%v principal=%v", ok, p)
	}
	if ok, _ := call(PublicPasswordResetProcedure, "Bearer garbage"); ok {
		t.Fatal("a bad token on the public RPC must still be refused")
	}
	for _, proc := range []string{"/orgcs.api.v1.UserService/ResetPassword", "/orgcs.api.v1.UserService/DecidePasswordReset",
		"/orgcs.api.v1.FleetService/ListRobots", "/orgcs.api.v1.UserService/RequestPasswordResetX"} {
		if ok, _ := call(proc, ""); ok {
			t.Errorf("%s allowed without a token", proc)
		}
	}
}

type fakeReq struct {
	connect.AnyRequest
	procedure string
	header    http.Header
}

func (r *fakeReq) Spec() connect.Spec  { return connect.Spec{Procedure: r.procedure} }
func (r *fakeReq) Header() http.Header { return r.header }
func (r *fakeReq) Peer() connect.Peer  { return connect.Peer{} }
func (r *fakeReq) HTTPMethod() string  { return http.MethodPost }
func (r *fakeReq) Any() any            { return nil }
