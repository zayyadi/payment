package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"payments/internal/admin"
	"payments/internal/audit"
	"payments/internal/events"
	"payments/internal/identity"
	"payments/internal/kyc"
	"payments/internal/ledger"
	"payments/internal/payments"
	"payments/internal/payments/psp"
	"payments/internal/platform/db"
	"payments/internal/platform/httpx"
	"payments/internal/platform/idempotency"
	"payments/internal/recon"
	"payments/internal/totp"
	"payments/internal/triggers"
)

// --- fakes ----------------------------------------------------------------

type memPayStore struct {
	mu sync.Mutex
	m  map[string]*payments.Payment
}

func newMemPayStore() *memPayStore { return &memPayStore{m: map[string]*payments.Payment{}} }

func (s *memPayStore) Create(_ context.Context, p *payments.Payment) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Mirror the (user_id, kind, idempotency_key) partial unique index.
	if p.IdempotencyKey != "" {
		for _, q := range s.m {
			if q.UserID == p.UserID && q.Kind == p.Kind && q.IdempotencyKey == p.IdempotencyKey {
				return payments.ErrDuplicatePayment
			}
		}
	}
	cp := *p
	s.m[p.ID] = &cp
	return nil
}

func (s *memPayStore) Get(_ context.Context, id string) (*payments.Payment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.m[id]
	if !ok {
		return nil, payments.ErrNotFound
	}
	return p, nil
}

func (s *memPayStore) Update(_ context.Context, p *payments.Payment) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[p.ID] = p
	return nil
}

func (s *memPayStore) ByReference(_ context.Context, ref string) (*payments.Payment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.m {
		if p.Reference == ref {
			return p, nil
		}
	}
	return nil, payments.ErrNotFound
}

func (s *memPayStore) ByIdempotencyKey(_ context.Context, userID string, kind payments.Kind, key string) (*payments.Payment, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.m {
		if p.UserID == userID && p.Kind == kind && p.IdempotencyKey == key {
			return p, true, nil
		}
	}
	return nil, false, nil
}

func (s *memPayStore) ListAwaitingConfirmation(_ context.Context, _ time.Time, _ int) ([]*payments.Payment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*payments.Payment
	for _, p := range s.m {
		if p.Kind == payments.KindTopUp && (p.State == payments.StateInitiated || p.State == payments.StateAwaitingConfirmation) {
			out = append(out, p)
		}
	}
	return out, nil
}

func (s *memPayStore) ListUnsettledWithdrawals(_ context.Context, _ time.Time, _ int) ([]*payments.Payment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*payments.Payment
	for _, p := range s.m {
		if p.Kind == payments.KindWithdrawal &&
			(p.State == payments.StateInitiated || p.State == payments.StatePending || p.State == payments.StateAwaitingConfirmation) {
			out = append(out, p)
		}
	}
	return out, nil
}

func (s *memPayStore) DailyUsage(_ context.Context, userID string, since time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var total int64
	for _, p := range s.m {
		if p.UserID != userID || p.CreatedAt.Before(since) {
			continue
		}
		switch p.Kind {
		case payments.KindTopUp, payments.KindTransfer, payments.KindWithdrawal:
		default:
			continue
		}
		switch p.State {
		case payments.StateSucceeded, payments.StatePending, payments.StateAwaitingConfirmation:
			total += p.Amount
		}
	}
	return total, nil
}

type stubAccounts struct{}

func (stubAccounts) UserWallet(_ context.Context, userID string) (string, error) {
	return "acct_" + userID, nil
}

func (stubAccounts) PSPSettlement(context.Context) (string, error) { return "acct_settlement", nil }

type stubPSP struct{}

func (stubPSP) Charge(_ context.Context, req psp.ChargeRequest) (psp.ChargeResult, error) {
	return psp.ChargeResult{Status: psp.StatusSucceeded, Reference: req.Reference}, nil
}

func (stubPSP) Verify(_ context.Context, ref string) (psp.ChargeResult, error) {
	return psp.ChargeResult{Status: psp.StatusSucceeded, Reference: ref}, nil
}

func (stubPSP) Transfer(_ context.Context, req psp.TransferRequest) (psp.TransferResult, error) {
	return psp.TransferResult{Status: psp.StatusSucceeded, Reference: req.Reference}, nil
}

func (stubPSP) VerifyTransfer(_ context.Context, ref string) (psp.TransferResult, error) {
	return psp.TransferResult{Status: psp.StatusSucceeded, Reference: ref}, nil
}

type stubEvents struct{}

func (stubEvents) Record(context.Context, events.Event) error { return nil }

type memIdem struct {
	mu sync.Mutex
	m  map[string]idempotency.Record
}

func newMemIdem() *memIdem { return &memIdem{m: map[string]idempotency.Record{}} }

func (s *memIdem) Get(_ context.Context, key string) (idempotency.Record, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.m[key]
	return rec, ok, nil
}

func (s *memIdem) Put(_ context.Context, rec idempotency.Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.m[rec.Key]; !ok {
		s.m[rec.Key] = rec
	}
	return nil
}

// --- helpers --------------------------------------------------------------

func newTestHandler() http.Handler {
	books := ledger.New(ledger.NewMemoryStore())
	svc := payments.NewService(newMemPayStore(), books, stubPSP{}, stubEvents{}, stubAccounts{})
	return NewRouter(Deps{
		Log:           slog.New(slog.NewTextHandler(io.Discard, nil)),
		Payments:      svc,
		Accounts:      stubAccounts{},
		Identity:      identity.NewService(identity.NewMemoryStore()),
		Idempotency:   newMemIdem(),
		WebhookSecret: "test-secret",
	})
}

// kycStoreNoop satisfies kyc.Store for API tests.
type kycStoreNoop struct{}

func (kycStoreNoop) RecordVerification(context.Context, *kyc.Verification) error { return nil }

// memAudit is an in-memory audit.Store for API tests.
type memAudit struct {
	mu      sync.Mutex
	entries []audit.Entry
}

func (m *memAudit) Record(_ context.Context, e audit.Entry) (audit.Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e.ID = int64(len(m.entries) + 1)
	m.entries = append(m.entries, e)
	return e, nil
}

func (m *memAudit) RecordWith(ctx context.Context, _ db.Querier, e audit.Entry) (audit.Entry, error) {
	return m.Record(ctx, e)
}

func (m *memAudit) List(context.Context, int) ([]audit.Entry, error) { return m.entries, nil }
func (m *memAudit) Verify(context.Context) error                     { return nil }

// fakeRecon is a static recon-exception reader for API tests.
type fakeRecon struct{ rows []recon.StoredException }

func (f fakeRecon) List(context.Context, int) ([]recon.StoredException, error) { return f.rows, nil }
func (f fakeRecon) MarkResolved(context.Context, string) (bool, error)         { return true, nil }

type fakeReconRunner struct{}

func (fakeReconRunner) Run(_ context.Context, date time.Time) (recon.Report, error) {
	return recon.Report{BusinessDate: date, Matched: 2}, nil
}

type fakeTriggers struct{}

func (fakeTriggers) SetCreditAlert(context.Context, string, int64) error { return nil }
func (fakeTriggers) ListForUser(context.Context, string) ([]triggers.Trigger, error) {
	return nil, nil
}

// newAdminHandler builds the router with an admin service. Nobody is an admin
// until the test calls grant with a registered user's id, mirroring how an
// operator adds a known user id to ADMIN_USER_IDS.
func newAdminHandler() (h http.Handler, grant func(userID string)) {
	admins := map[string]struct{}{}
	idStore := identity.NewMemoryStore()
	books := ledger.New(ledger.NewMemoryStore())
	payStore := newMemPayStore()
	adminSvc := admin.NewService(payStore, books, nil, stubEvents{}, &memAudit{}, idStore).
		WithReconStore(fakeRecon{rows: []recon.StoredException{
			{ID: "rex_1", Kind: recon.KindAmountMismatch, Status: "OPEN"},
		}}).
		WithReconRunner(fakeReconRunner{})
	h = NewRouter(Deps{
		Log:           slog.New(slog.NewTextHandler(io.Discard, nil)),
		Payments:      payments.NewService(payStore, books, stubPSP{}, stubEvents{}, stubAccounts{}),
		Accounts:      stubAccounts{},
		Identity:      identity.NewService(idStore),
		Admin:         adminSvc,
		AdminUserIDs:  admins,
		Triggers:      fakeTriggers{},
		Idempotency:   newMemIdem(),
		WebhookSecret: "test-secret",
	})
	return h, func(userID string) { admins[userID] = struct{}{} }
}

// newKYCHandler builds the real router with KYC verification and the policy gate
// wired, so tests can exercise tier limits and wallet freeze end to end.
func newKYCHandler() (http.Handler, *identity.MemoryStore) {
	idStore := identity.NewMemoryStore()
	books := ledger.New(ledger.NewMemoryStore())
	payStore := newMemPayStore()
	svc := payments.NewService(payStore, books, stubPSP{}, stubEvents{}, stubAccounts{},
		payments.WithGate(kyc.NewGate(idStore, payStore)))
	kycSvc := kyc.NewService(idStore, kycStoreNoop{}, kyc.FakeProvider{})
	h := NewRouter(Deps{
		Log:           slog.New(slog.NewTextHandler(io.Discard, nil)),
		Payments:      svc,
		Accounts:      stubAccounts{},
		Identity:      identity.NewService(idStore),
		KYC:           kycSvc,
		Idempotency:   newMemIdem(),
		WebhookSecret: "test-secret",
	})
	return h, idStore
}

// do issues a request. token, when non-empty, is sent as a bearer token; key is
// the Idempotency-Key.
func do(h http.Handler, method, path, token, key, body string) *httptest.ResponseRecorder {
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, r)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

type authResult struct {
	Token string `json:"token"`
	User  struct {
		ID     string `json:"id"`
		Handle string `json:"handle"`
	} `json:"user"`
}

// register creates an account and returns the user id and session token.
func register(t *testing.T, h http.Handler, handle, email, phone, password string) (id, token string) {
	t.Helper()
	body := fmt.Sprintf(`{"handle":%q,"email":%q,"phone":%q,"password":%q}`, handle, email, phone, password)
	rec := do(h, http.MethodPost, "/v1/auth/register", "", "", body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("register %s: status %d, body %s", handle, rec.Code, rec.Body.String())
	}
	var res authResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode register response: %v", err)
	}
	if res.Token == "" || res.User.ID == "" {
		t.Fatalf("register returned empty token/user: %s", rec.Body.String())
	}
	return res.User.ID, res.Token
}

// --- tests ----------------------------------------------------------------

func TestRegisterThenLogin(t *testing.T) {
	h := newTestHandler()
	id, token := register(t, h, "ada", "ada@example.com", "+2348010000001", "password1")
	if id == "" || token == "" {
		t.Fatal("register returned empty id or token")
	}

	rec := do(h, http.MethodPost, "/v1/auth/login", "", "", `{"identifier":"ada@example.com","password":"password1"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("login status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var res authResult
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if res.User.ID != id || res.Token == "" {
		t.Errorf("login returned user %s token %q, want user %s", res.User.ID, res.Token, id)
	}
}

func TestLoginRejectsWrongPassword(t *testing.T) {
	h := newTestHandler()
	register(t, h, "ada", "ada@example.com", "+2348010000001", "password1")
	rec := do(h, http.MethodPost, "/v1/auth/login", "", "", `{"identifier":"ada","password":"nope"}`)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401; body = %s", rec.Code, rec.Body.String())
	}
}

func TestRegisterDuplicateHandleConflicts(t *testing.T) {
	h := newTestHandler()
	register(t, h, "ada", "ada@example.com", "+2348010000001", "password1")
	rec := do(h, http.MethodPost, "/v1/auth/register", "", "",
		`{"handle":"ada","email":"other@example.com","phone":"+2348010000002","password":"password1"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "handle_taken") {
		t.Errorf("body = %s, want handle_taken", rec.Body.String())
	}
}

func TestRegisterValidation(t *testing.T) {
	h := newTestHandler()
	rec := do(h, http.MethodPost, "/v1/auth/register", "", "",
		`{"handle":"ada","email":"ada@example.com","phone":"+2348010000001","password":"short"}`)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "invalid_password") {
		t.Errorf("body = %s, want invalid_password", rec.Body.String())
	}
}

func TestTopUpThenTransfer(t *testing.T) {
	h := newTestHandler()
	_, alice := register(t, h, "alice", "alice@example.com", "+2348010000001", "password1")
	register(t, h, "bob", "bob@example.com", "+2348010000002", "password1")

	topup := do(h, http.MethodPost, "/v1/topups", alice, "", `{"amount":1000,"channel":"card"}`)
	if topup.Code != http.StatusCreated {
		t.Fatalf("topup status = %d, body = %s", topup.Code, topup.Body.String())
	}

	transfer := do(h, http.MethodPost, "/v1/transfers", alice, "", `{"recipient_handle":"@bob","amount":400}`)
	if transfer.Code != http.StatusCreated {
		t.Fatalf("transfer status = %d, body = %s", transfer.Code, transfer.Body.String())
	}
}

func TestTransferUnknownRecipient(t *testing.T) {
	h := newTestHandler()
	_, alice := register(t, h, "alice", "alice@example.com", "+2348010000001", "password1")
	rec := do(h, http.MethodPost, "/v1/transfers", alice, "", `{"recipient_handle":"@ghost","amount":100}`)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "unknown_recipient") {
		t.Errorf("body = %s, want unknown_recipient", rec.Body.String())
	}
}

func TestTransferInsufficientFunds(t *testing.T) {
	h := newTestHandler()
	_, alice := register(t, h, "alice", "alice@example.com", "+2348010000001", "password1")
	register(t, h, "bob", "bob@example.com", "+2348010000002", "password1")

	rec := do(h, http.MethodPost, "/v1/transfers", alice, "", `{"recipient_handle":"@bob","amount":100000}`)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "insufficient_funds") {
		t.Errorf("body = %s, want insufficient_funds", rec.Body.String())
	}
}

func TestProtectedRouteRequiresAuth(t *testing.T) {
	h := newTestHandler()
	rec := do(h, http.MethodPost, "/v1/transfers", "", "", `{"recipient_handle":"@bob","amount":1}`)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	// A bogus token is rejected too.
	rec = do(h, http.MethodPost, "/v1/topups", "not-a-real-token", "", `{"amount":100,"channel":"card"}`)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bogus token status = %d, want 401", rec.Code)
	}
}

func TestLogoutRevokesSession(t *testing.T) {
	h := newTestHandler()
	_, token := register(t, h, "ada", "ada@example.com", "+2348010000001", "password1")

	if rec := do(h, http.MethodPost, "/v1/auth/logout", token, "", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("logout status = %d, want 204", rec.Code)
	}
	rec := do(h, http.MethodPost, "/v1/topups", token, "", `{"amount":100,"channel":"card"}`)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("after logout status = %d, want 401", rec.Code)
	}
}

func TestGetPaymentScopedToOwner(t *testing.T) {
	h := newTestHandler()
	_, alice := register(t, h, "alice", "alice@example.com", "+2348010000001", "password1")
	_, bob := register(t, h, "bob", "bob@example.com", "+2348010000002", "password1")

	top := do(h, http.MethodPost, "/v1/topups", alice, "", `{"amount":1000,"channel":"card"}`)
	if top.Code != http.StatusCreated {
		t.Fatalf("topup status = %d", top.Code)
	}
	var pr struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(top.Body.Bytes(), &pr); err != nil || pr.ID == "" {
		t.Fatalf("decode topup id: %v (%s)", err, top.Body.String())
	}

	// Another user cannot read the payment (reported as not found).
	if rec := do(h, http.MethodGet, "/v1/payments/"+pr.ID, bob, "", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("other user GET status = %d, want 404", rec.Code)
	}
	// The owner can.
	if rec := do(h, http.MethodGet, "/v1/payments/"+pr.ID, alice, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("owner GET status = %d, want 200", rec.Code)
	}
}

func TestKYCVerificationAndTierLimit(t *testing.T) {
	h, _ := newKYCHandler()
	_, alice := register(t, h, "alice", "alice@example.com", "+2348010000001", "password1")
	register(t, h, "bob", "bob@example.com", "+2348010000002", "password1")

	// Unverified users cannot send.
	rec := do(h, http.MethodPost, "/v1/transfers", alice, "", `{"recipient_handle":"@bob","amount":100}`)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "kyc_required") {
		t.Fatalf("unverified transfer = %d %s, want 422 kyc_required", rec.Code, rec.Body.String())
	}

	// Verify with a BVN -> tier 1.
	rec = do(h, http.MethodPost, "/v1/kyc", alice, "", `{"bvn":"12345678901"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("kyc status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"kyc_tier":1`) {
		t.Errorf("kyc body = %s, want kyc_tier 1", rec.Body.String())
	}

	// Fund and send within the limit.
	if rec := do(h, http.MethodPost, "/v1/topups", alice, "", `{"amount":1000,"channel":"card"}`); rec.Code != http.StatusCreated {
		t.Fatalf("topup status = %d", rec.Code)
	}
	if rec := do(h, http.MethodPost, "/v1/transfers", alice, "", `{"recipient_handle":"@bob","amount":100}`); rec.Code != http.StatusCreated {
		t.Fatalf("transfer status = %d, body = %s", rec.Code, rec.Body.String())
	}

	// Used so far is 1000 + 100 = 1100 kobo. Fill up to the tier-1 limit
	// (₦50,000 = 5,000,000 kobo), then one kobo more must be rejected.
	fill := int64(5_000_000) - 1100
	if rec := do(h, http.MethodPost, "/v1/topups", alice, "", fmt.Sprintf(`{"amount":%d,"channel":"card"}`, fill)); rec.Code != http.StatusCreated {
		t.Fatalf("fill topup status = %d, body = %s", rec.Code, rec.Body.String())
	}
	rec = do(h, http.MethodPost, "/v1/topups", alice, "", `{"amount":1,"channel":"card"}`)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "limit_exceeded") {
		t.Fatalf("over-limit topup = %d %s, want 422 limit_exceeded", rec.Code, rec.Body.String())
	}
}

func TestFrozenWalletBlocked(t *testing.T) {
	h, idStore := newKYCHandler()
	aliceID, alice := register(t, h, "alice", "alice@example.com", "+2348010000001", "password1")
	register(t, h, "bob", "bob@example.com", "+2348010000002", "password1")

	do(h, http.MethodPost, "/v1/kyc", alice, "", `{"bvn":"12345678901"}`)
	do(h, http.MethodPost, "/v1/topups", alice, "", `{"amount":1000,"channel":"card"}`)
	_ = idStore.SetWalletStatus(context.Background(), aliceID, "FROZEN")

	rec := do(h, http.MethodPost, "/v1/transfers", alice, "", `{"recipient_handle":"@bob","amount":100}`)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "wallet_frozen") {
		t.Fatalf("frozen transfer = %d %s, want 422 wallet_frozen", rec.Code, rec.Body.String())
	}
}

// TestAdminEmailAloneDoesNotGrantAdmin is the regression test for the admin
// takeover: emails are never verified, so anyone who registers with an address
// an operator intended for an admin must not become an admin.
func TestAdminEmailAloneDoesNotGrantAdmin(t *testing.T) {
	h, grant := newAdminHandler()
	adminID, _ := register(t, h, "root", "root@example.com", "+2348010000001", "password1")
	grant(adminID)
	// The attacker registers the address an operator might have used for an
	// admin. With an email-keyed gate this was enough to become an admin.
	_, attackerTok := register(t, h, "mallory", "admin@example.com", "+2348010000009", "password1")

	if rec := do(h, http.MethodGet, "/v1/admin/audit", attackerTok, "", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("self-registered admin email = %d %s, want 403", rec.Code, rec.Body.String())
	}
}

func TestAdminRoutesRequireAdmin(t *testing.T) {
	h, grant := newAdminHandler()
	adminID, adminTok := register(t, h, "root", "admin@example.com", "+2348010000001", "password1")
	grant(adminID)
	userID, userTok := register(t, h, "bob", "bob@example.com", "+2348010000002", "password1")

	// No token -> 401.
	if rec := do(h, http.MethodPost, "/v1/admin/wallets/"+userID+"/freeze", "", "", `{"reason":"x"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token status = %d, want 401", rec.Code)
	}
	// Non-admin -> 403.
	if rec := do(h, http.MethodPost, "/v1/admin/wallets/"+userID+"/freeze", userTok, "", `{"reason":"x"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin status = %d, want 403", rec.Code)
	}
	// Admin -> 200 FROZEN.
	rec := do(h, http.MethodPost, "/v1/admin/wallets/"+userID+"/freeze", adminTok, "", `{"reason":"fraud"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "FROZEN") {
		t.Fatalf("admin freeze = %d %s, want 200 FROZEN", rec.Code, rec.Body.String())
	}
	// The audit entry is visible to the admin.
	rec = do(h, http.MethodGet, "/v1/admin/audit", adminTok, "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "wallet.freeze") {
		t.Fatalf("audit list = %d %s, want wallet.freeze", rec.Code, rec.Body.String())
	}
	// Recon exceptions are readable by the admin.
	rec = do(h, http.MethodGet, "/v1/admin/recon/exceptions", adminTok, "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "AMOUNT_MISMATCH") {
		t.Fatalf("recon list = %d %s, want AMOUNT_MISMATCH", rec.Code, rec.Body.String())
	}
}

func TestIdempotentReplay(t *testing.T) {
	h := newTestHandler()
	_, alice := register(t, h, "alice", "alice@example.com", "+2348010000001", "password1")
	register(t, h, "bob", "bob@example.com", "+2348010000002", "password1")

	do(h, http.MethodPost, "/v1/topups", alice, "", `{"amount":1000,"channel":"card"}`)

	body := `{"recipient_handle":"@bob","amount":400}`
	first := do(h, http.MethodPost, "/v1/transfers", alice, "idem-1", body)
	second := do(h, http.MethodPost, "/v1/transfers", alice, "idem-1", body)

	if first.Code != http.StatusCreated {
		t.Fatalf("first status = %d", first.Code)
	}
	if second.Header().Get("Idempotency-Replayed") != "true" {
		t.Error("expected replay on second identical request")
	}
	if first.Body.String() != second.Body.String() {
		t.Errorf("replay body differs:\nfirst:  %s\nsecond: %s", first.Body.String(), second.Body.String())
	}
}

func TestWebhookRejectsBadSignature(t *testing.T) {
	h := newTestHandler()
	req := httptest.NewRequest(http.MethodPost, "/v1/webhooks/paystack", strings.NewReader(`{"data":{"reference":"r1"}}`))
	req.Header.Set("x-paystack-signature", "not-valid")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestReadyzOKAndUnavailable(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	ok := NewRouter(Deps{
		Log: log,
		Readiness: func(context.Context) (map[string]any, error) {
			return map[string]any{"db": "ok", "outbox_pending": 0}, nil
		},
	})
	rec := do(ok, http.MethodGet, "/readyz", "", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"db":"ok"`) {
		t.Fatalf("ready = %d %s, want 200 with details", rec.Code, rec.Body.String())
	}

	bad := NewRouter(Deps{
		Log: log,
		Readiness: func(context.Context) (map[string]any, error) {
			return map[string]any{"db": "down"}, errors.New("db ping failed")
		},
	})
	rec = do(bad, http.MethodGet, "/readyz", "", "", "")
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "unavailable") {
		t.Fatalf("not-ready = %d %s, want 503 unavailable", rec.Code, rec.Body.String())
	}
}

func TestUserRateLimit(t *testing.T) {
	books := ledger.New(ledger.NewMemoryStore())
	svc := payments.NewService(newMemPayStore(), books, stubPSP{}, stubEvents{}, stubAccounts{})
	idStore := identity.NewMemoryStore()
	h := NewRouter(Deps{
		Log:           slog.New(slog.NewTextHandler(io.Discard, nil)),
		Payments:      svc,
		Accounts:      stubAccounts{},
		Identity:      identity.NewService(idStore),
		Idempotency:   newMemIdem(),
		WebhookSecret: "test-secret",
		UserLimiter:   httpx.NewRateLimiter(httpx.LimiterConfig{Rate: 1, Burst: 1}),
	})
	_, token := register(t, h, "ada", "ada@example.com", "+2348010000001", "password1")

	first := do(h, http.MethodGet, "/v1/payments/missing", token, "", "")
	if first.Code == http.StatusTooManyRequests {
		t.Fatalf("first authenticated request was rate limited")
	}
	second := do(h, http.MethodGet, "/v1/payments/missing", token, "", "")
	if second.Code != http.StatusTooManyRequests {
		t.Fatalf("second request status = %d, want 429", second.Code)
	}
}

func TestAdminGrantTierAndResolveRecon(t *testing.T) {
	h, grant := newAdminHandler()
	adminID, adminTok := register(t, h, "root", "admin@example.com", "+2348010000001", "password1")
	grant(adminID)
	userID, _ := register(t, h, "bob", "bob@example.com", "+2348010000002", "password1")

	rec := do(h, http.MethodPost, "/v1/admin/users/"+userID+"/kyc", adminTok, "",
		`{"tier":3,"reason":"manual upgrade"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"kyc_tier":3`) {
		t.Fatalf("grant tier = %d %s, want 200 tier 3", rec.Code, rec.Body.String())
	}

	rec = do(h, http.MethodPost, "/v1/admin/recon/exceptions/rex_1/resolve", adminTok, "",
		`{"reason":"verified manually"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "RESOLVED") {
		t.Fatalf("resolve recon = %d %s, want 200 RESOLVED", rec.Code, rec.Body.String())
	}
}

func TestAdminTOTPGate(t *testing.T) {
	h, grant := newAdminHandler()
	adminID, adminTok := register(t, h, "root", "admin@example.com", "+2348010000001", "password1")
	grant(adminID)

	// Before 2FA is enabled, admin routes work with the bearer token alone.
	if rec := do(h, http.MethodGet, "/v1/admin/audit", adminTok, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("admin before 2FA = %d, want 200", rec.Code)
	}

	// Enroll, then confirm with a valid code.
	rec := do(h, http.MethodPost, "/v1/admin/totp/enroll", adminTok, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("enroll = %d %s", rec.Code, rec.Body.String())
	}
	var enrolled struct {
		Secret string `json:"secret"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &enrolled)
	code, err := totp.Code(enrolled.Secret, time.Now())
	if err != nil {
		t.Fatalf("totp code: %v", err)
	}
	rec = do(h, http.MethodPost, "/v1/admin/totp/confirm", adminTok, "", fmt.Sprintf(`{"code":%q}`, code))
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm = %d %s", rec.Code, rec.Body.String())
	}

	// Now admin calls require X-TOTP-Code.
	if rec := do(h, http.MethodGet, "/v1/admin/audit", adminTok, "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("admin without 2FA code = %d, want 401", rec.Code)
	}
	fresh, _ := totp.Code(enrolled.Secret, time.Now())
	req := httptest.NewRequest(http.MethodGet, "/v1/admin/audit", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	req.Header.Set("X-TOTP-Code", fresh)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("admin with 2FA code = %d %s, want 200", rr.Code, rr.Body.String())
	}
}

func TestTriggersAndReconRun(t *testing.T) {
	h, grant := newAdminHandler()
	adminID, adminTok := register(t, h, "root", "admin@example.com", "+2348010000001", "password1")
	grant(adminID)
	_, userTok := register(t, h, "bob", "bob@example.com", "+2348010000002", "password1")

	rec := do(h, http.MethodPut, "/v1/triggers/credit-alert", userTok, "", `{"threshold_kobo":100000}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("set credit alert = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(h, http.MethodGet, "/v1/triggers", userTok, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("list triggers = %d", rec.Code)
	}

	rec = do(h, http.MethodPost, "/v1/admin/recon/run", adminTok, "", `{"date":"2026-12-20"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"matched":2`) {
		t.Fatalf("recon run = %d %s", rec.Code, rec.Body.String())
	}
}
