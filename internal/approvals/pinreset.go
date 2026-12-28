package approvals

import (
	"context"
	"errors"
	"fmt"
	"time"

	"payments/internal/identity"
	"payments/internal/otp"
)

// PIN-reset errors, mapped to stable codes by the API layer.
var (
	ErrWrongPassword      = errors.New("approvals: wrong password")
	ErrPINResetInvalid    = errors.New("approvals: PIN reset unknown, expired, cancelled or completed")
	ErrPINResetIncomplete = errors.New("approvals: PIN reset has steps left")
)

// PINResetIDPrefix starts every reset id, telling resets from enrollments.
const PINResetIDPrefix = "pnr_"

// PINResetTTL is how long a reset stays open.
const PINResetTTL = 30 * time.Minute

// PINReset is a PIN reset in progress (pin_resets).
type PINReset struct {
	ID               string
	UserID           string
	DeviceID         string
	OTPID            string
	OTPDoneAt        time.Time
	LivenessDoneAt   time.Time
	LivenessFailures int
	ExpiresAt        time.Time
	CompletedAt      time.Time
	CancelledAt      time.Time
	CreatedAt        time.Time
}

// Status is OPEN, COMPLETED, CANCELLED or EXPIRED.
func (r *PINReset) Status(now time.Time) string {
	switch {
	case !r.CompletedAt.IsZero():
		return "COMPLETED"
	case !r.CancelledAt.IsZero():
		return "CANCELLED"
	case !now.Before(r.ExpiresAt):
		return "EXPIRED"
	default:
		return "OPEN"
	}
}

// Steps lists what is left, in order: "otp", "liveness".
func (r *PINReset) Steps() []string {
	steps := []string{}
	if r.OTPDoneAt.IsZero() {
		steps = append(steps, "otp")
	}
	if r.LivenessDoneAt.IsZero() {
		steps = append(steps, "liveness")
	}
	return steps
}

// OTP issues and checks SMS codes. Satisfied by *otp.Service.
type OTP interface {
	Issue(ctx context.Context, in otp.IssueInput) (string, error)
	Verify(ctx context.Context, id, code string) (*otp.Challenge, error)
}

// PINResets replaces a locked, forgotten or never-set PIN (ADR 0016 §5). It asks
// for the same proof as a new phone: the password, an SMS code and a liveness
// check, all on the account's active device and never during a security hold.
type PINResets struct {
	store *SQLStore
	codes OTP
	// passwords throttles password checks per user, so a stolen unlocked phone
	// cannot be used to guess the password. Nil disables it (tests).
	passwords Limiter
	now       func() time.Time
}

// NewPINResets wires the PIN-reset service.
func NewPINResets(store *SQLStore, codes OTP, passwords Limiter) *PINResets {
	return &PINResets{store: store, codes: codes, passwords: passwords, now: func() time.Time { return time.Now().UTC() }}
}

// Start checks the password, texts a code to the account's phone and opens a
// reset, cancelling any earlier one.
func (s *PINResets) Start(ctx context.Context, userID, deviceID, password string) (*PINReset, error) {
	if s.passwords != nil && !s.passwords.Allow(userID) {
		return nil, ErrRateLimited
	}
	cred, err := s.store.credentials(ctx, userID, deviceID)
	if err != nil {
		return nil, err
	}
	hash, err := s.store.passwordHash(ctx, userID)
	if err != nil {
		return nil, err
	}
	if err := identity.VerifyPassword(hash, password); err != nil {
		if errors.Is(err, identity.ErrPasswordMismatch) {
			return nil, ErrWrongPassword
		}
		return nil, err
	}
	now := s.now()
	if cred.held(now) {
		return nil, ErrSecurityHold
	}
	id, err := randomHex()
	if err != nil {
		return nil, err
	}
	otpID, err := s.codes.Issue(ctx, otp.IssueInput{Purpose: otp.PurposePINReset, Phone: cred.phone, UserID: userID})
	if err != nil {
		return nil, fmt.Errorf("approvals: send reset code: %w", err)
	}
	return s.store.createPINReset(ctx, &PINReset{ID: PINResetIDPrefix + id, UserID: userID, DeviceID: deviceID,
		OTPID: otpID, ExpiresAt: now.Add(PINResetTTL), CreatedAt: now})
}

// Get returns the caller's own reset, in any state.
func (s *PINResets) Get(ctx context.Context, userID, deviceID, id string) (*PINReset, error) {
	r, err := s.store.pinReset(ctx, id)
	if err != nil {
		return nil, err
	}
	if r.UserID != userID || r.DeviceID != deviceID {
		return nil, ErrPINResetInvalid
	}
	return r, nil
}

func (s *PINResets) open(ctx context.Context, userID, deviceID, id string) (*PINReset, error) {
	r, err := s.Get(ctx, userID, deviceID, id)
	if err != nil {
		return nil, err
	}
	if r.Status(s.now()) != "OPEN" {
		return nil, ErrPINResetInvalid
	}
	return r, nil
}

// VerifyCode checks the SMS code.
func (s *PINResets) VerifyCode(ctx context.Context, userID, deviceID, id, code string) (*PINReset, error) {
	r, err := s.open(ctx, userID, deviceID, id)
	if err != nil {
		return nil, err
	}
	if !r.OTPDoneAt.IsZero() {
		return r, nil
	}
	ch, err := s.codes.Verify(ctx, r.OTPID, code)
	if err != nil {
		return nil, fmt.Errorf("approvals: reset code: %w", err)
	}
	if ch.Purpose != otp.PurposePINReset || ch.UserID != userID {
		return nil, otp.ErrInvalidCode
	}
	return s.store.markPINResetOTP(ctx, id, s.now())
}

// DecideLiveness records a liveness result. In the prototype an operator passes
// or fails it by hand at /dev/liveness. The last allowed failure cancels the
// reset and holds the account, as it does for a new phone.
func (s *PINResets) DecideLiveness(ctx context.Context, id string, passed bool) error {
	now := s.now()
	return s.store.recordPINResetLiveness(ctx, id, passed, now, now.Add(identity.LivenessFailureHold))
}

// AwaitingLiveness lists resets waiting for a liveness decision.
func (s *PINResets) AwaitingLiveness(ctx context.Context) ([]*PINReset, error) {
	return s.store.pinResetsAwaitingLiveness(ctx, s.now(), 50)
}

// Complete stores the new PIN once every step is done, and clears the lock. A
// refused PIN leaves the reset open.
func (s *PINResets) Complete(ctx context.Context, userID, deviceID, id, newPIN string) error {
	r, err := s.open(ctx, userID, deviceID, id)
	if err != nil {
		return err
	}
	if len(r.Steps()) > 0 {
		return ErrPINResetIncomplete
	}
	cred, err := s.store.credentials(ctx, userID, deviceID)
	if err != nil {
		return err
	}
	if err := validatePIN(newPIN, cred.phone); err != nil {
		return err
	}
	hash, err := identity.HashPassword(newPIN)
	if err != nil {
		return err
	}
	return s.store.completePINReset(ctx, r, hash, s.now())
}
