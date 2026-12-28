//go:build integration

package api

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"payments/internal/approvals"
	"payments/internal/events"
	"payments/internal/identity"
	"payments/internal/kyc"
	"payments/internal/ledger"
	"payments/internal/otp"
	"payments/internal/payments"
	"payments/internal/platform/db"
	"payments/internal/platform/idempotency"
	"payments/internal/simsms"
)

// apEnv is the real router over real stores: nothing between HTTP and Postgres
// is faked except the PSP and the SMS gateway.
type apEnv struct {
	*itServer
	pool  *sql.DB
	books *ledger.Ledger
	accts payments.AccountResolver
	seq   int
}

type apUser struct {
	id, handle, access, device string
	key, approval              *itPhone // approval is nil on a phone without biometrics
}

func newApEnv(t *testing.T, cfg approvals.Config) *apEnv {
	ctx := context.Background()
	pg, err := postgres.Run(ctx, "postgres:16-alpine", postgres.WithDatabase("payments"),
		postgres.WithUsername("payments"), postgres.WithPassword("payments"), postgres.BasicWaitStrategies())
	testcontainers.CleanupContainer(t, pg)
	require.NoError(t, err)
	dsn, err := pg.ConnectionString(ctx, "sslmode=disable")
	require.NoError(t, err)
	pool, err := db.Open(ctx, dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	require.NoError(t, db.Migrate(ctx, pool))

	store := identity.NewSQLStore(pool)
	inbox := simsms.New(100)
	codes, err := otp.NewService(otp.NewSQLStore(pool), inbox, otp.Config{HMACKey: []byte("api-it-otp-hmac-key-0123456789abcd")})
	require.NoError(t, err)
	signup, err := identity.NewSignup(store, store, codes, []byte("api-it-signup-token-key-012345678"))
	require.NoError(t, err)
	books := ledger.New(ledger.NewSQLStore(pool))
	accts := payments.NewSQLAccountResolver(pool)
	return &apEnv{pool: pool, books: books, accts: accts, itServer: &itServer{inbox: inbox, h: NewRouter(Deps{
		Log:         slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelError})),
		Payments:    payments.NewService(payments.NewSQLStore(pool), books, stubPSP{}, events.NewSQLOutbox(pool), accts, payments.WithUnitOfWork(db.SQLDB{Pool: pool})),
		Accounts:    accts,
		Identity:    identity.NewService(store),
		Signup:      signup,
		DeviceAuth:  identity.NewDeviceAuth(store, store, codes),
		KYC:         kyc.NewService(store, kyc.NewSQLStore(pool), kyc.FakeProvider{}),
		Approvals:   approvals.NewService(approvals.NewSQLStore(pool), cfg),
		PINResets:   approvals.NewPINResets(approvals.NewSQLStore(pool), codes, nil),
		DevLiveness: true,
		Idempotency: idempotency.NewSQLStore(pool, 0),
	})}}
}

func (e *apEnv) user(t *testing.T, handle string, biometric bool, fund int64) *apUser {
	t.Helper()
	e.seq++
	phone := fmt.Sprintf("0803222%04d", e.seq)
	u := &apUser{handle: handle, key: newITPhone(t)}
	approval := ""
	if biometric {
		u.approval = newITPhone(t)
		approval = u.approval.pub(t)
	}
	_, start, _ := e.call(t, "POST", "/v1/auth/signup/start", nil, fmt.Sprintf(`{"phone":%q}`, phone))
	_, ver, _ := e.call(t, "POST", "/v1/auth/signup/verify", nil, fmt.Sprintf(`{"otp_id":%q,"code":%q}`, start["otp_id"], e.code(t, "+234"+phone[1:])))
	status, acct, _ := e.call(t, "POST", "/v1/auth/signup/complete", nil, fmt.Sprintf(
		`{"signup_token":%q,"handle":%q,"password":"s3cret-pass","device":{"public_key":%q,"approval_public_key":%q,"platform":"ANDROID"}}`,
		ver["signup_token"], handle, u.key.pub(t), approval))
	require.Equal(t, http.StatusCreated, status, acct)
	u.access, u.device = acct["access_token"].(string), acct["device_id"].(string)
	u.id = acct["user"].(map[string]any)["id"].(string)
	if fund > 0 {
		ctx := context.Background()
		wallet, err := e.accts.UserWallet(ctx, u.id)
		require.NoError(t, err)
		settlement, err := e.accts.PSPSettlement(ctx)
		require.NoError(t, err)
		_, err = e.books.Transfer(ctx, settlement, wallet, fund, "fund-"+u.id)
		require.NoError(t, err)
	}
	return u
}

// do sends a device-signed request with extra headers. It is safe to call from
// several goroutines.
func (e *apEnv) do(t *testing.T, u *apUser, method, path, idem, body string, extra map[string]string) (int, map[string]any) {
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	h := map[string]string{"Authorization": "Bearer " + u.access, "Idempotency-Key": idem, "X-Device-Id": u.device, "X-Device-Ts": ts,
		"X-Device-Signature": u.key.sign(t, identity.RequestMessage(method, path, ts, idem, []byte(body)))}
	for k, v := range extra {
		h[k] = v
	}
	status, out, _ := e.call(t, method, path, h, body)
	return status, out
}

func transferBody(to string, amount int64) string {
	return fmt.Sprintf(`{"recipient_handle":"@%s","amount":%d}`, to, amount)
}

func (e *apEnv) challenge(t *testing.T, u *apUser, action, idem, details string) map[string]any {
	t.Helper()
	status, ch := e.do(t, u, "POST", "/v1/approvals", "", fmt.Sprintf(`{"action":%q,"idempotency_key":%q,"details":%s}`, action, idem, details), nil)
	require.Equal(t, http.StatusOK, status, ch)
	return ch
}

func bio(t *testing.T, u *apUser, ch map[string]any) map[string]string {
	return map[string]string{"X-Approval-Id": ch["challenge_id"].(string), "X-Approval-Signature": u.approval.sign(t, []byte(ch["message"].(string)))}
}

func pin(t *testing.T, u *apUser, ch map[string]any, code string) map[string]string {
	return map[string]string{"X-Approval-Id": ch["challenge_id"].(string), "X-Approval-Pin": code,
		"X-Approval-Signature": u.key.sign(t, []byte(ch["message"].(string)))}
}

func (e *apEnv) balance(t *testing.T, u *apUser) int64 {
	t.Helper()
	acct, err := e.accts.UserWallet(context.Background(), u.id)
	require.NoError(t, err)
	b, err := e.books.Balance(context.Background(), acct)
	require.NoError(t, err)
	return b
}

func (e *apEnv) count(t *testing.T, q string, args ...any) (n int) {
	t.Helper()
	require.NoError(t, e.pool.QueryRow(q, args...).Scan(&n))
	return n
}

func TestTransferApproval(t *testing.T) {
	e := newApEnv(t, approvals.Config{})
	ada, bola, eve := e.user(t, "ada", true, 1_000_000), e.user(t, "bola", true, 0), e.user(t, "eve", true, 0)
	const path = "/v1/transfers"
	body, details := transferBody("bola", 250_000), transferBody("bola", 250_000)

	t.Run("refused without a matching approval", func(t *testing.T) {
		status, out := e.do(t, ada, "POST", path, "no-approval-1", body, nil)
		assert.Equal(t, http.StatusForbidden, status)
		assert.Equal(t, "approval_required", out["error"])

		ch := e.challenge(t, ada, "TRANSFER", "attack-key-1", details)
		for name, c := range map[string]struct {
			idem, body string
			headers    map[string]string
			code       string
		}{
			"another amount":            {"attack-key-1", transferBody("bola", 250_001), bio(t, ada, ch), "approval_invalid"},
			"another payee":             {"attack-key-1", transferBody("eve", 250_000), bio(t, ada, ch), "approval_invalid"},
			"another idempotency key":   {"attack-key-2", body, bio(t, ada, ch), "approval_invalid"},
			"signed by the device key":  {"attack-key-1", body, map[string]string{"X-Approval-Id": ch["challenge_id"].(string), "X-Approval-Signature": ada.key.sign(t, []byte(ch["message"].(string)))}, "approval_invalid"},
			"PIN although a key exists": {"attack-key-1", body, pin(t, ada, ch, "194726"), "approval_method_not_allowed"},
			"unknown challenge":         {"attack-key-1", body, map[string]string{"X-Approval-Id": "apc_nope", "X-Approval-Signature": "AA=="}, "approval_invalid"},
		} {
			status, out := e.do(t, ada, "POST", path, c.idem, c.body, c.headers)
			assert.Equal(t, http.StatusForbidden, status, name)
			assert.Equal(t, c.code, out["error"], name)
		}
		// Eve cannot use Ada's challenge, even signing it with her own keys.
		status, out = e.do(t, eve, "POST", path, "attack-key-1", body, bio(t, eve, ch))
		assert.Equal(t, http.StatusForbidden, status)
		assert.Equal(t, "approval_invalid", out["error"])
		assert.EqualValues(t, 1_000_000, e.balance(t, ada))
	})

	t.Run("a stolen password cannot skip approval", func(t *testing.T) {
		_, login, _ := e.call(t, "POST", "/v1/auth/login", nil, `{"identifier":"ada","password":"s3cret-pass"}`)
		require.NotEmpty(t, login["token"])
		for _, p := range []string{"/v1/transfers", "/v1/withdrawals"} {
			b := body
			if p == "/v1/withdrawals" {
				b = `{"amount":1000,"account_number":"0123456789","bank_code":"058","account_name":"Eve"}`
			}
			status, out, _ := e.call(t, "POST", p, map[string]string{"Authorization": "Bearer " + login["token"].(string), "Idempotency-Key": "legacy" + p}, b)
			assert.Equal(t, http.StatusForbidden, status, p)
			assert.Equal(t, "device_session_required", out["error"], p)
		}
		status, out := e.do(t, ada, "POST", "/v1/withdrawals", "withdraw-1", `{"amount":1000,"account_number":"0123456789","bank_code":"058"}`, nil)
		assert.Equal(t, http.StatusNotImplemented, status, out)
	})

	t.Run("pays once, and a retry needs no second approval", func(t *testing.T) {
		ch := e.challenge(t, ada, "TRANSFER", "pay-key-0001", details)
		assert.Equal(t, []any{"BIOMETRIC"}, ch["methods"])
		assert.Equal(t, "bola", ch["display"].(map[string]any)["recipient_handle"])
		assert.Equal(t, ch["challenge_id"], e.challenge(t, ada, "TRANSFER", "pay-key-0001", details)["challenge_id"], "same live challenge")
		status, out := e.do(t, ada, "POST", "/v1/approvals", "", fmt.Sprintf(`{"action":"TRANSFER","idempotency_key":"pay-key-0001","details":%s}`, transferBody("bola", 1)), nil)
		assert.Equal(t, http.StatusUnprocessableEntity, status)
		assert.Equal(t, "idempotency_key_reused", out["error"])

		status, paid := e.do(t, ada, "POST", path, "pay-key-0001", body, bio(t, ada, ch))
		require.Equal(t, http.StatusCreated, status, paid)
		// Drop the HTTP-level replay record, so the payment-level replay is tested.
		_, err := e.pool.Exec(`DELETE FROM idempotency_keys`)
		require.NoError(t, err)
		status, again := e.do(t, ada, "POST", path, "pay-key-0001", body, nil)
		assert.Equal(t, http.StatusCreated, status)
		assert.Equal(t, paid["id"], again["id"])
		_, err = e.pool.Exec(`DELETE FROM idempotency_keys`)
		require.NoError(t, err)
		status, out = e.do(t, ada, "POST", path, "pay-key-0001", transferBody("bola", 999), nil)
		assert.Equal(t, http.StatusUnprocessableEntity, status)
		assert.Equal(t, "idempotency_key_reused", out["error"])

		assert.EqualValues(t, 750_000, e.balance(t, ada))
		assert.EqualValues(t, 250_000, e.balance(t, bola))
		assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM payments WHERE approval_id = $1 AND approval_method = 'BIOMETRIC' AND request_hash IS NOT NULL`, ch["challenge_id"]))
	})

	t.Run("parallel copies of one payment move money once", func(t *testing.T) {
		before := e.balance(t, ada)
		ch := e.challenge(t, ada, "TRANSFER", "race-key-001", details)
		h := bio(t, ada, ch)
		codes := make([]int, 12)
		var wg sync.WaitGroup
		for i := range codes {
			wg.Add(1)
			go func() {
				defer wg.Done()
				codes[i], _ = e.do(t, ada, "POST", path, "race-key-001", body, h)
			}()
		}
		wg.Wait()
		for _, c := range codes {
			assert.Equal(t, http.StatusCreated, c, "every copy sees the one payment")
		}
		assert.Equal(t, before-250_000, e.balance(t, ada))
	})

	t.Run("a failed payment leaves the approval usable; an expired one is refused", func(t *testing.T) {
		big := transferBody("bola", 50_000_000)
		ch := e.challenge(t, ada, "TRANSFER", "poor-key-001", big)
		status, out := e.do(t, ada, "POST", path, "poor-key-001", big, bio(t, ada, ch))
		assert.Equal(t, http.StatusUnprocessableEntity, status)
		assert.Equal(t, "insufficient_funds", out["error"])
		assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM approval_challenges WHERE id = $1 AND consumed_at IS NULL`, ch["challenge_id"]))

		_, err := e.pool.Exec(`UPDATE approval_challenges SET expires_at = now() - interval '1 second' WHERE id = $1`, ch["challenge_id"])
		require.NoError(t, err)
		_, out = e.do(t, ada, "POST", path, "poor-key-001", big, bio(t, ada, ch))
		assert.Equal(t, "approval_expired", out["error"])
		assert.NotEqual(t, ch["challenge_id"], e.challenge(t, ada, "TRANSFER", "poor-key-001", big)["challenge_id"], "an expired challenge is replaced")
	})

	t.Run("no self-transfers", func(t *testing.T) {
		_, out := e.do(t, ada, "POST", "/v1/approvals", "", fmt.Sprintf(`{"action":"TRANSFER","idempotency_key":"self-key-001","details":%s}`, transferBody("ada", 5)), nil)
		assert.Equal(t, "cannot_send_to_self", out["error"])
	})
}

func TestPINLifecycle(t *testing.T) {
	e := newApEnv(t, approvals.Config{PINOnlyDailyCap: 100_000})
	ngo, bola := e.user(t, "ngozi", false, 1_000_000), e.user(t, "bola", true, 1_000_000)
	details := transferBody("bola", 30_000)

	status, out := e.do(t, ngo, "POST", "/v1/me/pin", "", `{"pin":"123456"}`, nil)
	assert.Equal(t, http.StatusUnprocessableEntity, status)
	assert.Equal(t, "weak_pin", out["error"])
	status, _ = e.do(t, ngo, "POST", "/v1/me/pin", "ignored-key-1", `{"pin":"194726"}`, nil)
	require.Equal(t, http.StatusNoContent, status)
	assert.Zero(t, e.count(t, `SELECT count(*) FROM idempotency_keys`), "no hash of a PIN body is stored")
	_, out = e.do(t, ngo, "POST", "/v1/me/pin", "", `{"pin":"830275"}`, nil)
	assert.Equal(t, "pin_already_set", out["error"])
	_, me, _ := e.call(t, "GET", "/v1/me", map[string]string{"Authorization": "Bearer " + ngo.access}, "")
	assert.Equal(t, map[string]any{"pin_set": true, "pin_locked": false, "pin_setup_open": false, "approval_key": false}, me["approval"])

	// The setup window closes 30 minutes after the phone was activated.
	_, err := e.pool.Exec(`UPDATE devices SET activated_at = now() - interval '31 minutes' WHERE id = $1`, bola.device)
	require.NoError(t, err)
	_, out = e.do(t, bola, "POST", "/v1/me/pin", "", `{"pin":"194726"}`, nil)
	assert.Equal(t, "pin_setup_closed", out["error"])

	// The PIN-only cap (₦1,000 here) holds even for parallel payments.
	var wg sync.WaitGroup
	var mu sync.Mutex
	results := map[string]int{}
	for i := range 6 {
		idem := fmt.Sprintf("pin-cap-%04d", i)
		h := pin(t, ngo, e.challenge(t, ngo, "TRANSFER", idem, details), "194726")
		wg.Add(1)
		go func() {
			defer wg.Done()
			status, out := e.do(t, ngo, "POST", "/v1/transfers", idem, details, h)
			mu.Lock()
			defer mu.Unlock()
			results[fmt.Sprint(status, out["error"])]++
		}()
	}
	wg.Wait()
	assert.Equal(t, map[string]int{"201<nil>": 3, "422pin_only_limit_exceeded": 3}, normalise(results))
	assert.EqualValues(t, 910_000, e.balance(t, ngo))

	// Change the PIN with an approval; the old one stops working.
	ch := e.challenge(t, ngo, "PIN_CHANGE", "pin-change-1", `{}`)
	status, out = e.do(t, ngo, "PUT", "/v1/me/pin", "pin-change-1", `{"new_pin":"830275"}`, pin(t, ngo, ch, "194726"))
	require.Equal(t, http.StatusNoContent, status, out)
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM outbox_events WHERE topic = 'security.pin_changed'`))

	// Without the phone's signature a guess is not counted, so a thief cannot
	// lock the owner out.
	ch = e.challenge(t, ngo, "PIN_CHANGE", "pin-lock-001", `{}`)
	h := pin(t, ngo, ch, "111222")
	h["X-Approval-Signature"] = newITPhone(t).sign(t, []byte(ch["message"].(string)))
	_, out = e.do(t, ngo, "PUT", "/v1/me/pin", "pin-lock-001", `{"new_pin":"550183"}`, h)
	assert.Equal(t, "approval_invalid", out["error"])
	assert.Zero(t, e.count(t, `SELECT pin_failed_attempts FROM users WHERE id = $1`, ngo.id))

	// 20 parallel wrong guesses: at most 4 are told "wrong", then it locks once.
	results = map[string]int{}
	h = pin(t, ngo, ch, "111222")
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, out := e.do(t, ngo, "PUT", "/v1/me/pin", "pin-lock-001", `{"new_pin":"550183"}`, h)
			mu.Lock()
			defer mu.Unlock()
			results[fmt.Sprint(out["error"])]++
		}()
	}
	wg.Wait()
	assert.Equal(t, map[string]int{"wrong_pin": 4, "pin_locked": 16}, results)
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM outbox_events WHERE topic = 'security.pin_locked'`))
	_, out = e.do(t, ngo, "PUT", "/v1/me/pin", "pin-lock-001", `{"new_pin":"550183"}`, pin(t, ngo, ch, "830275"))
	assert.Equal(t, "pin_locked", out["error"], "the right PIN does not open a locked account")
}

func normalise(m map[string]int) map[string]int {
	out := map[string]int{}
	for k, v := range m {
		out[strings.ReplaceAll(k, " ", "")] += v
	}
	return out
}

func TestReplaceApprovalKey(t *testing.T) {
	e := newApEnv(t, approvals.Config{PINOnlyDailyCap: 100_000})
	ada, bola := e.user(t, "ada", true, 1_000_000), e.user(t, "bola", true, 1_000_000)
	status, _ := e.do(t, ada, "POST", "/v1/me/pin", "", `{"pin":"194726"}`, nil)
	require.Equal(t, http.StatusNoContent, status)

	// Uncapped with the original key.
	big := transferBody("bola", 150_000)
	status, out := e.do(t, ada, "POST", "/v1/transfers", "before-key-1", big, bio(t, ada, e.challenge(t, ada, "TRANSFER", "before-key-1", big)))
	require.Equal(t, http.StatusCreated, status, out)

	fresh, other := newITPhone(t), newITPhone(t)
	path := "/v1/devices/" + ada.device + "/approval-key"
	body := fmt.Sprintf(`{"public_key":%q}`, fresh.pub(t))
	ch := e.challenge(t, ada, "APPROVAL_KEY", "swap-key-001", body)
	assert.Equal(t, []any{"PIN"}, ch["methods"])
	_, out = e.do(t, ada, "PUT", path, "swap-key-001", fmt.Sprintf(`{"public_key":%q}`, other.pub(t)), pin(t, ada, ch, "194726"))
	assert.Equal(t, "approval_invalid", out["error"], "the approval names one specific key")
	status, out = e.do(t, ada, "PUT", "/v1/devices/"+bola.device+"/approval-key", "swap-key-001", body, pin(t, ada, ch, "194726"))
	assert.Equal(t, http.StatusNotFound, status, out)
	status, out = e.do(t, ada, "PUT", path, "swap-key-001", body, pin(t, ada, ch, "194726"))
	require.Equal(t, http.StatusNoContent, status, out)
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM outbox_events WHERE topic = 'security.approval_key_replaced'`))

	// The old key is dead. The new one works, under the PIN-only cap for a day.
	ch = e.challenge(t, ada, "TRANSFER", "after-key-01", big)
	_, out = e.do(t, ada, "POST", "/v1/transfers", "after-key-01", big, bio(t, ada, ch))
	assert.Equal(t, "approval_invalid", out["error"])
	ada.approval = fresh
	_, out = e.do(t, ada, "POST", "/v1/transfers", "after-key-01", big, bio(t, ada, ch))
	assert.Equal(t, "pin_only_limit_exceeded", out["error"])
	small := transferBody("bola", 90_000)
	status, out = e.do(t, ada, "POST", "/v1/transfers", "after-key-02", small, bio(t, ada, e.challenge(t, ada, "TRANSFER", "after-key-02", small)))
	assert.Equal(t, http.StatusCreated, status, out)

	// Security changes are refused during a hold; paying is not.
	_, err := e.pool.Exec(`UPDATE devices SET restricted_until = now() + interval '1 hour' WHERE id = $1`, ada.device)
	require.NoError(t, err)
	status, out = e.do(t, ada, "POST", "/v1/approvals", "", `{"action":"PIN_CHANGE","idempotency_key":"held-key-001"}`, nil)
	assert.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, "security_hold", out["error"])
}

// Two people paying each other at the same moment must not deadlock.
//
// The guarded debit must lock the payer's account FOR NO KEY UPDATE: a plain
// FOR UPDATE conflicts with the foreign-key lock an opposite transfer takes on
// the same row to insert its credit entry.
func TestCrossedTransfersDoNotDeadlock(t *testing.T) {
	e := newApEnv(t, approvals.Config{})
	ada, bola := e.user(t, "ada", true, 1_000_000), e.user(t, "bola", true, 1_000_000)
	var wg sync.WaitGroup
	for i := range 10 {
		for _, pair := range [][2]*apUser{{ada, bola}, {bola, ada}} {
			from, to := pair[0], pair[1]
			b, idem := transferBody(to.handle, 100), fmt.Sprintf("cross-%s-%d", from.handle, i)
			h := bio(t, from, e.challenge(t, from, "TRANSFER", idem, b))
			wg.Add(1)
			go func() {
				defer wg.Done()
				status, out := e.do(t, from, "POST", "/v1/transfers", idem, b, h)
				assert.Equal(t, http.StatusCreated, status, out)
			}()
		}
	}
	wg.Wait()
}

// The idempotency store keeps a plain SHA-256 of each request, from which an
// 11-digit BVN or NIN could be recovered, so identity checks must bypass it. A
// repeat is harmless: the tier never goes down.
func TestKYCLeavesNoRecoverableHash(t *testing.T) {
	e := newApEnv(t, approvals.Config{})
	ada := e.user(t, "ada", true, 0)
	for range 2 {
		status, out := e.do(t, ada, "POST", "/v1/kyc", "kyc-key-0001", `{"bvn":"22212345678"}`, nil)
		require.Equal(t, http.StatusOK, status, out)
		assert.EqualValues(t, 1, out["kyc_tier"])
	}
	assert.Zero(t, e.count(t, `SELECT count(*) FROM idempotency_keys`))
}

// Correct PINs sent at the same moment must not add up to a lockout, on their own
// or together with fewer wrong ones than the limit.
func TestParallelCorrectPINsDoNotLock(t *testing.T) {
	e := newApEnv(t, approvals.Config{PINOnlyDailyCap: 1_000_000})
	ngo := e.user(t, "ngozi", false, 1_000_000)
	e.user(t, "bola", true, 0)
	status, out := e.do(t, ngo, "POST", "/v1/me/pin", "", `{"pin":"194726"}`, nil)
	require.Equal(t, http.StatusNoContent, status, out)
	body := transferBody("bola", 100)
	for _, wrong := range []int{0, 1, 4} {
		var wg sync.WaitGroup
		var mu sync.Mutex
		results := map[string]int{}
		for i := range 20 {
			code := "194726"
			if i < wrong {
				code = "111222"
			}
			idem := fmt.Sprintf("parallel-%d-%04d", wrong, i)
			h := pin(t, ngo, e.challenge(t, ngo, "TRANSFER", idem, body), code)
			wg.Add(1)
			go func() {
				defer wg.Done()
				status, out := e.do(t, ngo, "POST", "/v1/transfers", idem, body, h)
				mu.Lock()
				defer mu.Unlock()
				results[fmt.Sprint(status, out["error"])]++
			}()
		}
		wg.Wait()
		want := map[string]int{"201<nil>": 20 - wrong}
		if wrong > 0 {
			want["403wrong_pin"] = wrong
		}
		assert.Equal(t, want, normalise(results))
	}
	assert.Zero(t, e.count(t, `SELECT count(*) FROM users WHERE pin_locked_at IS NOT NULL`))
}

// Hanging up while a PIN is being checked must not make the guess free.
func TestDisconnectedPINAttemptIsCounted(t *testing.T) {
	e := newApEnv(t, approvals.Config{PINOnlyDailyCap: 1_000_000})
	ngo := e.user(t, "ngozi", false, 1_000_000)
	e.user(t, "bola", true, 0)
	status, out := e.do(t, ngo, "POST", "/v1/me/pin", "", `{"pin":"194726"}`, nil)
	require.Equal(t, http.StatusNoContent, status, out)
	body := transferBody("bola", 100)
	h := pin(t, ngo, e.challenge(t, ngo, "TRANSFER", "hang-up-0001", body), "111222")

	// Hold the user's row so the attempt is certain to be in progress.
	tx, err := e.pool.Begin()
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.Exec(`SELECT id FROM users WHERE id = $1 FOR NO KEY UPDATE`, ngo.id)
	require.NoError(t, err)

	ctx, hangUp := context.WithCancel(context.Background())
	defer hangUp()
	caller := *e
	caller.itServer = &itServer{inbox: e.inbox, h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.h.ServeHTTP(w, r.WithContext(ctx))
	})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		caller.do(t, ngo, "POST", "/v1/transfers", "hang-up-0001", body, h)
	}()
	require.Eventually(t, func() bool {
		return e.count(t, `SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock'`) > 0
	}, 4*time.Second, 20*time.Millisecond)
	hangUp()
	select {
	case <-done:
	case <-time.After(300 * time.Millisecond):
	}
	require.NoError(t, tx.Commit())
	<-done
	assert.Equal(t, 1, e.count(t, `SELECT pin_failed_attempts FROM users WHERE id = $1`, ngo.id))
}
