// Package ratelimit throttles API clients per source IP before any request
// reaches authentication or a service handler.
//
// Two limits apply to each client IP:
//   - a token bucket on request starts (RPS sustained, Burst peak), and
//   - a cap on requests in flight at once, which bounds long-lived
//     server-streaming RPCs (WatchFleet, StreamTelemetry, ...).
//
// A rejected request gets HTTP 429 with a Connect error body
// (code "resource_exhausted") and a Retry-After header, so browser clients
// see a normal ConnectError.
//
// The client IP is the TCP peer, unless the peer is a trusted proxy (the Caddy
// gateway); then it is the right-most untrusted address in X-Forwarded-For.
// Only trusted peers may set that header, so clients cannot spoof their IP.
package ratelimit

import (
	"math"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"golang.org/x/time/rate"
)

var rejected = promauto.NewCounterVec(prometheus.CounterOpts{
	Namespace: "orgcs",
	Name:      "http_rate_limited_total",
	Help:      "API requests rejected by the per-IP rate limiter, by reason (rate|concurrency).",
}, []string{"reason"})

// Config controls the limiter. RPS <= 0 disables rate limiting;
// MaxInFlight <= 0 disables the concurrency cap.
type Config struct {
	RPS         float64
	Burst       int
	MaxInFlight int
	// TrustedProxies may set X-Forwarded-For.
	TrustedProxies []netip.Prefix
	// Exempt paths (exact match), e.g. health probes and /metrics.
	Exempt []string
	// IdleTTL drops per-IP state unused for this long (default 10 min).
	IdleTTL time.Duration
}

// Enabled reports whether any limit is active.
func (c Config) Enabled() bool { return c.RPS > 0 || c.MaxInFlight > 0 }

// ParsePrefixes parses CIDRs or bare IPs ("10.0.0.0/8", "127.0.0.1").
func ParsePrefixes(items []string) ([]netip.Prefix, error) {
	out := make([]netip.Prefix, 0, len(items))
	for _, s := range items {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if !strings.Contains(s, "/") {
			a, err := netip.ParseAddr(s)
			if err != nil {
				return nil, err
			}
			out = append(out, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return nil, err
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

type client struct {
	bucket   *rate.Limiter
	inFlight int
	lastSeen time.Time
}

// Limiter holds per-IP state.
type Limiter struct {
	cfg    Config
	exempt map[string]bool
	now    func() time.Time

	mu       sync.Mutex
	clients  map[netip.Addr]*client
	lastGC   time.Time
	gcPeriod time.Duration
}

// New returns a limiter for cfg.
func New(cfg Config) *Limiter {
	if cfg.IdleTTL <= 0 {
		cfg.IdleTTL = 10 * time.Minute
	}
	if cfg.RPS > 0 && cfg.Burst < 1 {
		cfg.Burst = int(math.Ceil(cfg.RPS))
	}
	ex := make(map[string]bool, len(cfg.Exempt))
	for _, p := range cfg.Exempt {
		ex[p] = true
	}
	return &Limiter{
		cfg: cfg, exempt: ex, now: time.Now,
		clients: map[netip.Addr]*client{}, gcPeriod: time.Minute,
	}
}

// Middleware wraps next with the limits. A disabled config returns next.
func (l *Limiter) Middleware(next http.Handler) http.Handler {
	if !l.cfg.Enabled() {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// CORS preflights carry no credentials and are answered before the
		// mux; never throttle them or the browser reports a CORS error.
		if l.exempt[r.URL.Path] || r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		ip := l.ClientIP(r)
		release, retry, reason := l.acquire(ip)
		if reason != "" {
			rejected.WithLabelValues(reason).Inc()
			tooMany(w, retry, reason)
			return
		}
		defer release()
		next.ServeHTTP(w, r)
	})
}

// acquire admits a request from ip. On rejection it returns the reason and
// how long the client should wait.
func (l *Limiter) acquire(ip netip.Addr) (release func(), retry time.Duration, reason string) {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.gcLocked(now)

	c := l.clients[ip]
	if c == nil {
		c = &client{}
		if l.cfg.RPS > 0 {
			c.bucket = rate.NewLimiter(rate.Limit(l.cfg.RPS), l.cfg.Burst)
		}
		l.clients[ip] = c
	}
	c.lastSeen = now
	if l.cfg.MaxInFlight > 0 && c.inFlight >= l.cfg.MaxInFlight {
		return nil, time.Second, "concurrency"
	}
	if c.bucket != nil {
		res := c.bucket.ReserveN(now, 1)
		if d := res.DelayFrom(now); d > 0 {
			res.CancelAt(now)
			return nil, d, "rate"
		}
	}
	c.inFlight++
	return func() {
		l.mu.Lock()
		c.inFlight--
		c.lastSeen = l.now()
		l.mu.Unlock()
	}, 0, ""
}

// gcLocked drops idle clients. A client with requests in flight is kept.
func (l *Limiter) gcLocked(now time.Time) {
	if now.Sub(l.lastGC) < l.gcPeriod {
		return
	}
	l.lastGC = now
	for ip, c := range l.clients {
		if c.inFlight == 0 && now.Sub(c.lastSeen) > l.cfg.IdleTTL {
			delete(l.clients, ip)
		}
	}
}

// ClientIP returns the address the limits are keyed on.
func (l *Limiter) ClientIP(r *http.Request) netip.Addr {
	peer := remoteAddr(r.RemoteAddr)
	if !l.trusted(peer) {
		return peer
	}
	// Walk X-Forwarded-For from the right: the right-most entry was added by
	// the proxy closest to us; skip proxies we trust.
	var hops []string
	for _, h := range r.Header.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(h, ",")...)
	}
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break // malformed: stop at the last address we could trust
		}
		a = a.Unmap()
		if !l.trusted(a) {
			return a
		}
		peer = a
	}
	return peer
}

func (l *Limiter) trusted(a netip.Addr) bool {
	for _, p := range l.cfg.TrustedProxies {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

func remoteAddr(s string) netip.Addr {
	host, _, err := net.SplitHostPort(s)
	if err != nil {
		host = s
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return netip.IPv4Unspecified()
	}
	return a.Unmap()
}

func tooMany(w http.ResponseWriter, retry time.Duration, reason string) {
	secs := int(math.Ceil(retry.Seconds()))
	if secs < 1 {
		secs = 1
	}
	msg := "rate limit exceeded, retry later"
	if reason == "concurrency" {
		msg = "too many concurrent requests from this address"
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusTooManyRequests)
	_, _ = w.Write([]byte(`{"code":"resource_exhausted","message":"` + msg + `"}`))
}
