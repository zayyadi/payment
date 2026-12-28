// Package otp issues and verifies one-time SMS codes for signup, new-device
// enrollment and resets (ADR 0015 §9).
//
// Only an HMAC of each code is stored. Verification counts the attempt
// atomically before comparing, so parallel guesses cannot exceed the limit.
// Sending is limited per phone and by a global daily budget, which caps the
// cost of SMS-pumping fraud.
package otp

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"time"
)

// Purpose says what a code unlocks. A code for one purpose is never accepted
// for another (callers check Challenge.Purpose).
type Purpose string

const (
	PurposeSignup        Purpose = "SIGNUP"
	PurposeDeviceEnroll  Purpose = "DEVICE_ENROLL"
	PurposePINReset      Purpose = "PIN_RESET"
	PurposePasswordReset Purpose = "PASSWORD_RESET"
)

func (p Purpose) valid() bool {
	switch p {
	case PurposeSignup, PurposeDeviceEnroll, PurposePINReset, PurposePasswordReset:
		return true
	}
	return false
}

// Sentinel errors.
var (
	ErrNotFound        = errors.New("otp: challenge not found")
	ErrInvalidCode     = errors.New("otp: invalid code")
	ErrExpired         = errors.New("otp: code expired")
	ErrLocked          = errors.New("otp: too many attempts")
	ErrRateLimited     = errors.New("otp: too many codes sent to this phone")
	ErrBudgetExhausted = errors.New("otp: daily SMS budget exhausted")
)

// Challenge is one issued code.
type Challenge struct {
	ID           string
	Purpose      Purpose
	UserID       string // empty for signup
	EnrollmentID string
	Phone        string // E.164
	CodeHMAC     string
	Attempts     int
	ExpiresAt    time.Time
	ConsumedAt   time.Time // zero = unused
	CreatedAt    time.Time
}

// Store persists challenges.
type Store interface {
	Create(ctx context.Context, c *Challenge) error
	Get(ctx context.Context, id string) (*Challenge, error)
	// IncrementAttempt atomically adds one attempt to an unconsumed challenge
	// whose attempts are below max, returning the new count. ok is false when
	// the challenge is missing, consumed or already at max.
	IncrementAttempt(ctx context.Context, id string, max int) (attempts int, ok bool, err error)
	// Consume marks the challenge used. ok is false if it was already used.
	Consume(ctx context.Context, id string, at time.Time) (ok bool, err error)
	// CountSentSince counts challenges created for phone at or after since.
	CountSentSince(ctx context.Context, phone string, since time.Time) (int, error)
	// CountAllSince counts all challenges created at or after since.
	CountAllSince(ctx context.Context, since time.Time) (int, error)
}

// SMS sends a text message. It is satisfied by an adapter over the
// notifications package's Termii sender, wired in main.
type SMS interface {
	SendSMS(ctx context.Context, phone, body string) error
}

// DefaultTTL is how long a code stays valid unless Config.TTL overrides it.
const DefaultTTL = 5 * time.Minute

// Config tunes the service. Zero values take the ADR 0015 defaults.
type Config struct {
	HMACKey       []byte        // at least 32 bytes; from OTP_HMAC_KEY
	TTL           time.Duration // default DefaultTTL
	MaxAttempts   int           // default 5
	PerPhoneShort int           // default 3 per 15 minutes
	PerPhoneDay   int           // default 10 per 24 hours
	DailyBudget   int           // default 5000 per 24 hours, across all phones
}

const shortWindow = 15 * time.Minute

func (c *Config) defaults() {
	if c.TTL <= 0 {
		c.TTL = DefaultTTL
	}
	if c.MaxAttempts <= 0 {
		c.MaxAttempts = 5
	}
	if c.PerPhoneShort <= 0 {
		c.PerPhoneShort = 3
	}
	if c.PerPhoneDay <= 0 {
		c.PerPhoneDay = 10
	}
	if c.DailyBudget <= 0 {
		c.DailyBudget = 5000
	}
}

// Service issues and verifies codes.
type Service struct {
	store Store
	sms   SMS
	cfg   Config
	now   func() time.Time
	newID func() (string, error)
}

// Option customises a Service.
type Option func(*Service)

// WithClock overrides the time source (tests).
func WithClock(now func() time.Time) Option { return func(s *Service) { s.now = now } }

// NewService builds a Service. It returns an error for a missing or short HMAC
// key, which callers treat as a startup configuration error.
func NewService(store Store, sms SMS, cfg Config, opts ...Option) (*Service, error) {
	if len(cfg.HMACKey) < 32 {
		return nil, fmt.Errorf("otp: HMAC key must be at least 32 bytes")
	}
	cfg.defaults()
	s := &Service{
		store: store,
		sms:   sms,
		cfg:   cfg,
		now:   func() time.Time { return time.Now().UTC() },
		newID: newChallengeID,
	}
	for _, o := range opts {
		o(s)
	}
	return s, nil
}

// IssueInput describes a code to send.
type IssueInput struct {
	Purpose      Purpose
	Phone        string // E.164, already normalised by the caller
	UserID       string
	EnrollmentID string
}

// Issue checks the send limits, stores a new challenge and texts the code. It
// returns the challenge id the client verifies against.
func (s *Service) Issue(ctx context.Context, in IssueInput) (string, error) {
	if err := s.checkLimits(ctx, in.Purpose, in.Phone); err != nil {
		return "", err
	}
	code, err := newCode()
	if err != nil {
		return "", err
	}
	c, err := s.newChallenge(in)
	if err != nil {
		return "", err
	}
	c.CodeHMAC = s.mac(c.ID, code)
	body := fmt.Sprintf("Your verification code is %s. It expires in %d minutes. Never share it with anyone, including our staff.",
		code, int(s.cfg.TTL/time.Minute))
	return s.storeAndSend(ctx, c, body)
}

// Notify texts body instead of a code, under the same limits and budget as
// Issue, and returns a challenge id that no code will ever verify. Signup uses
// it for numbers that already have an account, so the endpoint reveals nothing
// and cannot be used to send unlimited messages.
func (s *Service) Notify(ctx context.Context, purpose Purpose, phone, body string) (string, error) {
	if err := s.checkLimits(ctx, purpose, phone); err != nil {
		return "", err
	}
	c, err := s.newChallenge(IssueInput{Purpose: purpose, Phone: phone})
	if err != nil {
		return "", err
	}
	// Not a hex HMAC, so hmac.Equal against any computed MAC is always false.
	c.CodeHMAC = "notice"
	return s.storeAndSend(ctx, c, body)
}

func (s *Service) checkLimits(ctx context.Context, purpose Purpose, phone string) error {
	if !purpose.valid() {
		return fmt.Errorf("otp: unknown purpose %q", purpose)
	}
	if phone == "" {
		return fmt.Errorf("otp: phone is required")
	}
	now := s.now()
	all, err := s.store.CountAllSince(ctx, now.Add(-24*time.Hour))
	if err != nil {
		return fmt.Errorf("otp: count budget: %w", err)
	}
	if all >= s.cfg.DailyBudget {
		return ErrBudgetExhausted
	}
	recent, err := s.store.CountSentSince(ctx, phone, now.Add(-shortWindow))
	if err != nil {
		return fmt.Errorf("otp: count recent: %w", err)
	}
	if recent >= s.cfg.PerPhoneShort {
		return ErrRateLimited
	}
	day, err := s.store.CountSentSince(ctx, phone, now.Add(-24*time.Hour))
	if err != nil {
		return fmt.Errorf("otp: count day: %w", err)
	}
	if day >= s.cfg.PerPhoneDay {
		return ErrRateLimited
	}
	return nil
}

func (s *Service) newChallenge(in IssueInput) (*Challenge, error) {
	id, err := s.newID()
	if err != nil {
		return nil, err
	}
	now := s.now()
	return &Challenge{
		ID:           id,
		Purpose:      in.Purpose,
		UserID:       in.UserID,
		EnrollmentID: in.EnrollmentID,
		Phone:        in.Phone,
		ExpiresAt:    now.Add(s.cfg.TTL),
		CreatedAt:    now,
	}, nil
}

func (s *Service) storeAndSend(ctx context.Context, c *Challenge, body string) (string, error) {
	if err := s.store.Create(ctx, c); err != nil {
		return "", fmt.Errorf("otp: store challenge: %w", err)
	}
	if err := s.sms.SendSMS(ctx, c.Phone, body); err != nil {
		return "", fmt.Errorf("otp: send: %w", err)
	}
	return c.ID, nil
}

// Verify checks a code. The attempt is counted before the comparison. On
// success the challenge is consumed and returned, so the caller can check its
// purpose, user and enrollment.
func (s *Service) Verify(ctx context.Context, id, code string) (*Challenge, error) {
	_, ok, err := s.store.IncrementAttempt(ctx, id, s.cfg.MaxAttempts)
	if err != nil {
		return nil, fmt.Errorf("otp: count attempt: %w", err)
	}
	c, err := s.store.Get(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("otp: load challenge: %w", err)
	}
	if !ok {
		if !c.ConsumedAt.IsZero() {
			return nil, ErrInvalidCode
		}
		return nil, ErrLocked
	}
	if !s.now().Before(c.ExpiresAt) {
		return nil, ErrExpired
	}
	if !hmac.Equal([]byte(c.CodeHMAC), []byte(s.mac(c.ID, code))) {
		return nil, ErrInvalidCode
	}
	consumed, err := s.store.Consume(ctx, id, s.now())
	if err != nil {
		return nil, fmt.Errorf("otp: consume: %w", err)
	}
	if !consumed {
		return nil, ErrInvalidCode // a parallel request used it first
	}
	c.ConsumedAt = s.now()
	return c, nil
}

func (s *Service) mac(id, code string) string {
	m := hmac.New(sha256.New, s.cfg.HMACKey)
	m.Write([]byte(id))
	m.Write([]byte{':'})
	m.Write([]byte(code))
	return hex.EncodeToString(m.Sum(nil))
}

// newCode returns a uniformly random 6-digit code.
func newCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", fmt.Errorf("otp: generate code: %w", err)
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

func newChallengeID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("otp: generate id: %w", err)
	}
	return "otp_" + hex.EncodeToString(b), nil
}
