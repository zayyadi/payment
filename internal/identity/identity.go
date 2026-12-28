// Package identity implements registration, password authentication, server-side
// sessions and @handle resolution for the NGN wallet platform (PRD F-1).
//
// Passwords are stored as Argon2id hashes. Authentication hands the client an
// opaque bearer token; only the token's SHA-256 hash is persisted, so a database
// leak does not yield usable credentials.
package identity

import (
	"context"
	"errors"
	"time"
)

// Sentinel errors mapped to HTTP status codes by the API layer.
var (
	// ErrNotFound is returned when no user matches the lookup.
	ErrNotFound = errors.New("identity: user not found")
	// ErrInvalidCredentials is returned by Login when the identifier is unknown
	// or the password is wrong. It is deliberately indistinguishable, so callers
	// cannot probe which accounts exist.
	ErrInvalidCredentials = errors.New("identity: invalid credentials")
	// ErrSessionInvalid is returned for a missing, revoked or expired session.
	ErrSessionInvalid = errors.New("identity: session invalid")
	// ErrHandleTaken, ErrEmailTaken and ErrPhoneTaken are returned by Register
	// when a uniqueness constraint is violated.
	ErrHandleTaken = errors.New("identity: handle already taken")
	ErrEmailTaken  = errors.New("identity: email already registered")
	ErrPhoneTaken  = errors.New("identity: phone already registered")
	// ErrInvalidSignupToken is returned for a signup token that is malformed,
	// tampered with or expired.
	ErrInvalidSignupToken = errors.New("identity: invalid signup token")
)

// User is a registered account.
type User struct {
	ID           string
	Handle       string
	Email        string
	Phone        string
	PasswordHash string
	KYCTier      int
	KYCStatus    string
	TOTPSecret   string
	TOTPEnabled  bool
	// PhoneVerifiedAt is set when the phone was proven by an SMS code (ADR 0015).
	PhoneVerifiedAt time.Time
	// SecurityHoldUntil blocks new devices and security changes until then
	// (ADR 0015 §6).
	SecurityHoldUntil time.Time
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// Session is a server-side login session. Only the hash of the bearer token is
// stored.
type Session struct {
	ID        string
	UserID    string
	TokenHash string
	CreatedAt time.Time
	ExpiresAt time.Time
	RevokedAt time.Time // zero value means active
	// Kind, DeviceID and FamilyID describe device-bound sessions (ADR 0015).
	// Legacy sessions have Kind SessionKindLegacy and no device.
	Kind     string
	DeviceID string
	FamilyID string
}

// Session kinds (sessions.kind).
const (
	SessionKindLegacy       = "LEGACY"
	SessionKindDevice       = "DEVICE"
	SessionKindAdminConsole = "ADMIN_CONSOLE"
)

// Store persists users and sessions.
type Store interface {
	CreateUser(ctx context.Context, u *User) error
	UserByID(ctx context.Context, id string) (*User, error)
	UserByHandle(ctx context.Context, handle string) (*User, error)
	// UserByLogin finds a user by any login identifier (email, phone or handle).
	UserByLogin(ctx context.Context, identifier string) (*User, error)

	CreateSession(ctx context.Context, s *Session) error
	SessionByTokenHash(ctx context.Context, tokenHash string) (*Session, error)
	// RevokeSession stamps revoked_at on the active session with tokenHash. It is
	// a no-op when the session is already revoked or absent.
	RevokeSession(ctx context.Context, tokenHash string, at time.Time) error

	// SetKYC updates a user's KYC tier and status.
	SetKYC(ctx context.Context, userID string, tier int, status string) error
	// WalletStatus returns the user's wallet status ("ACTIVE" when no wallet row
	// exists yet), used to enforce a freeze before debits.
	WalletStatus(ctx context.Context, userID string) (string, error)
	// SetWalletStatus creates or updates the user's NGN wallet status
	// (ACTIVE | FROZEN | CLOSED). Admin operations use it to freeze a wallet.
	SetWalletStatus(ctx context.Context, userID, status string) error

	// SetTOTP stores an admin's TOTP secret and whether 2-factor is enabled.
	SetTOTP(ctx context.Context, userID, secret string, enabled bool) error
	// ListUsers returns all users (used for scheduled jobs like statements).
	ListUsers(ctx context.Context) ([]*User, error)
}

// ValidationError describes a rejected input field so the API can return an
// actionable 422 (PRD F-1: "failed KYC shows actionable reason").
type ValidationError struct {
	Field  string
	Reason string
}

func (e ValidationError) Error() string {
	return "identity: invalid " + e.Field + ": " + e.Reason
}
