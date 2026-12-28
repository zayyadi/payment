//go:build integration

// Integration tests for the identity SQL store against a real PostgreSQL. Run
// with `make test-integration` (see docs/OPERATIONS.md §7.1).
package identity_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"payments/internal/identity"
	"payments/internal/platform/db"
	"payments/internal/secrets"
)

func startPostgres(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()
	ctx := context.Background()

	pg, err := postgres.Run(ctx, "postgres:16-alpine",
		postgres.WithDatabase("payments"),
		postgres.WithUsername("payments"),
		postgres.WithPassword("payments"),
		postgres.BasicWaitStrategies(),
	)
	testcontainers.CleanupContainer(t, pg)
	require.NoError(t, err, "start postgres container")

	dsn, err := pg.ConnectionString(ctx, "sslmode=disable")
	require.NoError(t, err)

	pool, err := db.Open(ctx, dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })

	require.NoError(t, db.Migrate(ctx, pool), "apply embedded migrations (includes 0003_sessions)")
	return pool, ctx
}

// TestPostgresIdentityLifecycle exercises the full SQL path: register, resolve
// the session, log in by each identifier, and the uniqueness rules.
func TestPostgresIdentityLifecycle(t *testing.T) {
	pool, ctx := startPostgres(t)
	svc := identity.NewService(identity.NewSQLStore(pool))

	u, token, err := svc.Register(ctx, identity.RegisterInput{
		Handle:   "ada",
		Email:    "ada@example.com",
		Phone:    "+2348010000001",
		Password: "password1",
	})
	require.NoError(t, err)
	require.NotEmpty(t, token)
	assert.Equal(t, "ada", u.Handle)
	assert.Equal(t, 0, u.KYCTier)
	assert.Equal(t, "PENDING", u.KYCStatus)

	// The issued token resolves to the same user.
	got, err := svc.ResolveSession(ctx, token)
	require.NoError(t, err)
	assert.Equal(t, u.ID, got.ID)

	// Login by email, handle and phone all work.
	for _, id := range []string{"ada@example.com", "@ada", "+2348010000001"} {
		lu, _, err := svc.Login(ctx, id, "password1")
		require.NoError(t, err, "login by %s", id)
		assert.Equal(t, u.ID, lu.ID)
	}

	// Uniqueness maps to typed errors.
	_, _, err = svc.Register(ctx, identity.RegisterInput{
		Handle: "ada", Email: "other@example.com", Phone: "+2348010000002", Password: "password1",
	})
	assert.ErrorIs(t, err, identity.ErrHandleTaken)
	_, _, err = svc.Register(ctx, identity.RegisterInput{
		Handle: "ada2", Email: "ada@example.com", Phone: "+2348010000003", Password: "password1",
	})
	assert.ErrorIs(t, err, identity.ErrEmailTaken)
	_, _, err = svc.Register(ctx, identity.RegisterInput{
		Handle: "ada3", Email: "ada3@example.com", Phone: "+2348010000001", Password: "password1",
	})
	assert.ErrorIs(t, err, identity.ErrPhoneTaken)

	// Handle resolution and logout.
	id, err := svc.ResolveHandle(ctx, "@Ada")
	require.NoError(t, err)
	assert.Equal(t, u.ID, id)

	require.NoError(t, svc.Logout(ctx, token))
	_, err = svc.ResolveSession(ctx, token)
	assert.ErrorIs(t, err, identity.ErrSessionInvalid)

	// A wrong password is indistinguishable from an unknown user.
	_, _, err = svc.Login(ctx, "ada@example.com", "wrong-password")
	assert.ErrorIs(t, err, identity.ErrInvalidCredentials)
	_, _, err = svc.Login(ctx, "ghost@example.com", "password1")
	assert.ErrorIs(t, err, identity.ErrInvalidCredentials)
}

// TestPostgresTOTPEncryptedAtRest proves the TOTP secret is encrypted in the
// database but returned in plaintext to the application.
func TestPostgresTOTPEncryptedAtRest(t *testing.T) {
	pool, ctx := startPostgres(t)
	store := identity.NewSQLStore(pool, secrets.DevBox())
	svc := identity.NewService(store)

	u, _, err := svc.Register(ctx, identity.RegisterInput{
		Handle: "totpuser", Email: "totp@example.com", Phone: "+2348010000099", Password: "password1",
	})
	require.NoError(t, err)
	const secret = "JBSWY3DPEHPK3PXP"
	require.NoError(t, store.SetTOTP(ctx, u.ID, secret, true))

	var stored string
	require.NoError(t, pool.QueryRowContext(ctx, `SELECT totp_secret FROM users WHERE id = $1`, u.ID).Scan(&stored))
	assert.True(t, strings.HasPrefix(stored, "enc:v2:"), "stored value should be encrypted, got %q", stored)
	assert.NotContains(t, stored, secret)

	got, err := store.UserByID(ctx, u.ID)
	require.NoError(t, err)
	assert.Equal(t, secret, got.TOTPSecret, "reading returns the plaintext secret")
	assert.True(t, got.TOTPEnabled)
}

// TestPostgresCreateAccountIsAtomic covers phone-first signup storage (ADR 0015
// §6, migrations 0011 and 0012): a user without email, their first device, a
// DEVICE session and a refresh token are written together, and a collision
// leaves nothing behind.
func TestPostgresCreateAccountIsAtomic(t *testing.T) {
	pool, ctx := startPostgres(t)
	store := identity.NewSQLStore(pool)
	now := time.Now().UTC().Truncate(time.Microsecond)

	account := func(n, phone string) (*identity.User, *identity.Device, *identity.Session, *identity.RefreshToken) {
		u := &identity.User{ID: "usr_" + n, Handle: "h" + n, Phone: phone, PasswordHash: "x",
			KYCStatus: "PENDING", PhoneVerifiedAt: now, CreatedAt: now, UpdatedAt: now}
		d := &identity.Device{ID: "dev_" + n, UserID: u.ID, PublicKey: "pk" + n, Platform: "ANDROID",
			Status: identity.DeviceActive, Attestation: "UNVERIFIED", CreatedAt: now, ActivatedAt: now}
		s := &identity.Session{ID: "ses_" + n, UserID: u.ID, TokenHash: "th" + n, CreatedAt: now,
			ExpiresAt: now.Add(15 * time.Minute), Kind: identity.SessionKindDevice, DeviceID: d.ID, FamilyID: "fam_" + n}
		r := &identity.RefreshToken{ID: "rtk_" + n, FamilyID: s.FamilyID, UserID: u.ID, DeviceID: d.ID,
			TokenHash: "rh" + n, CreatedAt: now, ExpiresAt: now.Add(30 * 24 * time.Hour)}
		return u, d, s, r
	}
	create := func(n, phone string) error {
		u, d, s, r := account(n, phone)
		return store.CreateAccount(ctx, u, d, s, r)
	}

	// Two users without email: NULL emails never collide.
	require.NoError(t, create("1", "+2348010000001"))
	require.NoError(t, create("2", "+2348010000002"))

	got, err := store.UserByID(ctx, "usr_1")
	require.NoError(t, err)
	assert.Equal(t, "", got.Email)
	assert.WithinDuration(t, now, got.PhoneVerifiedAt, time.Second)
	d, err := store.ActiveDevice(ctx, "usr_1")
	require.NoError(t, err)
	assert.Equal(t, "dev_1", d.ID)
	sess, err := store.SessionByTokenHash(ctx, "th1")
	require.NoError(t, err)
	assert.Equal(t, identity.SessionKindDevice, sess.Kind)
	assert.Equal(t, "dev_1", sess.DeviceID)
	assert.Equal(t, "fam_1", sess.FamilyID)

	// A phone collision is reported as ErrPhoneTaken and rolls everything back.
	err = create("3", "+2348010000001")
	assert.ErrorIs(t, err, identity.ErrPhoneTaken)
	var n int
	require.NoError(t, pool.QueryRowContext(ctx,
		`SELECT (SELECT count(*) FROM devices WHERE id = 'dev_3') + (SELECT count(*) FROM sessions WHERE id = 'ses_3')
		      + (SELECT count(*) FROM refresh_tokens WHERE id = 'rtk_3')`).Scan(&n))
	assert.Zero(t, n, "nothing from the failed account may remain")

	// Email uniqueness still holds, case-insensitively, through users_email_key.
	legacy := &identity.User{ID: "usr_4", Handle: "h4", Email: "ada@example.com", Phone: "+2348010000004",
		PasswordHash: "x", KYCStatus: "PENDING", CreatedAt: now, UpdatedAt: now}
	require.NoError(t, store.CreateUser(ctx, legacy))
	dup := *legacy
	dup.ID, dup.Handle, dup.Phone, dup.Email = "usr_5", "h5", "+2348010000005", "ADA@example.com"
	assert.ErrorIs(t, store.CreateUser(ctx, &dup), identity.ErrEmailTaken)
}
