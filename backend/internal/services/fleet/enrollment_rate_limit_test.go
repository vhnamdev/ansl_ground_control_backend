package fleet

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ansl/ground-control/backend/internal/platform/ratelimit"
)

func TestEnrollmentRPCRateLimitedPerIP(t *testing.T) {
	called := 0
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called++
		w.WriteHeader(http.StatusOK)
	})
	h := ratelimit.New(ratelimit.Config{RPS: 1, Burst: 1}).Middleware(next)
	request := func(ip string) int {
		r := httptest.NewRequest(http.MethodPost, "/orgcs.api.v1.EnrollmentService/Enroll", nil)
		r.RemoteAddr = ip + ":1234"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if got := request("203.0.113.1"); got != http.StatusOK {
		t.Fatalf("first request = %d", got)
	}
	if got := request("203.0.113.1"); got != http.StatusTooManyRequests {
		t.Fatalf("same IP second request = %d", got)
	}
	if got := request("203.0.113.2"); got != http.StatusOK {
		t.Fatalf("other IP request = %d", got)
	}
	if called != 2 {
		t.Fatalf("downstream called %d times", called)
	}
}
