//go:build integration

package api

import (
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"payments/internal/approvals"
)

const resetPath = "/v1/me/pin/reset"

// lockedUser signs up a phone without a fingerprint, sets a PIN and locks it.
func (e *apEnv) lockedUser(t *testing.T, handle string) *apUser {
	t.Helper()
	u := e.user(t, handle, false, 1_000_000)
	status, out := e.do(t, u, "POST", "/v1/me/pin", "", `{"pin":"194726"}`, nil)
	require.Equal(t, http.StatusNoContent, status, out)
	ch := e.challenge(t, u, "PIN_CHANGE", "lock-"+handle, `{}`)
	for range approvals.MaxPINAttempts {
		_, out = e.do(t, u, "PUT", "/v1/me/pin", "lock-"+handle, `{"new_pin":"550183"}`, pin(t, u, ch, "111222"))
	}
	require.Equal(t, "pin_locked", out["error"])
	return u
}

func (e *apEnv) phoneOf(t *testing.T, u *apUser) (phone string) {
	t.Helper()
	require.NoError(t, e.pool.QueryRow(`SELECT phone FROM users WHERE id = $1`, u.id).Scan(&phone))
	return phone
}

// startReset begins a reset. It first ages the codes already sent, so the
// three-codes-per-15-minutes limit does not get in the way.
func (e *apEnv) startReset(t *testing.T, u *apUser) string {
	t.Helper()
	_, err := e.pool.Exec(`UPDATE otp_challenges SET created_at = created_at - interval '1 hour' WHERE phone = $1`, e.phoneOf(t, u))
	require.NoError(t, err)
	status, out := e.do(t, u, "POST", resetPath, "", `{"password":"s3cret-pass"}`, nil)
	require.Equal(t, http.StatusOK, status, out)
	assert.Equal(t, []any{"otp", "liveness"}, out["steps"])
	return out["reset_id"].(string)
}

func (e *apEnv) resetOTP(t *testing.T, u *apUser, id string) {
	t.Helper()
	status, out := e.do(t, u, "POST", resetPath+"/"+id+"/otp", "", fmt.Sprintf(`{"code":%q}`, e.code(t, e.phoneOf(t, u))), nil)
	require.Equal(t, http.StatusOK, status, out)
	assert.Equal(t, []any{"liveness"}, out["steps"])
}

func (e *apEnv) decide(t *testing.T, id, decision string) int {
	t.Helper()
	status, _, _ := e.call(t, "POST", "/dev/liveness/"+id+"/"+decision, nil, "")
	return status
}

func (e *apEnv) resetStatus(t *testing.T, u *apUser, id string) map[string]any {
	t.Helper()
	status, out, _ := e.call(t, "GET", resetPath+"/"+id, map[string]string{"Authorization": "Bearer " + u.access}, "")
	require.Equal(t, http.StatusOK, status, out)
	return out
}

func (e *apEnv) finish(t *testing.T, u *apUser, id, newPIN string) (int, any) {
	status, out := e.do(t, u, "POST", resetPath+"/"+id+"/complete", "", fmt.Sprintf(`{"new_pin":%q}`, newPIN), nil)
	return status, out["error"]
}

func TestPINReset(t *testing.T) {
	e := newApEnv(t, approvals.Config{})
	ngo, eve := e.lockedUser(t, "ngozi"), e.user(t, "eve", false, 0)

	status, out := e.do(t, ngo, "POST", resetPath, "", `{"password":"wrong-pass"}`, nil)
	assert.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, "wrong_password", out["error"])
	assert.Zero(t, e.count(t, `SELECT count(*) FROM otp_challenges WHERE purpose = 'PIN_RESET'`), "no code without the password")
	_, login, _ := e.call(t, "POST", "/v1/auth/login", nil, `{"identifier":"ngozi","password":"s3cret-pass"}`)
	status, out, _ = e.call(t, "POST", resetPath, map[string]string{"Authorization": "Bearer " + login["token"].(string)}, `{"password":"s3cret-pass"}`)
	assert.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, "device_session_required", out["error"], "only from the account's phone")

	// No step can be skipped, and nobody else can use the reset.
	id := e.startReset(t, ngo)
	status, code := e.finish(t, ngo, id, "830275")
	assert.Equal(t, http.StatusConflict, status)
	assert.Equal(t, "pin_reset_incomplete", code)
	assert.Equal(t, http.StatusNotFound, e.decide(t, id, "pass"), "the selfie check comes after the code")
	status, out = e.do(t, ngo, "POST", resetPath+"/"+id+"/otp", "", `{"code":"abcdef"}`, nil)
	assert.Equal(t, http.StatusUnprocessableEntity, status)
	assert.Equal(t, "invalid_code", out["error"])
	e.resetOTP(t, ngo, id)
	status, code = e.finish(t, ngo, id, "830275")
	assert.Equal(t, http.StatusConflict, status, code)
	require.Equal(t, http.StatusSeeOther, e.decide(t, id, "pass"))
	assert.Empty(t, e.resetStatus(t, ngo, id)["steps"])
	status, code = e.finish(t, eve, id, "830275")
	assert.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, "pin_reset_invalid", code)

	// A weak PIN does not use the reset up. Of ten parallel finishes, one wins.
	status, code = e.finish(t, ngo, id, "123456")
	assert.Equal(t, http.StatusUnprocessableEntity, status)
	assert.Equal(t, "weak_pin", code)
	var wg sync.WaitGroup
	codes := make([]int, 10)
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i], _ = e.finish(t, ngo, id, "830275")
		}()
	}
	wg.Wait()
	won := 0
	for _, c := range codes {
		if c == http.StatusNoContent {
			won++
		} else {
			assert.Equal(t, http.StatusNotFound, c)
		}
	}
	assert.Equal(t, 1, won)
	assert.Equal(t, "COMPLETED", e.resetStatus(t, ngo, id)["status"])
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM outbox_events WHERE topic = 'security.pin_reset'`))
	assert.Zero(t, e.count(t, `SELECT count(*) FROM idempotency_keys`), "no hash of a PIN or password body is stored")

	// The lock is gone: the new PIN pays, the old one does not.
	body := transferBody("eve", 30_000)
	ch := e.challenge(t, ngo, "TRANSFER", "after-reset-1", body)
	_, out = e.do(t, ngo, "POST", "/v1/transfers", "after-reset-1", body, pin(t, ngo, ch, "194726"))
	assert.Equal(t, "wrong_pin", out["error"])
	assert.EqualValues(t, map[string]any{"attempts_left": float64(4)}, out["data"], "the count restarted")
	status, out = e.do(t, ngo, "POST", "/v1/transfers", "after-reset-1", body, pin(t, ngo, ch, "830275"))
	assert.Equal(t, http.StatusCreated, status, out)

	// Someone who missed the 30-minute setup window can still get a first PIN.
	_, err := e.pool.Exec(`UPDATE devices SET activated_at = now() - interval '1 day' WHERE id = $1`, eve.device)
	require.NoError(t, err)
	id = e.startReset(t, eve)
	e.resetOTP(t, eve, id)
	require.Equal(t, http.StatusSeeOther, e.decide(t, id, "pass"))
	status, code = e.finish(t, eve, id, "830275")
	assert.Equal(t, http.StatusNoContent, status, code)
}

func TestPINResetHoldsAndLiveness(t *testing.T) {
	e := newApEnv(t, approvals.Config{})
	ngo := e.lockedUser(t, "ngozi")

	// Refused on a phone enrolled in the last 24 hours, at the start and, if the
	// hold arrives midway, at the end.
	id := e.startReset(t, ngo)
	e.resetOTP(t, ngo, id)
	require.Equal(t, http.StatusSeeOther, e.decide(t, id, "pass"))
	_, err := e.pool.Exec(`UPDATE devices SET restricted_until = now() + interval '1 hour' WHERE id = $1`, ngo.device)
	require.NoError(t, err)
	status, code := e.finish(t, ngo, id, "830275")
	assert.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, "security_hold", code)
	status, out := e.do(t, ngo, "POST", resetPath, "", `{"password":"s3cret-pass"}`, nil)
	assert.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, "security_hold", out["error"])
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM users WHERE id = $1 AND pin_locked_at IS NOT NULL`, ngo.id), "still locked")
	_, err = e.pool.Exec(`UPDATE devices SET restricted_until = NULL WHERE id = $1`, ngo.device)
	require.NoError(t, err)

	// Starting again cancels the last reset, but not its failed selfie checks.
	id = e.startReset(t, ngo)
	e.resetOTP(t, ngo, id)
	require.Equal(t, http.StatusSeeOther, e.decide(t, id, "fail"))
	require.Equal(t, http.StatusSeeOther, e.decide(t, id, "fail"))
	next := e.startReset(t, ngo)
	assert.Equal(t, "CANCELLED", e.resetStatus(t, ngo, id)["status"])
	assert.EqualValues(t, 2, e.resetStatus(t, ngo, next)["liveness_failures"])
	e.resetOTP(t, ngo, next)
	require.Equal(t, http.StatusSeeOther, e.decide(t, next, "fail"))
	assert.Equal(t, "CANCELLED", e.resetStatus(t, ngo, next)["status"])
	assert.Equal(t, http.StatusNotFound, e.decide(t, next, "pass"))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM users WHERE id = $1 AND security_hold_until > now() + interval '23 hours'`, ngo.id))
	_, out = e.do(t, ngo, "POST", resetPath, "", `{"password":"s3cret-pass"}`, nil)
	assert.Equal(t, "security_hold", out["error"])
}
