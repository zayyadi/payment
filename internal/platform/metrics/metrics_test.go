package metrics

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

func scrape(t *testing.T, r *Registry) string {
	t.Helper()
	rec := httptest.NewRecorder()
	r.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("scrape status = %d", rec.Code)
	}
	return rec.Body.String()
}

func TestHTTPMiddlewareRecordsByRoute(t *testing.T) {
	reg := New()
	router := chi.NewRouter()
	router.Use(reg.Middleware)
	router.Get("/v1/payments/{id}", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/v1/payments/pay_1", nil))

	body := scrape(t, reg)
	for _, want := range []string{
		"payments_http_requests_total{",
		`route="/v1/payments/{id}"`,
		`status="200"`,
		"payments_http_request_duration_seconds",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics output missing %q\n%s", want, body)
		}
	}
}

func TestOutboxCollector(t *testing.T) {
	reg := New()
	if err := reg.RegisterOutbox(func(context.Context) (OutboxSnapshot, error) {
		return OutboxSnapshot{Pending: 3, OldestPending: 2 * time.Second, DeadLettered: 1, TotalAttempts: 7}, nil
	}); err != nil {
		t.Fatalf("register outbox: %v", err)
	}

	body := scrape(t, reg)
	for _, want := range []string{
		"payments_outbox_pending 3",
		"payments_outbox_oldest_pending_seconds 2",
		"payments_outbox_dead_lettered 1",
		"payments_outbox_total_attempts 7",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics output missing %q\n%s", want, body)
		}
	}
}

func TestObservePSP(t *testing.T) {
	reg := New()
	reg.Observe("charge", "success", 12*time.Millisecond)
	body := scrape(t, reg)
	if !strings.Contains(body, `payments_psp_operations_total{operation="charge",outcome="success"} 1`) {
		t.Errorf("missing PSP metric\n%s", body)
	}
}
