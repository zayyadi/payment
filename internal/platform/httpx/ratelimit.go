package httpx

import (
	"net"
	"net/http"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// LimiterConfig configures a RateLimiter.
type LimiterConfig struct {
	// Rate is the sustained number of requests per second allowed per client.
	Rate rate.Limit
	// Burst is how many requests a client may make back-to-back before the
	// bucket empties. It is also the bucket's capacity.
	Burst int
	// TTL is how long an idle client's bucket is retained. Older buckets are
	// evicted so memory stays bounded under a large or hostile client set.
	TTL time.Duration
}

// RateLimiter is a per-client token-bucket limiter, safe for concurrent use.
//
// Why it exists: AGENTS.md §9.9 requires unauthenticated endpoints to be rate
// limited. The only unauthenticated write path in v1 is the Paystack webhook
// (POST /v1/webhooks/paystack), so it is wrapped with this limiter. Each client
// gets an independent bucket; one client exhausting its budget cannot starve
// another.
//
// The limiter is deliberately in-process. For a single-instance v1 that is
// sufficient and has no operational cost (no Redis). When we scale horizontally
// the same Middleware seam is kept and the backing store can be swapped
// (see docs/ROADMAP.md §4.5).
type RateLimiter struct {
	cfg LimiterConfig

	mu      sync.Mutex
	clients map[string]*clientBucket
	now     func() time.Time // injectable in tests
	lastGC  time.Time
}

// clientBucket is one client's token bucket plus the time it was last used.
type clientBucket struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

// NewRateLimiter builds a limiter. A non-positive Rate or Burst disables
// limiting entirely (Allow always returns true), which keeps tests and local
// runs simple. TTL defaults to 10 minutes when unset.
func NewRateLimiter(cfg LimiterConfig) *RateLimiter {
	if cfg.TTL <= 0 {
		cfg.TTL = 10 * time.Minute
	}
	return &RateLimiter{
		cfg:     cfg,
		clients: make(map[string]*clientBucket),
		now:     time.Now,
	}
}

// Allow reports whether the client identified by key may proceed. It consumes
// one token from the client's bucket.
func (rl *RateLimiter) Allow(key string) bool {
	if rl.cfg.Rate <= 0 || rl.cfg.Burst <= 0 {
		return true
	}

	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := rl.now()
	b, ok := rl.clients[key]
	if !ok {
		b = &clientBucket{limiter: rate.NewLimiter(rl.cfg.Rate, rl.cfg.Burst)}
		rl.clients[key] = b
	}
	b.lastSeen = now

	allowed := b.limiter.AllowN(now, 1)
	rl.gcLocked(now)
	return allowed
}

// gcLocked evicts buckets that have been idle longer than TTL. It runs at most
// once per TTL so the hot path stays cheap. Callers must hold rl.mu.
func (rl *RateLimiter) gcLocked(now time.Time) {
	if now.Sub(rl.lastGC) < rl.cfg.TTL {
		return
	}
	rl.lastGC = now
	for k, b := range rl.clients {
		if now.Sub(b.lastSeen) > rl.cfg.TTL {
			delete(rl.clients, k)
		}
	}
}

// Middleware adapts the limiter to an httpx.Middleware. Requests over budget
// receive 429 Too Many Requests with a Retry-After hint.
func (rl *RateLimiter) Middleware() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !rl.Allow(ClientKey(r)) {
				w.Header().Set("Retry-After", "1")
				WriteError(w, http.StatusTooManyRequests, "rate_limited")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ClientKey derives the rate-limit bucket key for a request: the client IP from
// the connection. We intentionally do NOT trust X-Forwarded-For for keying,
// because a client can spoof it to rotate buckets and defeat the limit. When a
// trusted reverse proxy is introduced it should terminate the connection (so
// RemoteAddr is the real client) or the keying strategy should be revisited.
func ClientKey(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
