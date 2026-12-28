package identity

import (
	"context"
	"strings"
	"time"
	"unicode"

	"payments/internal/devicekey"
)

// Device states (devices.status).
const (
	DevicePending = "PENDING"
	DeviceActive  = "ACTIVE"
	DeviceRevoked = "REVOKED"
)

// Device is a phone holding a hardware device key (ADR 0015 §1).
type Device struct {
	ID                string
	UserID            string
	PublicKey         string // device key, base64 SPKI DER (P-256)
	ApprovalPublicKey string // biometric-bound approval key; empty when the phone has none
	Platform          string // ANDROID | IOS
	Model             string
	Status            string
	Attestation       string
	RestrictedUntil   time.Time // zero = no new-device restriction
	CreatedAt         time.Time
	ActivatedAt       time.Time
	RevokedAt         time.Time
}

// RefreshToken is one rotating refresh token; only its hash is stored.
type RefreshToken struct {
	ID          string
	FamilyID    string
	UserID      string
	DeviceID    string
	TokenHash   string
	CreatedAt   time.Time
	ExpiresAt   time.Time
	UsedAt      time.Time
	SuccessorID string
	RevokedAt   time.Time
}

// TokenPair is what a device login returns to the app.
type TokenPair struct {
	AccessToken      string
	AccessExpiresAt  time.Time
	RefreshToken     string
	RefreshExpiresAt time.Time
	DeviceID         string
}

// AccountStore persists device-bound accounts. Its writes are atomic: a crash
// never leaves a user without a device or a device without its session.
type AccountStore interface {
	// CreateAccount inserts the user, their first (ACTIVE) device, the access
	// session and the refresh token in one transaction. Uniqueness violations
	// surface as ErrHandleTaken, ErrEmailTaken or ErrPhoneTaken.
	CreateAccount(ctx context.Context, u *User, d *Device, s *Session, r *RefreshToken) error
	// ActiveDevice returns the user's ACTIVE device, or ErrNotFound.
	ActiveDevice(ctx context.Context, userID string) (*Device, error)
}

// Token lifetimes (ADR 0015 §5).
const (
	DefaultAccessTTL  = 15 * time.Minute
	DefaultRefreshTTL = 30 * 24 * time.Hour
)

// DeviceInput is the device the app registers at signup or enrollment.
type DeviceInput struct {
	PublicKey         string
	ApprovalPublicKey string
	Platform          string
	Model             string
}

const maxModelLen = 64

// validate checks the keys parse as P-256, the platform is known and the model
// is printable, returning a normalised copy.
func (in DeviceInput) validate() (DeviceInput, error) {
	out := in
	out.Platform = strings.ToUpper(strings.TrimSpace(in.Platform))
	if out.Platform != "ANDROID" && out.Platform != "IOS" {
		return out, ValidationError{Field: "device.platform", Reason: "must be ANDROID or IOS"}
	}
	if _, err := devicekey.ParsePublicKey(in.PublicKey); err != nil {
		return out, ValidationError{Field: "device.public_key", Reason: "must be a base64 SPKI ECDSA P-256 key"}
	}
	if in.ApprovalPublicKey != "" {
		if _, err := devicekey.ParsePublicKey(in.ApprovalPublicKey); err != nil {
			return out, ValidationError{Field: "device.approval_public_key", Reason: "must be a base64 SPKI ECDSA P-256 key"}
		}
		if in.ApprovalPublicKey == in.PublicKey {
			return out, ValidationError{Field: "device.approval_public_key", Reason: "must differ from the device key"}
		}
	}
	out.Model = strings.TrimSpace(in.Model)
	if len(out.Model) > maxModelLen || strings.IndexFunc(out.Model, unicode.IsControl) >= 0 {
		return out, ValidationError{Field: "device.model", Reason: "must be at most 64 printable characters"}
	}
	return out, nil
}

// newDeviceSession builds a fresh access session and refresh token for a device
// in a new family, and the pair handed to the app.
func newDeviceSession(userID, deviceID string, now time.Time, accessTTL, refreshTTL time.Duration, id func(string) string) (*Session, *RefreshToken, *TokenPair, error) {
	access, accessHash, err := newToken()
	if err != nil {
		return nil, nil, nil, err
	}
	refresh, refreshHash, err := newToken()
	if err != nil {
		return nil, nil, nil, err
	}
	family := id("fam")
	sess := &Session{
		ID: id("ses"), UserID: userID, TokenHash: accessHash,
		CreatedAt: now, ExpiresAt: now.Add(accessTTL),
		Kind: SessionKindDevice, DeviceID: deviceID, FamilyID: family,
	}
	rt := &RefreshToken{
		ID: id("rtk"), FamilyID: family, UserID: userID, DeviceID: deviceID,
		TokenHash: refreshHash, CreatedAt: now, ExpiresAt: now.Add(refreshTTL),
	}
	pair := &TokenPair{
		AccessToken: access, AccessExpiresAt: sess.ExpiresAt,
		RefreshToken: refresh, RefreshExpiresAt: rt.ExpiresAt,
		DeviceID: deviceID,
	}
	return sess, rt, pair, nil
}
