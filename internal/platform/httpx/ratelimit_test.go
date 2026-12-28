package httpx

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRateLimiterAllowsWithinBurst(t *testing.T) {
	rl := NewRateLimiter(LimiterConfig{Rate: 1, Burst: 2, TTL: time.Minute})
	assert.True(t, rl.Allow("a"), "first request should pass")
	assert.True(t, rl.Allow("a"), "second request should pass")
	assert.False(t, rl.Allow("a"), "third request exceeds the burst")
}

func TestRateLimiterIsolatesClients(t *testing.T) {
	rl := NewRateLimiter(LimiterConfig{Rate: 1, Burst: 1, TTL: time.Minute})
	require.True(t, rl.Allow("a"))
	require.False(t, rl.Allow("a"))
	assert.True(t, rl.Allow("b"), "a different client gets its own bucket")
}

func TestRateLimiterDisabledAlwaysAllows(t *testing.T) {
	rl := NewRateLimiter(LimiterConfig{}) // zero Rate/Burst disables limiting
	for i := 0; i < 100; i++ {
		require.True(t, rl.Allow("a"))
	}
}

func TestRateLimiterMiddlewareRejectsWith429(t *testing.T) {
	rl := NewRateLimiter(LimiterConfig{Rate: 1, Burst: 2, TTL: time.Minute})
	h := rl.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	call := func() int {
		req := httptest.NewRequest(http.MethodPost, "/v1/webhooks/paystack", nil)
		req.RemoteAddr = "203.0.113.9:5555"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	require.Equal(t, http.StatusOK, call())
	require.Equal(t, http.StatusOK, call())
	assert.Equal(t, http.StatusTooManyRequests, call())
}

func TestRateLimiterEvictsIdleClients(t *testing.T) {
	rl := NewRateLimiter(LimiterConfig{Rate: 1, Burst: 1, TTL: time.Minute})
	base := time.Unix(0, 0)
	rl.now = func() time.Time { return base }
	rl.Allow("old")

	// Jump past the TTL; the next Allow triggers a sweep that drops "old".
	rl.now = func() time.Time { return base.Add(2 * time.Minute) }
	rl.Allow("fresh")

	rl.mu.Lock()
	_, oldExists := rl.clients["old"]
	_, freshExists := rl.clients["fresh"]
	rl.mu.Unlock()

	assert.False(t, oldExists, "idle bucket should be evicted")
	assert.True(t, freshExists, "active bucket should be retained")
}

func TestClientKeyIgnoresXForwardedFor(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "198.51.100.7:4321"
	req.Header.Set("X-Forwarded-For", "1.2.3.4") // spoofable, must be ignored
	assert.Equal(t, "198.51.100.7", ClientKey(req))
}
