//go:build integration

package identity_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"regexp"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"payments/internal/identity"
	"payments/internal/otp"
)

// --- fixtures ------------------------------------------------------------------

type phoneKey struct{ priv *ecdsa.PrivateKey }

func newPhoneKey(t *testing.T) *phoneKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	return &phoneKey{k}
}

func (k *phoneKey) public(t *testing.T) string {
	der, err := x509.MarshalPKIXPublicKey(&k.priv.PublicKey)
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(der)
}

func (k *phoneKey) sign(t *testing.T, msg []byte) string {
	sum := sha256.Sum256(msg)
	sig, err := ecdsa.SignASN1(rand.Reader, k.priv, sum[:])
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(sig)
}

type smsBox struct {
	mu   sync.Mutex
	last map[string]string
}

var codeRe = regexp.MustCompile(`\b(\d{6})\b`)

func (b *smsBox) SendSMS(_ context.Context, phone, body string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.last == nil {
		b.last = map[string]string{}
	}
	b.last[phone] = body
	return nil
}

func (b *smsBox) code(t *testing.T, phone string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	m := codeRe.FindStringSubmatch(b.last[phone])
	require.NotNil(t, m, "no code sent to %s", phone)
	return m[1]
}

type authFixture struct {
	pool   *sql.DB
	store  *identity.SQLStore
	auth   *identity.DeviceAuth
	signup *identity.Signup
	users  *identity.Service
	sms    *smsBox
	clock  time.Time
}

func newAuthFixture(t *testing.T) (*authFixture, context.Context) {
	pool, ctx := startPostgres(t)
	f := &authFixture{pool: pool, store: identity.NewSQLStore(pool), sms: &smsBox{},
		clock: time.Now().UTC().Truncate(time.Second)}
	now := func() time.Time { return f.clock }
	codes, err := otp.NewService(otp.NewSQLStore(pool), f.sms,
		otp.Config{HMACKey: []byte("device-auth-it-otp-key-0123456789"), PerPhoneShort: 50, PerPhoneDay: 100}, otp.WithClock(now))
	require.NoError(t, err)
	f.signup, err = identity.NewSignup(f.store, f.store, codes, []byte("device-auth-it-signup-key-0123456"), identity.WithSignupClock(now))
	require.NoError(t, err)
	f.auth = identity.NewDeviceAuth(f.store, f.store, codes, identity.WithDeviceAuthClock(now))
	f.users = identity.NewService(f.store, identity.WithClock(now))
	return f, ctx
}

// account signs up phone with key k and returns the token pair.
func (f *authFixture) account(t *testing.T, ctx context.Context, phone, handle string, k *phoneKey) *identity.TokenPair {
	t.Helper()
	otpID, err := f.signup.Start(ctx, phone)
	require.NoError(t, err)
	norm, _ := identity.NormalizeNigerianPhone(phone)
	tok, err := f.signup.Verify(ctx, otpID, f.sms.code(t, norm))
	require.NoError(t, err)
	_, pair, err := f.signup.Complete(ctx, identity.CompleteSignupInput{SignupToken: tok, Handle: handle,
		Password: "s3cret-pass", Device: identity.DeviceInput{PublicKey: k.public(t), Platform: "ANDROID"}})
	require.NoError(t, err)
	return pair
}

func (f *authFixture) nonce(t *testing.T, ctx context.Context) string {
	n, _, err := f.auth.NewNonce(ctx)
	require.NoError(t, err)
	return n
}

func (f *authFixture) refresh(t *testing.T, ctx context.Context, k *phoneKey, deviceID, token string) (*identity.TokenPair, error) {
	n := f.nonce(t, ctx)
	return f.auth.Refresh(ctx, identity.RefreshInput{RefreshToken: token, DeviceID: deviceID, Nonce: n,
		Signature: k.sign(t, identity.RefreshMessage(deviceID, n, token))})
}

// --- tests ------------------------------------------------------------------------

func TestPostgresDeviceLoginAndNonces(t *testing.T) {
	f, ctx := newAuthFixture(t)
	k := newPhoneKey(t)
	first := f.account(t, ctx, "08031110001", "ada", k)

	n := f.nonce(t, ctx)
	in := identity.DeviceLoginInput{Identifier: "0803 111 0001", Password: "s3cret-pass", DeviceID: first.DeviceID,
		Nonce: n, Signature: k.sign(t, identity.LoginMessage(first.DeviceID, n))}
	res, err := f.auth.Login(ctx, in)
	require.NoError(t, err)
	require.NotNil(t, res.Pair)
	assert.Nil(t, res.Enrollment)
	_, err = f.users.ResolveSession(ctx, res.Pair.AccessToken)
	assert.NoError(t, err)

	// The nonce is single-use.
	_, err = f.auth.Login(ctx, in)
	assert.ErrorIs(t, err, identity.ErrInvalidNonce)

	// A signature from another key is refused.
	n = f.nonce(t, ctx)
	in.Nonce, in.Signature = n, newPhoneKey(t).sign(t, identity.LoginMessage(first.DeviceID, n))
	_, err = f.auth.Login(ctx, in)
	assert.ErrorIs(t, err, identity.ErrDeviceProof)

	// A wrong password is refused before any device check.
	n = f.nonce(t, ctx)
	in.Nonce, in.Password, in.Signature = n, "wrong-pass", k.sign(t, identity.LoginMessage(first.DeviceID, n))
	_, err = f.auth.Login(ctx, in)
	assert.ErrorIs(t, err, identity.ErrInvalidCredentials)

	// Nonces expire after a minute.
	n = f.nonce(t, ctx)
	f.clock = f.clock.Add(61 * time.Second)
	in.Nonce, in.Password, in.Signature = n, "s3cret-pass", k.sign(t, identity.LoginMessage(first.DeviceID, n))
	_, err = f.auth.Login(ctx, in)
	assert.ErrorIs(t, err, identity.ErrInvalidNonce)
}

func TestPostgresRefreshRotationAndReuse(t *testing.T) {
	f, ctx := newAuthFixture(t)
	k := newPhoneKey(t)
	p0 := f.account(t, ctx, "08031110002", "bola", k)

	p1, err := f.refresh(t, ctx, k, p0.DeviceID, p0.RefreshToken)
	require.NoError(t, err)
	assert.NotEqual(t, p0.RefreshToken, p1.RefreshToken)

	// Retry of p0 within the grace window: a new pair, p1's refresh token dies.
	f.clock = f.clock.Add(30 * time.Second)
	p1b, err := f.refresh(t, ctx, k, p0.DeviceID, p0.RefreshToken)
	require.NoError(t, err)
	_, err = f.refresh(t, ctx, k, p0.DeviceID, p1.RefreshToken)
	assert.ErrorIs(t, err, identity.ErrInvalidRefresh, "the replaced successor is revoked")

	// p1b rotates normally.
	p2, err := f.refresh(t, ctx, k, p0.DeviceID, p1b.RefreshToken)
	require.NoError(t, err)

	// Reuse of p1b after the grace window is theft: the whole family dies.
	f.clock = f.clock.Add(2 * time.Minute)
	_, err = f.refresh(t, ctx, k, p0.DeviceID, p1b.RefreshToken)
	assert.ErrorIs(t, err, identity.ErrRefreshReused)
	_, err = f.refresh(t, ctx, k, p0.DeviceID, p2.RefreshToken)
	assert.ErrorIs(t, err, identity.ErrInvalidRefresh)
	_, err = f.users.ResolveSession(ctx, p2.AccessToken)
	assert.ErrorIs(t, err, identity.ErrSessionInvalid)

	var events int
	require.NoError(t, f.pool.QueryRowContext(ctx,
		`SELECT count(*) FROM outbox_events WHERE topic = 'security.token_reuse'`).Scan(&events))
	assert.Equal(t, 1, events)
}

func TestPostgresRefreshNeedsDeviceKey(t *testing.T) {
	f, ctx := newAuthFixture(t)
	k := newPhoneKey(t)
	p0 := f.account(t, ctx, "08031110003", "chidi", k)
	_, err := f.refresh(t, ctx, newPhoneKey(t), p0.DeviceID, p0.RefreshToken)
	assert.ErrorIs(t, err, identity.ErrDeviceProof, "a stolen refresh token is useless without the key")
	_, err = f.refresh(t, ctx, k, p0.DeviceID, p0.RefreshToken)
	assert.NoError(t, err, "the real phone can still refresh")
}

func TestPostgresConcurrentRefreshRotatesOnce(t *testing.T) {
	f, ctx := newAuthFixture(t)
	k := newPhoneKey(t)
	p0 := f.account(t, ctx, "08031110004", "dayo", k)
	var wg sync.WaitGroup
	results := make([]error, 8)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, results[i] = f.refresh(t, ctx, k, p0.DeviceID, p0.RefreshToken)
		}(i)
	}
	wg.Wait()
	for _, err := range results {
		assert.NoError(t, err, "parallel retries inside the grace window are not theft")
	}
	var live int
	require.NoError(t, f.pool.QueryRowContext(ctx, `SELECT count(*) FROM refresh_tokens
		WHERE family_id = (SELECT family_id FROM refresh_tokens WHERE device_id = $1 LIMIT 1)
		  AND used_at IS NULL AND revoked_at IS NULL`, p0.DeviceID).Scan(&live))
	assert.Equal(t, 1, live, "exactly one live refresh token remains")
}

func TestPostgresNewDeviceEnrollment(t *testing.T) {
	f, ctx := newAuthFixture(t)
	oldKey, newKey := newPhoneKey(t), newPhoneKey(t)
	old := f.account(t, ctx, "08031110005", "efe", oldKey)

	n := f.nonce(t, ctx)
	res, err := f.auth.Login(ctx, identity.DeviceLoginInput{Identifier: "efe", Password: "s3cret-pass",
		NewDevice: &identity.DeviceInput{PublicKey: newKey.public(t), Platform: "IOS", Model: "iPhone 12"},
		Nonce:     n, Signature: newKey.sign(t, identity.LoginMessage("new", n))})
	require.NoError(t, err)
	require.Nil(t, res.Pair, "a new device never gets tokens from the password alone")
	e := res.Enrollment
	assert.Equal(t, []string{"otp", "liveness"}, e.Steps())

	step := func(k *phoneKey) identity.EnrollmentStep {
		n := f.nonce(t, ctx)
		return identity.EnrollmentStep{EnrollmentID: e.ID, Nonce: n, Signature: k.sign(t, identity.EnrollMessage(e.ID, n))}
	}
	// Only the new phone can drive the enrollment.
	_, err = f.auth.EnrollmentOTP(ctx, step(oldKey), f.sms.code(t, "+2348031110005"))
	assert.ErrorIs(t, err, identity.ErrDeviceProof)

	e, err = f.auth.EnrollmentOTP(ctx, step(newKey), f.sms.code(t, "+2348031110005"))
	require.NoError(t, err)
	assert.Equal(t, []string{"liveness"}, e.Steps())
	_, _, err = f.auth.CompleteEnrollment(ctx, step(newKey))
	assert.ErrorIs(t, err, identity.ErrEnrollmentIncomplete)

	open, err := f.auth.OpenLivenessEnrollments(ctx)
	require.NoError(t, err)
	require.Len(t, open, 1)
	_, err = f.auth.DecideLiveness(ctx, e.ID, true)
	require.NoError(t, err)

	u, pair, err := f.auth.CompleteEnrollment(ctx, step(newKey))
	require.NoError(t, err)
	assert.Equal(t, "efe", u.Handle)

	// The old phone is locked out; the new one is active but restricted.
	_, err = f.users.ResolveSession(ctx, old.AccessToken)
	assert.ErrorIs(t, err, identity.ErrSessionInvalid)
	_, err = f.refresh(t, ctx, oldKey, old.DeviceID, old.RefreshToken)
	assert.ErrorIs(t, err, identity.ErrInvalidRefresh)
	d, err := f.store.ActiveDevice(ctx, u.ID)
	require.NoError(t, err)
	assert.Equal(t, pair.DeviceID, d.ID)
	assert.WithinDuration(t, f.clock.Add(24*time.Hour), d.RestrictedUntil, time.Second)
	var events int
	require.NoError(t, f.pool.QueryRowContext(ctx, `SELECT count(*) FROM outbox_events WHERE topic = 'device.enrolled'`).Scan(&events))
	assert.Equal(t, 1, events)

	// The enrollment cannot be completed twice.
	_, _, err = f.auth.CompleteEnrollment(ctx, step(newKey))
	assert.ErrorIs(t, err, identity.ErrEnrollmentInvalid)
}

func TestPostgresLivenessFailuresHoldAccount(t *testing.T) {
	f, ctx := newAuthFixture(t)
	k := newPhoneKey(t)
	f.account(t, ctx, "08031110006", "funmi", k)

	start := func() *identity.Enrollment {
		attacker := newPhoneKey(t)
		n := f.nonce(t, ctx)
		res, err := f.auth.Login(ctx, identity.DeviceLoginInput{Identifier: "funmi", Password: "s3cret-pass",
			NewDevice: &identity.DeviceInput{PublicKey: attacker.public(t), Platform: "ANDROID"},
			Nonce:     n, Signature: attacker.sign(t, identity.LoginMessage("new", n))})
		require.NoError(t, err)
		n = f.nonce(t, ctx)
		e, err := f.auth.EnrollmentOTP(ctx, identity.EnrollmentStep{EnrollmentID: res.Enrollment.ID, Nonce: n,
			Signature: attacker.sign(t, identity.EnrollMessage(res.Enrollment.ID, n))}, f.sms.code(t, "+2348031110006"))
		require.NoError(t, err)
		return e
	}
	e := start()
	for i := 0; i < 3; i++ {
		got, err := f.auth.DecideLiveness(ctx, e.ID, false)
		require.NoError(t, err)
		assert.Equal(t, i == 2, !got.CancelledAt.IsZero())
	}
	_, err := f.auth.DecideLiveness(ctx, e.ID, true)
	assert.ErrorIs(t, err, identity.ErrEnrollmentInvalid, "a cancelled enrollment cannot be revived")

	// The account is on hold: no new device for 24 hours.
	attacker := newPhoneKey(t)
	n := f.nonce(t, ctx)
	_, err = f.auth.Login(ctx, identity.DeviceLoginInput{Identifier: "funmi", Password: "s3cret-pass",
		NewDevice: &identity.DeviceInput{PublicKey: attacker.public(t), Platform: "ANDROID"},
		Nonce:     n, Signature: attacker.sign(t, identity.LoginMessage("new", n))})
	assert.ErrorIs(t, err, identity.ErrSecurityHold)
}

func TestPostgresRequestProofAndLogout(t *testing.T) {
	f, ctx := newAuthFixture(t)
	k := newPhoneKey(t)
	p := f.account(t, ctx, "08031110007", "gbenga", k)
	_, sess, err := f.users.ResolveSessionDetail(ctx, p.AccessToken)
	require.NoError(t, err)

	body := []byte(`{"amount_kobo":5000}`)
	ts := f.clock.Unix()
	proof := identity.RequestProof{DeviceID: p.DeviceID, Timestamp: itoa(ts), Method: "POST", Path: "/v1/transfers",
		IdemKey: "k1", Body: body}
	proof.Signature = k.sign(t, identity.RequestMessage("POST", "/v1/transfers", itoa(ts), "k1", body))
	assert.NoError(t, f.auth.VerifyRequest(ctx, sess, proof))

	tampered := proof
	tampered.Body = []byte(`{"amount_kobo":500000}`)
	assert.ErrorIs(t, f.auth.VerifyRequest(ctx, sess, tampered), identity.ErrDeviceProof)

	f.clock = f.clock.Add(6 * time.Minute)
	assert.ErrorIs(t, f.auth.VerifyRequest(ctx, sess, proof), identity.ErrClockSkew)

	// Logout kills the family: access and refresh.
	f.clock = f.clock.Add(-6 * time.Minute)
	require.NoError(t, f.auth.Logout(ctx, p.AccessToken))
	_, err = f.users.ResolveSession(ctx, p.AccessToken)
	assert.ErrorIs(t, err, identity.ErrSessionInvalid)
	_, err = f.refresh(t, ctx, k, p.DeviceID, p.RefreshToken)
	assert.ErrorIs(t, err, identity.ErrInvalidRefresh)
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
