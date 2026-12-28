package api

import (
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"payments/internal/ledger"
	"payments/internal/payments"
	"payments/internal/webhooks"
)

func signWebhook(secret string, body []byte) string {
	m := hmac.New(sha512.New, []byte(secret))
	_, _ = m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

func TestWebhookDedupeByEventID(t *testing.T) {
	const secret = "test-secret"
	books := ledger.New(ledger.NewMemoryStore())
	svc := payments.NewService(newMemPayStore(), books, stubPSP{}, stubEvents{}, stubAccounts{})
	h := NewRouter(Deps{
		Log:            slog.New(slog.NewTextHandler(io.Discard, nil)),
		Payments:       svc,
		Accounts:       stubAccounts{},
		WebhookSecret:  secret,
		WebhookDeduper: webhooks.NewMemory(),
	})

	body := []byte(`{"event":"charge.success","data":{"id":12345}}`)
	send := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/webhooks/paystack", strings.NewReader(string(body)))
		req.Header.Set("x-paystack-signature", signWebhook(secret, body))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	first := send()
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), `"status":"ok"`) {
		t.Fatalf("first delivery = %d %s, want 200 ok", first.Code, first.Body.String())
	}
	second := send()
	if second.Code != http.StatusOK || !strings.Contains(second.Body.String(), `"status":"duplicate"`) {
		t.Fatalf("replay = %d %s, want 200 duplicate", second.Code, second.Body.String())
	}
}

func TestWebhookEventIDFallsBackToBodyHash(t *testing.T) {
	a := webhookEventID("", nil, "", []byte(`{"a":1}`))
	b := webhookEventID("", nil, "", []byte(`{"a":1}`))
	c := webhookEventID("", nil, "", []byte(`{"a":2}`))
	if a == "" || a != b {
		t.Fatalf("same body must derive the same id: %q vs %q", a, b)
	}
	if a == c {
		t.Fatalf("different bodies must derive different ids: %q", a)
	}
	if got := webhookEventID("charge.success", []byte(`"99"`), "ref", nil); got != "charge.success:id:99" {
		t.Fatalf("event id with numeric data.id = %q", got)
	}
	if got := webhookEventID("transfer.success", nil, "ref-1", nil); got != "transfer.success:ref:ref-1" {
		t.Fatalf("event id fallback to reference = %q", got)
	}
}
