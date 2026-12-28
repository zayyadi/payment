package identity

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"payments/internal/otp"
)

// OTP is the one-time-code service signup depends on (satisfied by
// *otp.Service).
type OTP interface {
	Issue(ctx context.Context, in otp.IssueInput) (string, error)
	Notify(ctx context.Context, purpose otp.Purpose, phone, body string) (string, error)
	Verify(ctx context.Context, id, code string) (*otp.Challenge, error)
}

// signupTokenTTL is how long a verified phone may take to finish signup.
const signupTokenTTL = 15 * time.Minute

// alreadyRegisteredSMS is sent instead of a code to a number that already has
// an account, so signup/start answers the same way for every number.
const alreadyRegisteredSMS = "This number already has an account. Open the app and log in instead. If this wasn't you, you can ignore this message."

// Signup implements phone-first signup (ADR 0015 §6): an SMS code proves the
// phone, then the account is created with its first device in one step.
type Signup struct {
	users      Store
	accounts   AccountStore
	otp        OTP
	tokenKey   []byte
	now        func() time.Time
	newID      func(prefix string) string
	accessTTL  time.Duration
	refreshTTL time.Duration
}

// SignupOption customises a Signup.
type SignupOption func(*Signup)

// WithSignupClock overrides the time source (tests).
func WithSignupClock(now func() time.Time) SignupOption { return func(s *Signup) { s.now = now } }

// WithTokenTTLs overrides the access and refresh token lifetimes.
func WithTokenTTLs(access, refresh time.Duration) SignupOption {
	return func(s *Signup) {
		if access > 0 {
			s.accessTTL = access
		}
		if refresh > 0 {
			s.refreshTTL = refresh
		}
	}
}

// NewSignup wires the signup flow. tokenKey signs signup tokens and must be at
// least 32 bytes; a shorter key is a startup configuration error.
func NewSignup(users Store, accounts AccountStore, codes OTP, tokenKey []byte, opts ...SignupOption) (*Signup, error) {
	if len(tokenKey) < 32 {
		return nil, fmt.Errorf("identity: signup token key must be at least 32 bytes")
	}
	s := &Signup{
		users: users, accounts: accounts, otp: codes, tokenKey: tokenKey,
		now:   func() time.Time { return time.Now().UTC() },
		newID: newID, accessTTL: DefaultAccessTTL, refreshTTL: DefaultRefreshTTL,
	}
	for _, o := range opts {
		o(s)
	}
	return s, nil
}

// Start sends a signup code to a Nigerian mobile number and returns the
// challenge id. A number that already has an account gets a notice instead of a
// code; the response is the same either way, so Start reveals nothing.
func (s *Signup) Start(ctx context.Context, rawPhone string) (string, error) {
	phone, err := NormalizeNigerianPhone(rawPhone)
	if err != nil {
		return "", err
	}
	_, err = s.users.UserByLogin(ctx, phone)
	switch {
	case err == nil:
		return s.otp.Notify(ctx, otp.PurposeSignup, phone, alreadyRegisteredSMS)
	case errors.Is(err, ErrNotFound):
		return s.otp.Issue(ctx, otp.IssueInput{Purpose: otp.PurposeSignup, Phone: phone})
	default:
		return "", fmt.Errorf("identity: signup lookup: %w", err)
	}
}

// Verify checks the SMS code and returns a signed signup token proving the
// phone, valid for 15 minutes. A code issued for another purpose is rejected
// as otp.ErrInvalidCode.
func (s *Signup) Verify(ctx context.Context, otpID, code string) (string, error) {
	ch, err := s.otp.Verify(ctx, otpID, code)
	if err != nil {
		return "", err
	}
	if ch.Purpose != otp.PurposeSignup {
		return "", otp.ErrInvalidCode
	}
	return s.signToken(ch.Phone, s.now().Add(signupTokenTTL)), nil
}

// CompleteSignupInput finishes a signup.
type CompleteSignupInput struct {
	SignupToken string
	Handle      string
	Password    string
	Device      DeviceInput
}

// Complete creates the account with a verified phone, its first device (ACTIVE,
// unrestricted) and a device-bound session, atomically. The token is
// effectively single-use: a second Complete fails with ErrPhoneTaken.
func (s *Signup) Complete(ctx context.Context, in CompleteSignupInput) (*User, *TokenPair, error) {
	phone, err := s.verifyToken(in.SignupToken)
	if err != nil {
		return nil, nil, err
	}
	handle, err := normalizeHandle(in.Handle)
	if err != nil {
		return nil, nil, err
	}
	if err := validatePassword(in.Password); err != nil {
		return nil, nil, err
	}
	dev, err := in.Device.validate()
	if err != nil {
		return nil, nil, err
	}
	hash, err := HashPassword(in.Password)
	if err != nil {
		return nil, nil, err
	}

	now := s.now()
	u := &User{
		ID: s.newID("usr"), Handle: handle, Phone: phone, PasswordHash: hash,
		KYCTier: 0, KYCStatus: "PENDING", PhoneVerifiedAt: now, CreatedAt: now, UpdatedAt: now,
	}
	d := &Device{
		ID: s.newID("dev"), UserID: u.ID, PublicKey: dev.PublicKey, ApprovalPublicKey: dev.ApprovalPublicKey,
		Platform: dev.Platform, Model: dev.Model, Status: DeviceActive, Attestation: "UNVERIFIED",
		CreatedAt: now, ActivatedAt: now,
	}
	sess, rt, pair, err := newDeviceSession(u.ID, d.ID, now, s.accessTTL, s.refreshTTL, s.newID)
	if err != nil {
		return nil, nil, err
	}
	if err := s.accounts.CreateAccount(ctx, u, d, sess, rt); err != nil {
		return nil, nil, err
	}
	return u, pair, nil
}

// --- signup tokens -----------------------------------------------------------
//
// A signup token is base64url("signup/v1|<phone>|<expiry unix>") + "." +
// hex(HMAC-SHA256). It needs no table: it expires on its own, and the phone's
// uniqueness makes it single-use.

const signupTokenPrefix = "signup/v1|"

func (s *Signup) signToken(phone string, exp time.Time) string {
	payload := base64.RawURLEncoding.EncodeToString([]byte(signupTokenPrefix + phone + "|" + strconv.FormatInt(exp.Unix(), 10)))
	return payload + "." + s.tokenMAC(payload)
}

func (s *Signup) verifyToken(token string) (string, error) {
	payload, mac, ok := strings.Cut(token, ".")
	if !ok || payload == "" || !hmac.Equal([]byte(mac), []byte(s.tokenMAC(payload))) {
		return "", ErrInvalidSignupToken
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return "", ErrInvalidSignupToken
	}
	rest, ok := strings.CutPrefix(string(raw), signupTokenPrefix)
	if !ok {
		return "", ErrInvalidSignupToken
	}
	phone, expStr, ok := strings.Cut(rest, "|")
	if !ok {
		return "", ErrInvalidSignupToken
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || !s.now().Before(time.Unix(exp, 0)) {
		return "", ErrInvalidSignupToken
	}
	return phone, nil
}

func (s *Signup) tokenMAC(payload string) string {
	m := hmac.New(sha256.New, s.tokenKey)
	m.Write([]byte(payload))
	return hex.EncodeToString(m.Sum(nil))
}

// --- phone numbers ---------------------------------------------------------------

// NormalizeNigerianPhone accepts a Nigerian mobile number in local (0801…),
// national (801…) or international (+234 801…, 234801…) form and returns it in
// E.164 (+2348012345678). Mobile numbers start 7, 8 or 9 after the country code.
func NormalizeNigerianPhone(raw string) (string, error) {
	invalid := ValidationError{Field: "phone", Reason: "must be a Nigerian mobile number"}
	var digits strings.Builder
	for i, r := range strings.TrimSpace(raw) {
		switch {
		case r >= '0' && r <= '9':
			digits.WriteRune(r)
		case r == '+' && i == 0:
		case r == ' ' || r == '-' || r == '(' || r == ')':
		default:
			return "", invalid
		}
	}
	d := digits.String()
	switch {
	case len(d) == 13 && strings.HasPrefix(d, "234"):
		d = d[3:]
	case len(d) == 11 && d[0] == '0':
		d = d[1:]
	case len(d) == 10:
	default:
		return "", invalid
	}
	if len(d) != 10 || (d[0] != '7' && d[0] != '8' && d[0] != '9') {
		return "", invalid
	}
	return "+234" + d, nil
}
