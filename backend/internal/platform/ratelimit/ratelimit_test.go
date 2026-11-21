package ratelimit

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync"
	"testing"
	"time"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func newTest(t *testing.T, cfg Config) (*Limiter, *clock) {
	t.Helper()
	l := New(cfg)
	c := &clock{t: time.Unix(1_700_000_000, 0)}
	l.now = c.now
	return l, c
}

func req(remote string, xff ...string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/orgcs.api.v1.FleetService/ListRobots", nil)
	r.RemoteAddr = remote
	for _, h := range xff {
		r.Header.Add("X-Forwarded-For", h)
	}
	return r
}

func do(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

var ok = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

func TestBurstThenRefill(t *testing.T) {
	l, c := newTest(t, Config{RPS: 2, Burst: 3})
	h := l.Middleware(ok)
	for i := range 3 {
		if w := do(h, req("203.0.113.7:1000")); w.Code != http.StatusOK {
			t.Fatalf("request %d: got %d, want 200 within burst", i, w.Code)
		}
	}
	w := do(h, req("203.0.113.7:1000"))
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("over burst: got %d, want 429", w.Code)
	}
	if w.Header().Get("Retry-After") == "" || w.Body.String() == "" {
		t.Fatalf("429 must carry Retry-After and a Connect error body, got %q %q", w.Header(), w.Body)
	}
	// Another client is unaffected.
	if w := do(h, req("203.0.113.8:1000")); w.Code != http.StatusOK {
		t.Fatalf("other IP: got %d, want 200", w.Code)
	}
	c.add(500 * time.Millisecond) // 2 rps -> one token back
	if w := do(h, req("203.0.113.7:1000")); w.Code != http.StatusOK {
		t.Fatalf("after refill: got %d, want 200", w.Code)
	}
}

func TestRejectedRequestDoesNotConsumeTokens(t *testing.T) {
	l, c := newTest(t, Config{RPS: 1, Burst: 1})
	h := l.Middleware(ok)
	do(h, req("203.0.113.7:1"))
	for range 10 { // hammering while empty must not push the refill further out
		do(h, req("203.0.113.7:1"))
	}
	c.add(time.Second)
	if w := do(h, req("203.0.113.7:1")); w.Code != http.StatusOK {
		t.Fatalf("got %d after 1s, want 200", w.Code)
	}
}

func TestConcurrencyCap(t *testing.T) {
	l, _ := newTest(t, Config{MaxInFlight: 2})
	block := make(chan struct{})
	started := make(chan struct{}, 2)
	h := l.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		started <- struct{}{}
		<-block
	}))
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); do(h, req("203.0.113.7:1")) }()
	}
	<-started
	<-started
	if w := do(h, req("203.0.113.7:1")); w.Code != http.StatusTooManyRequests {
		t.Fatalf("third concurrent: got %d, want 429", w.Code)
	}
	close(block)
	wg.Wait()
	if w := do(l.Middleware(ok), req("203.0.113.7:1")); w.Code != http.StatusOK {
		t.Fatalf("after streams closed: got %d, want 200", w.Code)
	}
}

func TestExemptAndPreflight(t *testing.T) {
	l, _ := newTest(t, Config{RPS: 1, Burst: 1, Exempt: []string{"/healthz"}})
	h := l.Middleware(ok)
	do(h, req("203.0.113.7:1")) // drain
	r := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	r.RemoteAddr = "203.0.113.7:1"
	if w := do(h, r); w.Code != http.StatusOK {
		t.Fatalf("exempt path: got %d", w.Code)
	}
	p := req("203.0.113.7:1")
	p.Method = http.MethodOptions
	if w := do(h, p); w.Code != http.StatusOK {
		t.Fatalf("preflight: got %d", w.Code)
	}
}

func TestClientIP(t *testing.T) {
	trusted, err := ParsePrefixes([]string{"172.16.0.0/12", "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	l := New(Config{RPS: 1, TrustedProxies: trusted})
	cases := []struct {
		name   string
		remote string
		xff    []string
		want   string
	}{
		{"direct client ignores XFF", "203.0.113.7:1", []string{"1.2.3.4"}, "203.0.113.7"},
		{"via gateway", "172.18.0.5:1", []string{"198.51.100.9"}, "198.51.100.9"},
		{"spoofed left entry ignored", "172.18.0.5:1", []string{"6.6.6.6, 198.51.100.9"}, "198.51.100.9"},
		{"multiple headers", "172.18.0.5:1", []string{"6.6.6.6", "198.51.100.9"}, "198.51.100.9"},
		{"chain of trusted proxies", "127.0.0.1:1", []string{"198.51.100.9, 172.18.0.5"}, "198.51.100.9"},
		{"gateway without XFF", "172.18.0.5:1", nil, "172.18.0.5"},
		{"garbage XFF falls back to proxy", "172.18.0.5:1", []string{"not-an-ip"}, "172.18.0.5"},
		{"ipv4-mapped", "[::ffff:203.0.113.7]:1", nil, "203.0.113.7"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := l.ClientIP(req(tc.remote, tc.xff...))
			if got != netip.MustParseAddr(tc.want) {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestIdleClientsAreDropped(t *testing.T) {
	l, c := newTest(t, Config{RPS: 1, IdleTTL: time.Minute})
	h := l.Middleware(ok)
	do(h, req("203.0.113.7:1"))
	c.add(2 * time.Minute)
	do(h, req("203.0.113.8:1")) // triggers GC
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.clients[netip.MustParseAddr("203.0.113.7")]; ok {
		t.Fatal("idle client not evicted")
	}
}

func TestDisabledIsPassthrough(t *testing.T) {
	l := New(Config{})
	h := l.Middleware(ok)
	for range 100 {
		if w := do(h, req("203.0.113.7:1")); w.Code != http.StatusOK {
			t.Fatal("disabled limiter rejected a request")
		}
	}
}
