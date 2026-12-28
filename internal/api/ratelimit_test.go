package api

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"payments/internal/identity"
	"payments/internal/ledger"
	"payments/internal/payments"
	"payments/internal/platform/httpx"
)

// handlerWithLimiter builds the real router with a webhook rate limiter
// attached, reusing the in-memory fakes from api_test.go (same package).
func handlerWithLimiter(rl *httpx.RateLimiter) http.Handler {
	books := ledger.New(ledger.NewMemoryStore())
	svc := payments.NewService(newMemPayStore(), books, stubPSP{}, stubEvents{}, stubAccounts{})
	return NewRouter(Deps{
		Log:            slog.New(slog.NewTextHandler(io.Discard, nil)),
		Payments:       svc,
		Accounts:       stubAccounts{},
		Identity:       identity.NewService(identity.NewMemoryStore()),
		Idempotency:    newMemIdem(),
		WebhookSecret:  "test-secret",
		WebhookLimiter: rl,
	})
}

// handlerWithAuthLimiter builds the real router with an auth-route rate limiter.
func handlerWithAuthLimiter(rl *httpx.RateLimiter) http.Handler {
	books := ledger.New(ledger.NewMemoryStore())
	svc := payments.NewService(newMemPayStore(), books, stubPSP{}, stubEvents{}, stubAccounts{})
	return NewRouter(Deps{
		Log:           slog.New(slog.NewTextHandler(io.Discard, nil)),
		Payments:      svc,
		Accounts:      stubAccounts{},
		Identity:      identity.NewService(identity.NewMemoryStore()),
		Idempotency:   newMemIdem(),
		WebhookSecret: "test-secret",
		AuthLimiter:   rl,
	})
}

// TestRouterRateLimitsAuth proves register/login are throttled per client IP
// (AGENTS.md §9.9): the first request reaches the handler, the second is 429.
func TestRouterRateLimitsAuth(t *testing.T) {
	h := handlerWithAuthLimiter(httpx.NewRateLimiter(httpx.LimiterConfig{Rate: 1, Burst: 1}))

	first := do(h, http.MethodPost, "/v1/auth/register", "", "",
		`{"handle":"ada","email":"ada@example.com","phone":"+2348010000001","password":"password1"}`)
	if first.Code != http.StatusCreated {
		t.Fatalf("first register status = %d, want 201; body = %s", first.Code, first.Body.String())
	}
	second := do(h, http.MethodPost, "/v1/auth/login", "", "",
		`{"identifier":"ada","password":"password1"}`)
	if second.Code != http.StatusTooManyRequests {
		t.Fatalf("second auth status = %d, want 429 (limited)", second.Code)
	}
}

// TestRouterRateLimitsWebhook proves the limiter is applied to the webhook
// route: the first request reaches the handler (and fails signature checks),
// the second is rejected by the limiter before the handler runs.
func TestRouterRateLimitsWebhook(t *testing.T) {
	h := handlerWithLimiter(httpx.NewRateLimiter(httpx.LimiterConfig{Rate: 1, Burst: 1}))

	call := func() int {
		req := httptest.NewRequest(http.MethodPost, "/v1/webhooks/paystack",
			strings.NewReader(`{"data":{"reference":"r1"}}`))
		req.Header.Set("x-paystack-signature", "not-valid")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}

	if got := call(); got != http.StatusUnauthorized {
		t.Fatalf("first webhook status = %d, want 401 (reaches handler)", got)
	}
	if got := call(); got != http.StatusTooManyRequests {
		t.Fatalf("second webhook status = %d, want 429 (limited)", got)
	}
}
