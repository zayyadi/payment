package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// DefaultSessionTTL is how long a bearer token stays valid.
const DefaultSessionTTL = 30 * 24 * time.Hour

// Service implements registration, authentication, sessions and handle
// resolution.
type Service struct {
	store      Store
	now        func() time.Time
	newID      func(prefix string) string
	sessionTTL time.Duration
}

// Option customises the service (used in tests).
type Option func(*Service)

// WithClock overrides the time source.
func WithClock(now func() time.Time) Option { return func(s *Service) { s.now = now } }

// WithSessionTTL overrides how long issued sessions live.
func WithSessionTTL(ttl time.Duration) Option {
	return func(s *Service) {
		if ttl > 0 {
			s.sessionTTL = ttl
		}
	}
}

// NewService wires an identity service.
func NewService(store Store, opts ...Option) *Service {
	s := &Service{
		store:      store,
		now:        time.Now,
		newID:      newID,
		sessionTTL: DefaultSessionTTL,
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// RegisterInput is a new-account request.
type RegisterInput struct {
	Handle   string
	Email    string
	Phone    string
	Password string
}

// Register validates the input, stores the new user and returns the user and a
// fresh session token. Uniqueness violations surface as ErrHandleTaken,
// ErrEmailTaken or ErrPhoneTaken.
func (s *Service) Register(ctx context.Context, in RegisterInput) (*User, string, error) {
	handle, err := normalizeHandle(in.Handle)
	if err != nil {
		return nil, "", err
	}
	email, err := normalizeEmail(in.Email)
	if err != nil {
		return nil, "", err
	}
	phone, err := normalizePhone(in.Phone)
	if err != nil {
		return nil, "", err
	}
	if err := validatePassword(in.Password); err != nil {
		return nil, "", err
	}

	hash, err := HashPassword(in.Password)
	if err != nil {
		return nil, "", err
	}

	now := s.now()
	u := &User{
		ID:           s.newID("usr"),
		Handle:       handle,
		Email:        email,
		Phone:        phone,
		PasswordHash: hash,
		KYCTier:      0,
		KYCStatus:    "PENDING",
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := s.store.CreateUser(ctx, u); err != nil {
		return nil, "", err
	}
	token, err := s.issueSession(ctx, u.ID)
	if err != nil {
		return nil, "", err
	}
	return u, token, nil
}

// Login verifies an identifier (email, phone or handle) and password and returns
// the user and a fresh session token. An unknown identifier and a wrong password
// both yield ErrInvalidCredentials.
func (s *Service) Login(ctx context.Context, identifier, password string) (*User, string, error) {
	u, err := s.store.UserByLogin(ctx, normalizeIdentifier(identifier))
	if errors.Is(err, ErrNotFound) {
		return nil, "", ErrInvalidCredentials
	}
	if err != nil {
		return nil, "", err
	}
	if err := VerifyPassword(u.PasswordHash, password); err != nil {
		if errors.Is(err, ErrPasswordMismatch) {
			return nil, "", ErrInvalidCredentials
		}
		return nil, "", err
	}
	token, err := s.issueSession(ctx, u.ID)
	if err != nil {
		return nil, "", err
	}
	return u, token, nil
}

// ResolveSession returns the user for a live bearer token, or ErrSessionInvalid
// when the token is empty, unknown, revoked or expired.
func (s *Service) ResolveSession(ctx context.Context, token string) (*User, error) {
	u, _, err := s.ResolveSessionDetail(ctx, token)
	return u, err
}

// ResolveSessionDetail is ResolveSession that also returns the session, so
// callers can tell device sessions (which need request proof) from legacy ones.
func (s *Service) ResolveSessionDetail(ctx context.Context, token string) (*User, *Session, error) {
	if token == "" {
		return nil, nil, ErrSessionInvalid
	}
	sess, err := s.store.SessionByTokenHash(ctx, hashToken(token))
	if errors.Is(err, ErrNotFound) {
		return nil, nil, ErrSessionInvalid
	}
	if err != nil {
		return nil, nil, err
	}
	if !sess.RevokedAt.IsZero() || !s.now().Before(sess.ExpiresAt) {
		return nil, nil, ErrSessionInvalid
	}
	u, err := s.store.UserByID(ctx, sess.UserID)
	if errors.Is(err, ErrNotFound) {
		return nil, nil, ErrSessionInvalid
	}
	if err != nil {
		return nil, nil, err
	}
	return u, sess, nil
}

// ResolveHandle returns the user id for a @handle. The handle is normalised, so
// "@Ada" and "ada" resolve to the same account.
func (s *Service) ResolveHandle(ctx context.Context, handle string) (string, error) {
	h, err := normalizeHandle(handle)
	if err != nil {
		return "", ErrNotFound
	}
	u, err := s.store.UserByHandle(ctx, h)
	if err != nil {
		return "", err
	}
	return u.ID, nil
}

// Logout revokes the session for a bearer token. Unknown tokens are ignored.
func (s *Service) Logout(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	return s.store.RevokeSession(ctx, hashToken(token), s.now())
}

func (s *Service) issueSession(ctx context.Context, userID string) (string, error) {
	token, hash, err := newToken()
	if err != nil {
		return "", err
	}
	now := s.now()
	sess := &Session{
		ID:        s.newID("ses"),
		UserID:    userID,
		TokenHash: hash,
		CreatedAt: now,
		ExpiresAt: now.Add(s.sessionTTL),
	}
	if err := s.store.CreateSession(ctx, sess); err != nil {
		return "", err
	}
	return token, nil
}

// --- validation & identifiers ----------------------------------------------

var handleRe = regexp.MustCompile(`^[a-z0-9_]{3,30}$`)

func normalizeHandle(raw string) (string, error) {
	h := strings.ToLower(strings.TrimSpace(raw))
	h = strings.TrimPrefix(h, "@")
	if !handleRe.MatchString(h) {
		return "", ValidationError{Field: "handle", Reason: "must be 3-30 characters of a-z, 0-9 or _"}
	}
	return h, nil
}

func normalizeEmail(raw string) (string, error) {
	e := strings.ToLower(strings.TrimSpace(raw))
	at := strings.IndexByte(e, '@')
	if at <= 0 || at == len(e)-1 || !strings.Contains(e[at+1:], ".") || strings.ContainsAny(e, " \t") {
		return "", ValidationError{Field: "email", Reason: "must be a valid email address"}
	}
	return e, nil
}

func normalizePhone(raw string) (string, error) {
	var b strings.Builder
	for i, r := range strings.TrimSpace(raw) {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '+' && i == 0:
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '(' || r == ')':
			// formatting characters are ignored
		default:
			return "", ValidationError{Field: "phone", Reason: "must be a valid phone number"}
		}
	}
	p := b.String()
	digits := strings.TrimPrefix(p, "+")
	if len(digits) < 7 || len(digits) > 15 {
		return "", ValidationError{Field: "phone", Reason: "must be a valid phone number"}
	}
	return p, nil
}

func validatePassword(password string) error {
	if len(password) < 8 {
		return ValidationError{Field: "password", Reason: "must be at least 8 characters"}
	}
	if len(password) > 128 {
		return ValidationError{Field: "password", Reason: "must be at most 128 characters"}
	}
	return nil
}

// normalizeIdentifier prepares a login identifier (email, phone or handle) for
// lookup: trimmed, lower-cased and with any leading @ removed.
func normalizeIdentifier(raw string) string {
	return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(raw)), "@")
}

// --- token helpers ----------------------------------------------------------

// newToken returns a fresh opaque bearer token and its storage hash.
func newToken() (token, hash string, err error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", "", fmt.Errorf("identity: token: %w", err)
	}
	token = hex.EncodeToString(b[:])
	return token, hashToken(token), nil
}

// hashToken is the one-way hash stored for a bearer token.
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func newID(prefix string) string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	}
	return prefix + "_" + hex.EncodeToString(b[:])
}
