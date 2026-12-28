package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"payments/internal/identity"
	"payments/internal/ledger"
	"payments/internal/payments"
	"payments/internal/simsms"
)

func TestDevSMSInboxPage(t *testing.T) {
	inbox := simsms.New(10)
	_ = inbox.SendSMS(context.Background(), "+2348012345678", "Your verification code is 482913.")
	_ = inbox.SendSMS(context.Background(), "+2348099999999", "someone else's code 111111")
	books := ledger.New(ledger.NewMemoryStore())
	h := NewRouter(Deps{
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Payments: payments.NewService(newMemPayStore(), books, stubPSP{}, stubEvents{}, stubAccounts{}),
		Accounts: stubAccounts{},
		Identity: identity.NewService(identity.NewMemoryStore()),
		SMSInbox: inbox,
	})

	rec := do(h, http.MethodGet, "/dev/sms?phone=0801+234+5678", "", "", "")
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "482913") {
		t.Fatalf("inbox page: %d, code missing:\n%s", rec.Code, body)
	}
	if strings.Contains(body, "111111") {
		t.Error("page shows another number's messages")
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("inbox page must not be cached")
	}

	// Without a phone, the form is shown and no messages are listed.
	rec = do(h, http.MethodGet, "/dev/sms", "", "", "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "482913") {
		t.Errorf("empty query: %d %s", rec.Code, rec.Body)
	}
	// HTML in a message is escaped.
	_ = inbox.SendSMS(context.Background(), "+2348012345678", "<script>x</script>")
	if strings.Contains(do(h, http.MethodGet, "/dev/sms?phone=08012345678", "", "", "").Body.String(), "<script>x") {
		t.Error("message body not HTML-escaped")
	}
}

func TestDevSMSInboxAbsentByDefault(t *testing.T) {
	if rec := do(newTestHandler(), http.MethodGet, "/dev/sms?phone=08012345678", "", "", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("/dev/sms without an inbox: %d, want 404", rec.Code)
	}
}
