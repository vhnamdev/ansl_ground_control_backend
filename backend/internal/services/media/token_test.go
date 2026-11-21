package media

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestViewerTokenIsSubscribeOnlyAndScoped(t *testing.T) {
	now := time.Now()
	tok, exp, err := signToken("key", "secret-secret-secret-secret-secret", "user:u1", "U", VideoGrant{
		Room: Room("ugv-001", "front"), RoomJoin: true, CanSubscribe: true,
	}, 10*time.Minute, now)
	if err != nil {
		t.Fatal(err)
	}
	var c liveKitClaims
	parsed, err := jwt.ParseWithClaims(tok, &c, func(*jwt.Token) (any, error) { return []byte("secret-secret-secret-secret-secret"), nil },
		jwt.WithValidMethods([]string{"HS256"}))
	if err != nil || !parsed.Valid {
		t.Fatalf("token invalid: %v", err)
	}
	if c.Issuer != "key" || c.Subject != "user:u1" {
		t.Fatalf("iss/sub = %s/%s", c.Issuer, c.Subject)
	}
	if c.Video.Room != "cam-ugv-001-front" || c.Video.CanPublish || !c.Video.CanSubscribe {
		t.Fatalf("grant = %+v", c.Video)
	}
	if !c.ExpiresAt.Time.Equal(exp.Truncate(time.Second)) && c.ExpiresAt.Time.Sub(exp) > time.Second {
		t.Fatalf("exp mismatch")
	}
	if _, _, err := signToken("", "", "x", "x", VideoGrant{}, time.Minute, now); err == nil {
		t.Fatal("missing credentials must fail")
	}
}
