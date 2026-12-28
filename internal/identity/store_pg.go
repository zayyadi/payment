package identity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"payments/internal/secrets"
)

// SQLStore is the PostgreSQL implementation of Store.
type SQLStore struct {
	db  *sql.DB
	box *secrets.Box // encrypts totp_secret at rest; nil stores plaintext (tests)
}

// NewSQLStore wraps a database handle. An optional Box encrypts TOTP secrets at
// rest; without it secrets are stored as-is.
func NewSQLStore(db *sql.DB, boxes ...*secrets.Box) *SQLStore {
	s := &SQLStore{db: db}
	if len(boxes) > 0 {
		s.box = boxes[0]
	}
	return s
}

// userInsertColumns and userColumns list the same columns in the same order;
// the select form maps a NULL email (phone-first signup) to "".
const userInsertColumns = `id, handle, email, phone, password_hash, kyc_tier, kyc_status,
	totp_secret, totp_enabled, phone_verified_at, created_at, updated_at`

const userColumns = `id, handle, COALESCE(email, ''), phone, password_hash, kyc_tier, kyc_status,
	totp_secret, totp_enabled, phone_verified_at, created_at, updated_at, security_hold_until`

// execer is satisfied by *sql.DB and *sql.Tx.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// CreateUser inserts a new user, mapping uniqueness violations to the typed
// taken errors.
func (s *SQLStore) CreateUser(ctx context.Context, u *User) error {
	return s.insertUser(ctx, s.db, u)
}

func (s *SQLStore) insertUser(ctx context.Context, q execer, u *User) error {
	totpSecret := u.TOTPSecret
	if s.box != nil {
		var err error
		if totpSecret, err = s.box.Encrypt(totpSecret); err != nil {
			return fmt.Errorf("identity: encrypt totp: %w", err)
		}
	}
	_, err := q.ExecContext(ctx, `
		INSERT INTO users (`+userInsertColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
		u.ID, u.Handle, nullableString(u.Email), u.Phone, u.PasswordHash, u.KYCTier, u.KYCStatus,
		totpSecret, u.TOTPEnabled, nullableTime(u.PhoneVerifiedAt), u.CreatedAt, u.UpdatedAt,
	)
	if err != nil {
		return mapUniqueViolation(err)
	}
	return nil
}

// CreateAccount inserts the user, first device, access session and refresh
// token in one transaction (ADR 0015 §6).
func (s *SQLStore) CreateAccount(ctx context.Context, u *User, d *Device, sess *Session, r *RefreshToken) (err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("identity: begin create account: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	if err = s.insertUser(ctx, tx, u); err != nil {
		return err
	}
	if err = insertDevice(ctx, tx, d); err != nil {
		return err
	}
	if err = insertSession(ctx, tx, sess); err != nil {
		return err
	}
	if err = insertRefreshToken(ctx, tx, r); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("identity: commit create account: %w", err)
	}
	return nil
}

const deviceColumns = `id, user_id, public_key, approval_public_key, platform, model, status,
	attestation, restricted_until, created_at, activated_at, revoked_at`

func insertDevice(ctx context.Context, q execer, d *Device) error {
	_, err := q.ExecContext(ctx, `INSERT INTO devices (`+deviceColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
		d.ID, d.UserID, d.PublicKey, nullableString(d.ApprovalPublicKey), d.Platform, d.Model, d.Status,
		d.Attestation, nullableTime(d.RestrictedUntil), d.CreatedAt, nullableTime(d.ActivatedAt), nullableTime(d.RevokedAt))
	if err != nil {
		return fmt.Errorf("identity: insert device %s: %w", d.ID, err)
	}
	return nil
}

func insertRefreshToken(ctx context.Context, q execer, r *RefreshToken) error {
	_, err := q.ExecContext(ctx, `INSERT INTO refresh_tokens
		(id, family_id, user_id, device_id, token_hash, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		r.ID, r.FamilyID, r.UserID, r.DeviceID, r.TokenHash, r.CreatedAt, r.ExpiresAt)
	if err != nil {
		return fmt.Errorf("identity: insert refresh token: %w", err)
	}
	return nil
}

// ActiveDevice returns the user's ACTIVE device (devices_one_active_per_user).
func (s *SQLStore) ActiveDevice(ctx context.Context, userID string) (*Device, error) {
	var (
		d                              Device
		approval                       sql.NullString
		restricted, activated, revoked sql.NullTime
	)
	err := s.db.QueryRowContext(ctx, `SELECT `+deviceColumns+` FROM devices
		WHERE user_id = $1 AND status = 'ACTIVE'`, userID).
		Scan(&d.ID, &d.UserID, &d.PublicKey, &approval, &d.Platform, &d.Model, &d.Status,
			&d.Attestation, &restricted, &d.CreatedAt, &activated, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: active device for %s", ErrNotFound, userID)
	}
	if err != nil {
		return nil, fmt.Errorf("identity: active device %s: %w", userID, err)
	}
	d.ApprovalPublicKey = approval.String
	d.RestrictedUntil = restricted.Time
	d.ActivatedAt = activated.Time
	d.RevokedAt = revoked.Time
	return &d, nil
}

func nullableString(v string) sql.NullString { return sql.NullString{String: v, Valid: v != ""} }

func nullableTime(t time.Time) sql.NullTime { return sql.NullTime{Time: t, Valid: !t.IsZero()} }

// UserByID returns the user with the given id.
func (s *SQLStore) UserByID(ctx context.Context, id string) (*User, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE id = $1`, id)
	return s.scanUser(row, id)
}

// UserByHandle returns the user with the given handle.
func (s *SQLStore) UserByHandle(ctx context.Context, handle string) (*User, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE handle = $1`, handle)
	return s.scanUser(row, handle)
}

// UserByLogin finds a user by email, phone or handle.
func (s *SQLStore) UserByLogin(ctx context.Context, identifier string) (*User, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+userColumns+` FROM users WHERE email = $1 OR phone = $1 OR handle = $1`,
		identifier,
	)
	return s.scanUser(row, identifier)
}

// CreateSession inserts a new session.
func (s *SQLStore) CreateSession(ctx context.Context, sess *Session) error {
	return insertSession(ctx, s.db, sess)
}

func insertSession(ctx context.Context, q execer, sess *Session) error {
	kind := sess.Kind
	if kind == "" {
		kind = SessionKindLegacy
	}
	_, err := q.ExecContext(ctx, `
		INSERT INTO sessions (id, user_id, token_hash, created_at, expires_at, kind, device_id, family_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		sess.ID, sess.UserID, sess.TokenHash, sess.CreatedAt, sess.ExpiresAt,
		kind, nullableString(sess.DeviceID), nullableString(sess.FamilyID),
	)
	if err != nil {
		return fmt.Errorf("identity: create session: %w", err)
	}
	return nil
}

// SessionByTokenHash returns the session with the given token hash.
func (s *SQLStore) SessionByTokenHash(ctx context.Context, tokenHash string) (*Session, error) {
	var (
		sess               Session
		revokedAt          sql.NullTime
		deviceID, familyID sql.NullString
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT id, user_id, token_hash, created_at, expires_at, revoked_at, kind, device_id, family_id
		FROM sessions WHERE token_hash = $1`, tokenHash).
		Scan(&sess.ID, &sess.UserID, &sess.TokenHash, &sess.CreatedAt, &sess.ExpiresAt, &revokedAt,
			&sess.Kind, &deviceID, &familyID)
	sess.DeviceID = deviceID.String
	sess.FamilyID = familyID.String
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: session", ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("identity: scan session: %w", err)
	}
	if revokedAt.Valid {
		sess.RevokedAt = revokedAt.Time
	}
	return &sess, nil
}

// RevokeSession stamps revoked_at on the active session with the given token
// hash.
func (s *SQLStore) RevokeSession(ctx context.Context, tokenHash string, at time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE sessions SET revoked_at = $2 WHERE token_hash = $1 AND revoked_at IS NULL`,
		tokenHash, at,
	)
	if err != nil {
		return fmt.Errorf("identity: revoke session: %w", err)
	}
	return nil
}

// SetKYC updates a user's KYC tier and status.
func (s *SQLStore) SetKYC(ctx context.Context, userID string, tier int, status string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE users SET kyc_tier = $2, kyc_status = $3, updated_at = now() WHERE id = $1`,
		userID, tier, status,
	)
	if err != nil {
		return fmt.Errorf("identity: set kyc %s: %w", userID, err)
	}
	return nil
}

// WalletStatus returns the user's NGN wallet status, or "ACTIVE" when no wallet
// row exists yet (the ledger account is created lazily on first use).
func (s *SQLStore) WalletStatus(ctx context.Context, userID string) (string, error) {
	var status string
	err := s.db.QueryRowContext(ctx,
		`SELECT status FROM wallets WHERE user_id = $1 AND currency = 'NGN'`, userID,
	).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return "ACTIVE", nil
	}
	if err != nil {
		return "", fmt.Errorf("identity: wallet status %s: %w", userID, err)
	}
	return status, nil
}

// SetWalletStatus creates or updates the user's NGN wallet status.
func (s *SQLStore) SetWalletStatus(ctx context.Context, userID, status string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO wallets (id, user_id, currency, status)
		VALUES ($1, $2, 'NGN', $3)
		ON CONFLICT (user_id, currency) DO UPDATE SET status = EXCLUDED.status`,
		newID("wal"), userID, status,
	)
	if err != nil {
		return fmt.Errorf("identity: set wallet status %s: %w", userID, err)
	}
	return nil
}

// SetTOTP stores the user's TOTP secret (encrypted when a box is configured) and
// enabled flag.
func (s *SQLStore) SetTOTP(ctx context.Context, userID, secret string, enabled bool) error {
	stored := secret
	if s.box != nil {
		var err error
		if stored, err = s.box.Encrypt(secret); err != nil {
			return fmt.Errorf("identity: encrypt totp: %w", err)
		}
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE users SET totp_secret = $2, totp_enabled = $3, updated_at = now() WHERE id = $1`,
		userID, stored, enabled)
	if err != nil {
		return fmt.Errorf("identity: set totp %s: %w", userID, err)
	}
	return nil
}

// ListUsers returns all users ordered by id.
func (s *SQLStore) ListUsers(ctx context.Context) ([]*User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+userColumns+` FROM users ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("identity: list users: %w", err)
	}
	defer rows.Close()
	var out []*User
	for rows.Next() {
		u, err := s.scanUser(rows, "list")
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("identity: iterate users: %w", err)
	}
	return out, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func (s *SQLStore) scanUser(row rowScanner, ref string) (*User, error) {
	var (
		u             User
		phoneVerified sql.NullTime
		hold          sql.NullTime
	)
	err := row.Scan(
		&u.ID, &u.Handle, &u.Email, &u.Phone, &u.PasswordHash,
		&u.KYCTier, &u.KYCStatus, &u.TOTPSecret, &u.TOTPEnabled, &phoneVerified, &u.CreatedAt, &u.UpdatedAt, &hold,
	)
	u.PhoneVerifiedAt = phoneVerified.Time
	u.SecurityHoldUntil = hold.Time
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, ref)
	}
	if err != nil {
		return nil, fmt.Errorf("identity: scan user %s: %w", ref, err)
	}
	if s.box != nil {
		if u.TOTPSecret, err = s.box.Decrypt(u.TOTPSecret); err != nil {
			return nil, fmt.Errorf("identity: decrypt totp %s: %w", ref, err)
		}
	}
	return &u, nil
}

// mapUniqueViolation turns a Postgres unique-violation into the matching typed
// error so the API can tell the caller which field collided.
func mapUniqueViolation(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		switch pgErr.ConstraintName {
		case "users_handle_key":
			return ErrHandleTaken
		case "users_email_key":
			return ErrEmailTaken
		case "users_phone_key":
			return ErrPhoneTaken
		}
	}
	return fmt.Errorf("identity: create user: %w", err)
}
