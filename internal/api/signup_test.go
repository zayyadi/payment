package api

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"sync"
	"testing"

	"payments/internal/identity"
	"payments/internal/ledger"
	"payments/internal/otp"
	"payments/internal/payments"
)

type apiSMS struct {
	mu    sync.Mutex
	last  string
	count int
}

func (s *apiSMS) SendSMS(_ context.Context, _, body string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.last, s.count = body, s.count+1
	return nil
}

var apiCodeRe = regexp.MustCompile(`\b(\d{6})\b`)

func (s *apiSMS) code(t *testing.T) string {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	m := apiCodeRe.FindStringSubmatch(s.last)
	if m == nil {
		t.Fatalf("no code in %q", s.last)
	}
	return m[1]
}

func newSignupHandler(t *testing.T) (http.Handler, *apiSMS) {
	t.Helper()
	store := identity.NewMemoryStore()
	sms := &apiSMS{}
	codes, err := otp.NewService(otp.NewMemoryStore(), sms, otp.Config{HMACKey: []byte("api-test-otp-hmac-key-0123456789ab")})
	if err != nil {
		t.Fatal(err)
	}
	signup, err := identity.NewSignup(store, store, codes, []byte("api-test-signup-token-key-0123456"))
	if err != nil {
		t.Fatal(err)
	}
	books := ledger.New(ledger.NewMemoryStore())
	return NewRouter(Deps{
		Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		Payments:    payments.NewService(newMemPayStore(), books, stubPSP{}, stubEvents{}, stubAccounts{}),
		Accounts:    stubAccounts{},
		Identity:    identity.NewService(store),
		Signup:      signup,
		Idempotency: newMemIdem(),
	}), sms
}

func apiPublicKey(t *testing.T) string {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(der)
}

func decode[T any](t *testing.T, body []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return v
}

func TestSignupOverHTTP(t *testing.T) {
	h, sms := newSignupHandler(t)

	rec := do(h, http.MethodPost, "/v1/auth/signup/start", "", "", `{"phone":"0801 234 5678"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	start := decode[struct {
		OTPID     string `json:"otp_id"`
		ExpiresIn int    `json:"expires_in"`
	}](t, rec.Body.Bytes())
	if start.OTPID == "" || start.ExpiresIn != 300 {
		t.Fatalf("start response: %s", rec.Body)
	}

	rec = do(h, http.MethodPost, "/v1/auth/signup/verify", "", "", fmt.Sprintf(`{"otp_id":%q,"code":"000000"}`, start.OTPID))
	if rec.Code != http.StatusUnprocessableEntity || decode[map[string]any](t, rec.Body.Bytes())["error"] != "invalid_code" {
		t.Fatalf("wrong code: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, http.MethodPost, "/v1/auth/signup/verify", "", "", fmt.Sprintf(`{"otp_id":%q,"code":%q}`, start.OTPID, sms.code(t)))
	if rec.Code != http.StatusOK {
		t.Fatalf("verify: %d %s", rec.Code, rec.Body)
	}
	verified := decode[struct {
		SignupToken string `json:"signup_token"`
	}](t, rec.Body.Bytes())

	body := fmt.Sprintf(`{"signup_token":%q,"handle":"ada","password":"s3cret-pass",
		"device":{"public_key":%q,"approval_public_key":%q,"platform":"android","model":"Tecno Spark 10"}}`,
		verified.SignupToken, apiPublicKey(t), apiPublicKey(t))
	rec = do(h, http.MethodPost, "/v1/auth/signup/complete", "", "", body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("complete: %d %s", rec.Code, rec.Body)
	}
	done := decode[struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		DeviceID     string `json:"device_id"`
		User         struct {
			Phone string  `json:"phone"`
			Email *string `json:"email"`
		} `json:"user"`
	}](t, rec.Body.Bytes())
	if done.AccessToken == "" || done.RefreshToken == "" || done.DeviceID == "" {
		t.Fatalf("complete response: %s", rec.Body)
	}
	if done.User.Phone != "+2348012345678" || done.User.Email != nil {
		t.Errorf("user = %+v, want E.164 phone and no email field", done.User)
	}

	// The access token works on an authenticated route.
	// (404 for an unknown payment, not 401).
	if rec := do(h, http.MethodGet, "/v1/payments/pay_unknown", done.AccessToken, "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("authenticated lookup with new access token: %d %s, want 404", rec.Code, rec.Body)
	}

	// Replaying the signup token cannot create a second account.
	if rec := do(h, http.MethodPost, "/v1/auth/signup/complete", "", "", body); rec.Code != http.StatusConflict {
		t.Errorf("replayed complete: %d %s, want 409", rec.Code, rec.Body)
	}
}

func TestSignupErrorsOverHTTP(t *testing.T) {
	h, _ := newSignupHandler(t)
	cases := []struct {
		path, body string
		status     int
		code       string
	}{
		{"/v1/auth/signup/start", `{"phone":"+14155550100"}`, http.StatusUnprocessableEntity, "invalid_phone"},
		{"/v1/auth/signup/verify", `{"otp_id":"otp_nope","code":"123456"}`, http.StatusUnprocessableEntity, "invalid_code"},
		{"/v1/auth/signup/complete", `{"signup_token":"forged.abc","handle":"ada","password":"s3cret-pass","device":{}}`, http.StatusUnauthorized, "invalid_signup_token"},
	}
	for _, c := range cases {
		rec := do(h, http.MethodPost, c.path, "", "", c.body)
		got := decode[map[string]any](t, rec.Body.Bytes())["error"]
		if rec.Code != c.status || got != c.code {
			t.Errorf("%s: %d %v, want %d %s", c.path, rec.Code, got, c.status, c.code)
		}
	}

	// The 4th code to one number within 15 minutes is refused.
	for i := 0; i < 3; i++ {
		do(h, http.MethodPost, "/v1/auth/signup/start", "", "", `{"phone":"08099999999"}`)
	}
	rec := do(h, http.MethodPost, "/v1/auth/signup/start", "", "", `{"phone":"08099999999"}`)
	if rec.Code != http.StatusTooManyRequests {
		t.Errorf("4th start: %d %s, want 429", rec.Code, rec.Body)
	}
}

func TestSignupDisabledWithoutService(t *testing.T) {
	h := newTestHandler()
	rec := do(h, http.MethodPost, "/v1/auth/signup/start", "", "", `{"phone":"08012345678"}`)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("signup without a configured service: %d, want 501", rec.Code)
	}
}
