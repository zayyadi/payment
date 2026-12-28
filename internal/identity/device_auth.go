package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"payments/internal/devicekey"
	"payments/internal/events"
	"payments/internal/otp"
)

// Device-auth errors. The API maps each to a stable error code.
var (
	ErrInvalidNonce         = errors.New("identity: invalid or used nonce")
	ErrDeviceProof          = errors.New("identity: device signature missing or invalid")
	ErrDeviceNotActive      = errors.New("identity: device is not this account's active device")
	ErrInvalidRefresh       = errors.New("identity: invalid refresh token")
	ErrRefreshReused        = errors.New("identity: refresh token reused; sessions revoked")
	ErrSecurityHold         = errors.New("identity: account is on a security hold")
	ErrEnrollmentInvalid    = errors.New("identity: enrollment unknown, expired, cancelled or completed")
	ErrEnrollmentIncomplete = errors.New("identity: enrollment has steps left")
)

// Event topics written by device auth.
const (
	TopicDeviceEnrolled     = "device.enrolled"
	TopicSecurityTokenReuse = "security.token_reuse"
)

// Enrollment is a new-device login in progress (device_enrollments).
type Enrollment struct {
	ID               string
	UserID           string
	DeviceID         string
	OTPID            string
	OTPDoneAt        time.Time
	LivenessRequired bool
	LivenessDoneAt   time.Time
	LivenessFailures int
	ExpiresAt        time.Time
	CompletedAt      time.Time
	CancelledAt      time.Time
	CreatedAt        time.Time
}

// open reports whether the enrollment can still make progress at now.
func (e *Enrollment) open(now time.Time) bool {
	return e.CompletedAt.IsZero() && e.CancelledAt.IsZero() && now.Before(e.ExpiresAt)
}

// Steps lists what is left, in order: "otp", "liveness".
func (e *Enrollment) Steps() []string {
	steps := []string{}
	if e.OTPDoneAt.IsZero() {
		steps = append(steps, "otp")
	}
	if e.LivenessRequired && e.LivenessDoneAt.IsZero() {
		steps = append(steps, "liveness")
	}
	return steps
}

// DeviceStore persists devices, tokens, nonces and enrollments. Implemented by
// *SQLStore; every multi-row change is one transaction.
type DeviceStore interface {
	CreateNonce(ctx context.Context, hash string, expiresAt time.Time) error
	// ConsumeNonce marks an unexpired, unused nonce used; false otherwise.
	ConsumeNonce(ctx context.Context, hash string, at time.Time) (bool, error)

	DeviceByID(ctx context.Context, id string) (*Device, error)
	// CreateDeviceSession stores a new access session and refresh token.
	CreateDeviceSession(ctx context.Context, s *Session, r *RefreshToken) error

	// RefreshByHash returns the token and when its family started.
	RefreshByHash(ctx context.Context, hash string) (*RefreshToken, time.Time, error)
	// RotateRefresh marks old used (only if still unused and unrevoked) and
	// stores the successor pair. False means another request rotated it first.
	RotateRefresh(ctx context.Context, old *RefreshToken, s *Session, r *RefreshToken, at time.Time) (bool, error)
	// ReplaceSuccessor handles a retry inside the grace window: it revokes old's
	// unused successor and stores a new pair as old's successor. False means the
	// successor was already used (not a retry).
	ReplaceSuccessor(ctx context.Context, old *RefreshToken, s *Session, r *RefreshToken, at time.Time) (bool, error)
	// RevokeFamily revokes a family's sessions and refresh tokens and, when ev
	// is non-nil, records it in the outbox in the same transaction.
	RevokeFamily(ctx context.Context, familyID string, at time.Time, ev *events.Event) error
	// RevokeAllForUser revokes every session and refresh token of a user.
	RevokeAllForUser(ctx context.Context, userID string, at time.Time) error

	// CreateEnrollment stores a PENDING device and its enrollment.
	CreateEnrollment(ctx context.Context, d *Device, e *Enrollment) error
	EnrollmentByID(ctx context.Context, id string) (*Enrollment, error)
	MarkEnrollmentOTP(ctx context.Context, id string, at time.Time) error
	// RecordLiveness stores a liveness decision. After maxFailures failures the
	// enrollment is cancelled and the user is held until holdUntil.
	RecordLiveness(ctx context.Context, id string, passed bool, at time.Time, maxFailures int, holdUntil time.Time) (*Enrollment, error)
	// CompleteEnrollment revokes the user's current device and its sessions,
	// activates the enrollment's device until restrictedUntil, marks the phone
	// verified, stores the new pair and records ev, in one transaction.
	CompleteEnrollment(ctx context.Context, e *Enrollment, restrictedUntil time.Time, s *Session, r *RefreshToken, ev events.Event, at time.Time) error
	// OpenLivenessEnrollments lists enrollments waiting for a liveness decision.
	OpenLivenessEnrollments(ctx context.Context, now time.Time, limit int) ([]*Enrollment, error)
}

// Device-auth defaults (ADR 0015 §5, §6).
const (
	NonceTTL              = 60 * time.Second
	RefreshReuseGrace     = 60 * time.Second
	RefreshFamilyMaxAge   = 90 * 24 * time.Hour
	EnrollmentTTL         = 30 * time.Minute
	NewDeviceRestriction  = 24 * time.Hour
	MaxLivenessFailures   = 3
	LivenessFailureHold   = 24 * time.Hour
	DeviceRequestMaxSkew  = 5 * time.Minute
	deviceSignatureFormat = "v1"
)

// DeviceAuth implements device login, refresh rotation, new-device enrollment
// and request proof (ADR 0015).
type DeviceAuth struct {
	users      Store
	devices    DeviceStore
	otp        OTP
	now        func() time.Time
	newID      func(prefix string) string
	accessTTL  time.Duration
	refreshTTL time.Duration
	// livenessRequired decides whether a new device needs a liveness check.
	livenessRequired func(ctx context.Context, u *User) (bool, error)
}

// DeviceAuthOption customises DeviceAuth.
type DeviceAuthOption func(*DeviceAuth)

// WithDeviceAuthClock overrides the time source (tests).
func WithDeviceAuthClock(now func() time.Time) DeviceAuthOption {
	return func(a *DeviceAuth) { a.now = now }
}

// WithLivenessRule overrides who needs a liveness check on a new device. The
// default requires it for everyone, the strictest reading of ADR 0015 §6.
func WithLivenessRule(f func(ctx context.Context, u *User) (bool, error)) DeviceAuthOption {
	return func(a *DeviceAuth) { a.livenessRequired = f }
}

// NewDeviceAuth wires device authentication.
func NewDeviceAuth(users Store, devices DeviceStore, codes OTP, opts ...DeviceAuthOption) *DeviceAuth {
	a := &DeviceAuth{
		users: users, devices: devices, otp: codes,
		now:        func() time.Time { return time.Now().UTC() },
		newID:      newID,
		accessTTL:  DefaultAccessTTL,
		refreshTTL: DefaultRefreshTTL,
		livenessRequired: func(context.Context, *User) (bool, error) {
			return true, nil
		},
	}
	for _, o := range opts {
		o(a)
	}
	return a
}

// --- nonces ------------------------------------------------------------------

// NewNonce issues a single-use nonce valid for NonceTTL.
func (a *DeviceAuth) NewNonce(ctx context.Context) (string, time.Time, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", time.Time{}, fmt.Errorf("identity: nonce: %w", err)
	}
	nonce := hex.EncodeToString(b[:])
	exp := a.now().Add(NonceTTL)
	if err := a.devices.CreateNonce(ctx, hashToken(nonce), exp); err != nil {
		return "", time.Time{}, err
	}
	return nonce, exp, nil
}

func (a *DeviceAuth) consumeNonce(ctx context.Context, nonce string) error {
	if nonce == "" {
		return ErrInvalidNonce
	}
	ok, err := a.devices.ConsumeNonce(ctx, hashToken(nonce), a.now())
	if err != nil {
		return err
	}
	if !ok {
		return ErrInvalidNonce
	}
	return nil
}

// --- signed messages -----------------------------------------------------------

// LoginMessage is what the device key signs to log in. deviceID is "new" when
// the device is not registered yet.
func LoginMessage(deviceID, nonce string) []byte {
	return []byte("login/v1\n" + deviceID + "\n" + nonce)
}

// RefreshMessage is what the device key signs to refresh.
func RefreshMessage(deviceID, nonce, refreshToken string) []byte {
	sum := sha256.Sum256([]byte(refreshToken))
	return []byte("refresh/v1\n" + deviceID + "\n" + nonce + "\n" + hex.EncodeToString(sum[:]))
}

// EnrollMessage is what the new device's key signs for an enrollment step.
func EnrollMessage(enrollmentID, nonce string) []byte {
	return []byte("enroll/v1\n" + enrollmentID + "\n" + nonce)
}

// RequestMessage is what the device key signs on every state-changing request
// (ADR 0015 §4). idemKey is "-" when absent.
func RequestMessage(method, path, ts, idemKey string, body []byte) []byte {
	if idemKey == "" {
		idemKey = "-"
	}
	sum := sha256.Sum256(body)
	return []byte("req/v1\n" + method + "\n" + path + "\n" + ts + "\n" + idemKey + "\n" + hex.EncodeToString(sum[:]))
}

func verify(publicKey string, msg []byte, sig string) error {
	k, err := devicekey.ParsePublicKey(publicKey)
	if err != nil {
		return fmt.Errorf("identity: stored device key: %w", err)
	}
	if err := k.Verify(msg, sig); err != nil {
		return ErrDeviceProof
	}
	return nil
}

// --- login -----------------------------------------------------------------------

// DeviceLoginInput is POST /v1/auth/login from the app. Exactly one of DeviceID
// (a registered device) or NewDevice is set.
type DeviceLoginInput struct {
	Identifier string
	Password   string
	DeviceID   string
	NewDevice  *DeviceInput
	Nonce      string
	Signature  string
}

// DeviceLoginResult carries tokens for a known device, or an enrollment for a
// new one.
type DeviceLoginResult struct {
	User       *User
	Pair       *TokenPair
	Enrollment *Enrollment
}

// Login authenticates a password plus a device signature. On the account's
// active device it returns tokens; for a new device it starts an enrollment and
// texts a code to the account's phone, never returning tokens.
func (a *DeviceAuth) Login(ctx context.Context, in DeviceLoginInput) (*DeviceLoginResult, error) {
	if err := a.consumeNonce(ctx, in.Nonce); err != nil {
		return nil, err
	}
	u, err := a.users.UserByLogin(ctx, normalizeLoginIdentifier(in.Identifier))
	if errors.Is(err, ErrNotFound) {
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}
	if err := VerifyPassword(u.PasswordHash, in.Password); err != nil {
		if errors.Is(err, ErrPasswordMismatch) {
			return nil, ErrInvalidCredentials
		}
		return nil, err
	}

	if in.NewDevice == nil {
		d, err := a.devices.DeviceByID(ctx, in.DeviceID)
		if errors.Is(err, ErrNotFound) || (err == nil && (d.UserID != u.ID || d.Status != DeviceActive)) {
			return nil, ErrDeviceNotActive
		}
		if err != nil {
			return nil, err
		}
		if err := verify(d.PublicKey, LoginMessage(d.ID, in.Nonce), in.Signature); err != nil {
			return nil, err
		}
		pair, err := a.issue(ctx, u.ID, d.ID)
		if err != nil {
			return nil, err
		}
		return &DeviceLoginResult{User: u, Pair: pair}, nil
	}

	dev, err := in.NewDevice.validate()
	if err != nil {
		return nil, err
	}
	if err := verify(dev.PublicKey, LoginMessage("new", in.Nonce), in.Signature); err != nil {
		return nil, err
	}
	now := a.now()
	if u.SecurityHoldUntil.After(now) {
		return nil, ErrSecurityHold
	}
	needLiveness, err := a.livenessRequired(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("identity: liveness rule: %w", err)
	}
	otpID, err := a.otp.Issue(ctx, otp.IssueInput{Purpose: otp.PurposeDeviceEnroll, Phone: u.Phone, UserID: u.ID})
	if err != nil {
		return nil, err
	}
	d := &Device{
		ID: a.newID("dev"), UserID: u.ID, PublicKey: dev.PublicKey, ApprovalPublicKey: dev.ApprovalPublicKey,
		Platform: dev.Platform, Model: dev.Model, Status: DevicePending, Attestation: "UNVERIFIED", CreatedAt: now,
	}
	e := &Enrollment{
		ID: a.newID("enr"), UserID: u.ID, DeviceID: d.ID, OTPID: otpID,
		LivenessRequired: needLiveness, ExpiresAt: now.Add(EnrollmentTTL), CreatedAt: now,
	}
	if err := a.devices.CreateEnrollment(ctx, d, e); err != nil {
		return nil, err
	}
	return &DeviceLoginResult{User: u, Enrollment: e}, nil
}

// normalizeLoginIdentifier accepts a Nigerian phone in any format as well as a
// handle or email.
func normalizeLoginIdentifier(raw string) string {
	if p, err := NormalizeNigerianPhone(raw); err == nil {
		return p
	}
	return normalizeIdentifier(raw)
}

// issue creates a new token family for a device.
func (a *DeviceAuth) issue(ctx context.Context, userID, deviceID string) (*TokenPair, error) {
	sess, rt, pair, err := newDeviceSession(userID, deviceID, a.now(), a.accessTTL, a.refreshTTL, a.newID)
	if err != nil {
		return nil, err
	}
	if err := a.devices.CreateDeviceSession(ctx, sess, rt); err != nil {
		return nil, err
	}
	return pair, nil
}

// successor builds the next pair in an existing family.
func (a *DeviceAuth) successor(old *RefreshToken, familyStart time.Time) (*Session, *RefreshToken, *TokenPair, error) {
	now := a.now()
	sess, rt, pair, err := newDeviceSession(old.UserID, old.DeviceID, now, a.accessTTL, a.refreshTTL, a.newID)
	if err != nil {
		return nil, nil, nil, err
	}
	sess.FamilyID, rt.FamilyID = old.FamilyID, old.FamilyID
	if limit := familyStart.Add(RefreshFamilyMaxAge); rt.ExpiresAt.After(limit) {
		rt.ExpiresAt, pair.RefreshExpiresAt = limit, limit
	}
	return sess, rt, pair, nil
}

// --- refresh ---------------------------------------------------------------------

// RefreshInput is POST /v1/auth/refresh.
type RefreshInput struct {
	RefreshToken string
	DeviceID     string
	Nonce        string
	Signature    string
}

// Refresh rotates a refresh token (ADR 0015 §5). A retry within
// RefreshReuseGrace from the same device gets a fresh pair; any other reuse
// revokes the family and returns ErrRefreshReused.
func (a *DeviceAuth) Refresh(ctx context.Context, in RefreshInput) (*TokenPair, error) {
	if err := a.consumeNonce(ctx, in.Nonce); err != nil {
		return nil, err
	}
	old, familyStart, err := a.devices.RefreshByHash(ctx, hashToken(in.RefreshToken))
	if errors.Is(err, ErrNotFound) {
		return nil, ErrInvalidRefresh
	}
	if err != nil {
		return nil, err
	}
	now := a.now()
	if !old.RevokedAt.IsZero() || !now.Before(old.ExpiresAt) || !now.Before(familyStart.Add(RefreshFamilyMaxAge)) || old.DeviceID != in.DeviceID {
		return nil, ErrInvalidRefresh
	}
	d, err := a.devices.DeviceByID(ctx, old.DeviceID)
	if err != nil {
		return nil, err
	}
	if d.Status != DeviceActive {
		return nil, ErrInvalidRefresh
	}
	if err := verify(d.PublicKey, RefreshMessage(d.ID, in.Nonce, in.RefreshToken), in.Signature); err != nil {
		if !old.UsedAt.IsZero() {
			return nil, a.revokeForReuse(ctx, old)
		}
		return nil, err
	}

	sess, rt, pair, err := a.successor(old, familyStart)
	if err != nil {
		return nil, err
	}
	if old.UsedAt.IsZero() {
		ok, err := a.devices.RotateRefresh(ctx, old, sess, rt, now)
		if err != nil {
			return nil, err
		}
		if ok {
			return pair, nil
		}
		// Lost a race with a concurrent refresh: reload and treat as a retry.
		if old, _, err = a.devices.RefreshByHash(ctx, hashToken(in.RefreshToken)); err != nil {
			return nil, err
		}
	}
	if now.Sub(old.UsedAt) <= RefreshReuseGrace && old.RevokedAt.IsZero() {
		ok, err := a.devices.ReplaceSuccessor(ctx, old, sess, rt, now)
		if err != nil {
			return nil, err
		}
		if ok {
			return pair, nil
		}
	}
	return nil, a.revokeForReuse(ctx, old)
}

func (a *DeviceAuth) revokeForReuse(ctx context.Context, old *RefreshToken) error {
	payload, err := json.Marshal(map[string]string{"user_id": old.UserID, "device_id": old.DeviceID, "family_id": old.FamilyID})
	if err != nil {
		return fmt.Errorf("identity: reuse event: %w", err)
	}
	ev := &events.Event{Topic: TopicSecurityTokenReuse, AggregateType: "user", AggregateID: old.UserID, Payload: payload}
	if err := a.devices.RevokeFamily(ctx, old.FamilyID, a.now(), ev); err != nil {
		return err
	}
	return ErrRefreshReused
}

// --- logout ------------------------------------------------------------------------

// Logout ends the caller's session: the whole family for a device session, the
// single session otherwise.
func (a *DeviceAuth) Logout(ctx context.Context, accessToken string) error {
	sess, err := a.users.SessionByTokenHash(ctx, hashToken(accessToken))
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if sess.FamilyID != "" {
		return a.devices.RevokeFamily(ctx, sess.FamilyID, a.now(), nil)
	}
	return a.users.RevokeSession(ctx, sess.TokenHash, a.now())
}

// LogoutAll revokes every session and refresh token of the user.
func (a *DeviceAuth) LogoutAll(ctx context.Context, userID string) error {
	return a.devices.RevokeAllForUser(ctx, userID, a.now())
}

// --- enrollment --------------------------------------------------------------------

// EnrollmentStep is a signed enrollment request from the new device.
type EnrollmentStep struct {
	EnrollmentID string
	Nonce        string
	Signature    string
}

func (a *DeviceAuth) openEnrollment(ctx context.Context, step EnrollmentStep) (*Enrollment, error) {
	e, err := a.devices.EnrollmentByID(ctx, step.EnrollmentID)
	if errors.Is(err, ErrNotFound) {
		return nil, ErrEnrollmentInvalid
	}
	if err != nil {
		return nil, err
	}
	if !e.open(a.now()) {
		return nil, ErrEnrollmentInvalid
	}
	if err := a.consumeNonce(ctx, step.Nonce); err != nil {
		return nil, err
	}
	d, err := a.devices.DeviceByID(ctx, e.DeviceID)
	if err != nil {
		return nil, err
	}
	if err := verify(d.PublicKey, EnrollMessage(e.ID, step.Nonce), step.Signature); err != nil {
		return nil, err
	}
	return e, nil
}

// EnrollmentOTP checks the SMS code for an enrollment.
func (a *DeviceAuth) EnrollmentOTP(ctx context.Context, step EnrollmentStep, code string) (*Enrollment, error) {
	e, err := a.openEnrollment(ctx, step)
	if err != nil {
		return nil, err
	}
	if !e.OTPDoneAt.IsZero() {
		return e, nil
	}
	ch, err := a.otp.Verify(ctx, e.OTPID, code)
	if err != nil {
		return nil, err
	}
	if ch.Purpose != otp.PurposeDeviceEnroll || ch.UserID != e.UserID {
		return nil, otp.ErrInvalidCode
	}
	now := a.now()
	if err := a.devices.MarkEnrollmentOTP(ctx, e.ID, now); err != nil {
		return nil, err
	}
	e.OTPDoneAt = now
	return e, nil
}

// EnrollmentStatus returns an enrollment for polling (the app waits on the
// liveness decision). The 128-bit id is the capability; it reveals only steps.
func (a *DeviceAuth) EnrollmentStatus(ctx context.Context, id string) (*Enrollment, error) {
	e, err := a.devices.EnrollmentByID(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return nil, ErrEnrollmentInvalid
	}
	return e, err
}

// DecideLiveness records a liveness result. In the prototype an operator
// passes or fails it by hand at /dev/liveness, standing in for a selfie match.
func (a *DeviceAuth) DecideLiveness(ctx context.Context, enrollmentID string, passed bool) (*Enrollment, error) {
	e, err := a.devices.EnrollmentByID(ctx, enrollmentID)
	if errors.Is(err, ErrNotFound) {
		return nil, ErrEnrollmentInvalid
	}
	if err != nil {
		return nil, err
	}
	now := a.now()
	if !e.open(now) || !e.LivenessRequired || !e.LivenessDoneAt.IsZero() {
		return nil, ErrEnrollmentInvalid
	}
	return a.devices.RecordLiveness(ctx, e.ID, passed, now, MaxLivenessFailures, now.Add(LivenessFailureHold))
}

// OpenLivenessEnrollments lists enrollments waiting for a liveness decision.
func (a *DeviceAuth) OpenLivenessEnrollments(ctx context.Context) ([]*Enrollment, error) {
	return a.devices.OpenLivenessEnrollments(ctx, a.now(), 50)
}

// CompleteEnrollment finishes a new-device login once every step is done: the
// old device is revoked, the new one becomes active with a NewDeviceRestriction
// window, and tokens are returned.
func (a *DeviceAuth) CompleteEnrollment(ctx context.Context, step EnrollmentStep) (*User, *TokenPair, error) {
	e, err := a.openEnrollment(ctx, step)
	if err != nil {
		return nil, nil, err
	}
	if len(e.Steps()) > 0 {
		return nil, nil, ErrEnrollmentIncomplete
	}
	u, err := a.users.UserByID(ctx, e.UserID)
	if err != nil {
		return nil, nil, err
	}
	now := a.now()
	if u.SecurityHoldUntil.After(now) {
		return nil, nil, ErrSecurityHold
	}
	sess, rt, pair, err := newDeviceSession(u.ID, e.DeviceID, now, a.accessTTL, a.refreshTTL, a.newID)
	if err != nil {
		return nil, nil, err
	}
	payload, err := json.Marshal(map[string]string{"user_id": u.ID, "device_id": e.DeviceID})
	if err != nil {
		return nil, nil, fmt.Errorf("identity: enrolled event: %w", err)
	}
	ev := events.Event{Topic: TopicDeviceEnrolled, AggregateType: "user", AggregateID: u.ID, Payload: payload, CreatedAt: now}
	if err := a.devices.CompleteEnrollment(ctx, e, now.Add(NewDeviceRestriction), sess, rt, ev, now); err != nil {
		return nil, nil, err
	}
	if u.PhoneVerifiedAt.IsZero() {
		u.PhoneVerifiedAt = now
	}
	return u, pair, nil
}

// --- request proof -----------------------------------------------------------------

// RequestProof is the device signature on a state-changing request.
type RequestProof struct {
	DeviceID  string
	Timestamp string // unix seconds, as sent
	Signature string
	Method    string
	Path      string
	IdemKey   string
	Body      []byte
}

// ErrClockSkew means the request timestamp is outside DeviceRequestMaxSkew.
var ErrClockSkew = errors.New("identity: device clock skew")

// VerifyRequest checks that a device session's request is signed by that
// session's active device within the allowed clock skew.
func (a *DeviceAuth) VerifyRequest(ctx context.Context, sess *Session, p RequestProof) error {
	if p.DeviceID == "" || p.Signature == "" || p.DeviceID != sess.DeviceID {
		return ErrDeviceProof
	}
	var ts int64
	if _, err := fmt.Sscan(p.Timestamp, &ts); err != nil {
		return ErrDeviceProof
	}
	if d := a.now().Sub(time.Unix(ts, 0)); d > DeviceRequestMaxSkew || d < -DeviceRequestMaxSkew {
		return ErrClockSkew
	}
	dev, err := a.devices.DeviceByID(ctx, p.DeviceID)
	if errors.Is(err, ErrNotFound) {
		return ErrDeviceProof
	}
	if err != nil {
		return err
	}
	if dev.Status != DeviceActive || dev.UserID != sess.UserID {
		return ErrDeviceNotActive
	}
	return verify(dev.PublicKey, RequestMessage(p.Method, p.Path, p.Timestamp, p.IdemKey, p.Body), p.Signature)
}

// Now returns the service clock (for X-Server-Time).
func (a *DeviceAuth) Now() time.Time { return a.now() }
