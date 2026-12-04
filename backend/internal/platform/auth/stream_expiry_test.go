package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect"
	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/gen/orgcs/api/v1/apiv1connect"
	"github.com/golang-jwt/jwt/v5"
)

type expirySource struct {
	apiv1connect.UnimplementedTelemetryServiceHandler
}

func (*expirySource) WatchTelemetry(ctx context.Context, _ *connect.Request[apiv1.WatchTelemetryRequest], stream *connect.ServerStream[apiv1.WatchTelemetryResponse]) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := stream.Send(&apiv1.WatchTelemetryResponse{}); err != nil {
				return err
			}
		}
	}
}

func TestOIDCStreamEndsAtTokenExpiry(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	jwks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]any{"kty": "RSA", "kid": "test", "alg": "RS256", "use": "sig", "n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())}}})
	}))
	defer jwks.Close()
	expiry := time.Now().Add(2 * time.Second).Truncate(time.Second)
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"iss": jwks.URL, "sub": "viewer", "azp": "orgcs-web", "exp": expiry.Unix(), "realm_access": map[string]any{"roles": []string{"viewer"}}})
	token.Header["kid"] = "test"
	raw, err := token.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	verifier := NewOIDCVerifier(context.Background(), jwks.URL, jwks.URL, "orgcs-web")
	p, err := verifier.Verify(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	if !p.ExpiresAt.Equal(expiry) {
		t.Fatalf("expiry lost: %v, want %v", p.ExpiresAt, expiry)
	}
	_, handler := apiv1connect.NewTelemetryServiceHandler(&expirySource{}, connect.WithInterceptors(NewInterceptor(verifier)))
	server := httptest.NewServer(handler)
	defer server.Close()
	client := apiv1connect.NewTelemetryServiceClient(http.DefaultClient, server.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req := connect.NewRequest(&apiv1.WatchTelemetryRequest{})
	req.Header().Set("Authorization", "Bearer "+raw)
	stream, err := client.WatchTelemetry(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	count := 0
	for stream.Receive() {
		count++
		if time.Now().After(expiry.Add(300 * time.Millisecond)) {
			t.Fatal("stream survived JWT expiry")
		}
	}
	if count == 0 {
		t.Fatal("valid stream never delivered data")
	}
	if connect.CodeOf(stream.Err()) != connect.CodeUnauthenticated {
		t.Fatalf("expiry should request renewed authentication: %v", stream.Err())
	}
	if time.Now().After(expiry.Add(time.Second)) {
		t.Fatal("expiry was not enforced promptly")
	}
	// The same expired JWT must not establish another stream.
	retryReq := connect.NewRequest(&apiv1.WatchTelemetryRequest{})
	retryReq.Header().Set("Authorization", "Bearer "+raw)
	retry, retryErr := client.WatchTelemetry(context.Background(), retryReq)
	if retryErr == nil {
		_ = retry.Receive()
		retryErr = retry.Err()
		_ = retry.Close()
	}
	if connect.CodeOf(retryErr) != connect.CodeUnauthenticated {
		t.Fatalf("expired JWT reopened: %v", retryErr)
	}
	token.Claims.(jwt.MapClaims)["exp"] = time.Now().Add(time.Minute).Unix()
	refreshed, err := token.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	retryReq = connect.NewRequest(&apiv1.WatchTelemetryRequest{})
	retryReq.Header().Set("Authorization", "Bearer "+refreshed)
	renewed, err := client.WatchTelemetry(ctx, retryReq)
	if err != nil {
		t.Fatal(err)
	}
	if !renewed.Receive() {
		t.Fatalf("valid renewed JWT did not reconnect: %v", renewed.Err())
	}
	_ = renewed.Close()

}
