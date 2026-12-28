//go:build integration

package api

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"payments/internal/identity"
	"payments/internal/ledger"
	"payments/internal/otp"
	"payments/internal/payments"
	"payments/internal/platform/db"
	"payments/internal/simsms"
)

type itPhone struct {
	priv *ecdsa.PrivateKey
}

func newITPhone(t *testing.T) *itPhone {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	return &itPhone{k}
}

func (p *itPhone) pub(t *testing.T) string {
	der, err := x509.MarshalPKIXPublicKey(&p.priv.PublicKey)
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(der)
}

func (p *itPhone) sign(t *testing.T, msg []byte) string {
	sum := sha256.Sum256(msg)
	sig, err := ecdsa.SignASN1(rand.Reader, p.priv, sum[:])
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(sig)
}

type itServer struct {
	h     http.Handler
	inbox *simsms.Inbox
}

func newITServer(t *testing.T) *itServer {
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
	books := ledger.New(ledger.NewMemoryStore())
	return &itServer{inbox: inbox, h: NewRouter(Deps{
		Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		Payments:    payments.NewService(newMemPayStore(), books, stubPSP{}, stubEvents{}, stubAccounts{}),
		Accounts:    stubAccounts{},
		Identity:    identity.NewService(store),
		Signup:      signup,
		DeviceAuth:  identity.NewDeviceAuth(store, store, codes),
		DevLiveness: true,
		SMSInbox:    inbox,
		Idempotency: newMemIdem(),
	})}
}

func (s *itServer) call(t *testing.T, method, path string, headers map[string]string, body string) (int, map[string]any, http.Header) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	out := map[string]any{}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out, rec.Header()
}

func (s *itServer) code(t *testing.T, phone string) string {
	msgs := s.inbox.Recent(phone, 1)
	require.NotEmpty(t, msgs)
	m := apiCodeRe.FindStringSubmatch(msgs[0].Body)
	require.NotNil(t, m, "no code in %q", msgs[0].Body)
	return m[1]
}

func (s *itServer) nonce(t *testing.T) string {
	status, out, _ := s.call(t, http.MethodGet, "/v1/auth/nonce", nil, "")
	require.Equal(t, http.StatusOK, status)
	return out["nonce"].(string)
}

// signed sends a state-changing request with the device headers.
func (s *itServer) signed(t *testing.T, p *itPhone, deviceID, access, method, path, idem, body string, ts int64) (int, map[string]any) {
	tsS := strconv.FormatInt(ts, 10)
	sig := p.sign(t, identity.RequestMessage(method, path, tsS, idem, []byte(body)))
	status, out, _ := s.call(t, method, path, map[string]string{
		"Authorization": "Bearer " + access, "Idempotency-Key": idem,
		"X-Device-Id": deviceID, "X-Device-Ts": tsS, "X-Device-Signature": sig,
	}, body)
	return status, out
}

func TestDeviceAuthOverHTTP(t *testing.T) {
	s := newITServer(t)
	phone := newITPhone(t)

	// Signup, with the code read from the simulated inbox.
	_, start, _ := s.call(t, http.MethodPost, "/v1/auth/signup/start", nil, `{"phone":"08032220001"}`)
	_, ver, _ := s.call(t, http.MethodPost, "/v1/auth/signup/verify", nil,
		fmt.Sprintf(`{"otp_id":%q,"code":%q}`, start["otp_id"], s.code(t, "+2348032220001")))
	status, acct, hdr := s.call(t, http.MethodPost, "/v1/auth/signup/complete", nil, fmt.Sprintf(
		`{"signup_token":%q,"handle":"ada","password":"s3cret-pass","device":{"public_key":%q,"platform":"ANDROID"}}`,
		ver["signup_token"], phone.pub(t)))
	require.Equal(t, http.StatusCreated, status, acct)
	access, refresh, deviceID := acct["access_token"].(string), acct["refresh_token"].(string), acct["device_id"].(string)
	assert.NotEmpty(t, hdr.Get("X-Server-Time"))

	// Reads need only the bearer token.
	status, me, _ := s.call(t, http.MethodGet, "/v1/me", map[string]string{"Authorization": "Bearer " + access}, "")
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, deviceID, me["device_id"])

	// A state-changing request without a device signature is refused...
	body := `{"recipient_handle":"@nobody","amount":100}`
	status, out, _ := s.call(t, http.MethodPost, "/v1/transfers",
		map[string]string{"Authorization": "Bearer " + access, "Idempotency-Key": "t1"}, body)
	assert.Equal(t, http.StatusUnauthorized, status)
	assert.Equal(t, "device_proof_required", out["error"])
	// ...signed, it reaches the handler (which rejects the unknown recipient)...
	now := time.Now().Unix()
	status, out = s.signed(t, phone, deviceID, access, http.MethodPost, "/v1/transfers", "t2", body, now)
	assert.Equal(t, http.StatusUnprocessableEntity, status, out)
	// ...a signature from another key or over another body is refused...
	status, _ = s.signed(t, newITPhone(t), deviceID, access, http.MethodPost, "/v1/transfers", "t3", body, now)
	assert.Equal(t, http.StatusUnauthorized, status)
	// ...and a wrong clock gets clock_skew with the server time.
	status, out = s.signed(t, phone, deviceID, access, http.MethodPost, "/v1/transfers", "t4", body, now-3600)
	assert.Equal(t, http.StatusUnauthorized, status)
	assert.Equal(t, "clock_skew", out["error"])

	// Refresh with a nonce and the device key.
	n := s.nonce(t)
	status, rot, _ := s.call(t, http.MethodPost, "/v1/auth/refresh", nil, fmt.Sprintf(
		`{"refresh_token":%q,"device_id":%q,"nonce":%q,"signature":%q}`,
		refresh, deviceID, n, phone.sign(t, identity.RefreshMessage(deviceID, n, refresh))))
	require.Equal(t, http.StatusOK, status, rot)
	assert.NotEqual(t, refresh, rot["refresh_token"])

	// Log in on the active device.
	n = s.nonce(t)
	status, login, _ := s.call(t, http.MethodPost, "/v1/auth/login", nil, fmt.Sprintf(
		`{"identifier":"0803 222 0001","password":"s3cret-pass","device_id":%q,"nonce":%q,"signature":%q}`,
		deviceID, n, phone.sign(t, identity.LoginMessage(deviceID, n))))
	require.Equal(t, http.StatusOK, status, login)

	// A new phone: password -> 202 enrollment, code, liveness by hand, complete.
	newPhone := newITPhone(t)
	n = s.nonce(t)
	status, enr, _ := s.call(t, http.MethodPost, "/v1/auth/login", nil, fmt.Sprintf(
		`{"identifier":"ada","password":"s3cret-pass","device":{"public_key":%q,"platform":"IOS"},"nonce":%q,"signature":%q}`,
		newPhone.pub(t), n, newPhone.sign(t, identity.LoginMessage("new", n))))
	require.Equal(t, http.StatusAccepted, status, enr)
	assert.Nil(t, enr["access_token"])
	enrID := enr["enrollment_id"].(string)
	step := func(code string) string {
		n := s.nonce(t)
		return fmt.Sprintf(`{"nonce":%q,"signature":%q,"code":%q}`, n, newPhone.sign(t, identity.EnrollMessage(enrID, n)), code)
	}
	status, enr, _ = s.call(t, http.MethodPost, "/v1/devices/enrollments/"+enrID+"/otp", nil, step(s.code(t, "+2348032220001")))
	require.Equal(t, http.StatusOK, status, enr)
	assert.Equal(t, []any{"liveness"}, enr["steps"])

	status, _, _ = s.call(t, http.MethodPost, "/v1/devices/enrollments/"+enrID+"/complete", nil, step(""))
	assert.Equal(t, http.StatusConflict, status, "liveness not yet passed")

	req := httptest.NewRequest(http.MethodGet, "/dev/liveness", nil)
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	require.Contains(t, rec.Body.String(), enrID)
	status, _, _ = s.call(t, http.MethodPost, "/dev/liveness/"+enrID+"/pass", nil, "")
	assert.Equal(t, http.StatusSeeOther, status)

	status, done, _ := s.call(t, http.MethodPost, "/v1/devices/enrollments/"+enrID+"/complete", nil, step(""))
	require.Equal(t, http.StatusOK, status, done)
	newAccess, newDevice := done["access_token"].(string), done["device_id"].(string)

	// The old phone is signed out; the new one works.
	status, _, _ = s.call(t, http.MethodGet, "/v1/me", map[string]string{"Authorization": "Bearer " + rot["access_token"].(string)}, "")
	assert.Equal(t, http.StatusUnauthorized, status)
	status, _ = s.signed(t, newPhone, newDevice, newAccess, http.MethodPost, "/v1/auth/logout", "", "", time.Now().Unix())
	assert.Equal(t, http.StatusNoContent, status)
	status, _, _ = s.call(t, http.MethodGet, "/v1/me", map[string]string{"Authorization": "Bearer " + newAccess}, "")
	assert.Equal(t, http.StatusUnauthorized, status, "logout revokes the session")
}
