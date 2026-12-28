// Package approvals implements signed payment approval and the transaction PIN
// (ADR 0016).
//
// A phone asks for a challenge, shows the user what it says, and signs its exact
// text: with the biometric-bound approval key, or with the PIN plus the device
// key. The challenge is consumed inside the transaction that performs the
// action, so one approval can never pay twice.
//
// The package decides whether an action is approved. It never moves money: the
// payments package only records the approval id and enforces its uniqueness.
package approvals

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"payments/internal/devicekey"
	"payments/internal/identity"
	"payments/internal/platform/db"
)

// Sentinel errors, mapped to stable codes by the API layer.
var (
	ErrInvalidRequest   = errors.New("approvals: invalid request")
	ErrApprovalRequired = errors.New("approvals: approval required")
	ErrApprovalInvalid  = errors.New("approvals: approval does not match this request")
	ErrApprovalExpired  = errors.New("approvals: approval expired")
	// ErrApprovalUsed means the approval was already consumed. For a payment the
	// caller should look the payment up by its idempotency key.
	ErrApprovalUsed     = errors.New("approvals: approval already used")
	ErrMethodNotAllowed = errors.New("approvals: approval method not offered")
	ErrKeyReused        = errors.New("approvals: idempotency key reused with different details")
	ErrPINOnlyLimit     = errors.New("approvals: PIN-only daily limit exceeded")
	ErrSecurityHold     = errors.New("approvals: account is on a security hold")
	ErrRateLimited      = errors.New("approvals: too many attempts")
	ErrWeakPIN          = errors.New("approvals: PIN is too easy to guess")
	ErrPINLocked        = errors.New("approvals: PIN is locked")
	ErrPINAlreadySet    = errors.New("approvals: PIN is already set")
	ErrPINSetupClosed   = errors.New("approvals: PIN setup window has closed")
)

// WrongPINError reports a wrong PIN and how many tries are left before lockout.
type WrongPINError struct{ AttemptsLeft int }

func (e WrongPINError) Error() string {
	return "approvals: wrong PIN, " + strconv.Itoa(e.AttemptsLeft) + " attempts left"
}

// Action is what an approval authorises (approval_challenges.action).
type Action string

// Actions built so far. WITHDRAWAL waits for the server-side account-name
// lookup (POST /v1/bank-accounts/resolve); the rest wait for their endpoints.
const (
	ActionTransfer    Action = "TRANSFER"
	ActionPINChange   Action = "PIN_CHANGE"
	ActionApprovalKey Action = "APPROVAL_KEY"
)

func (a Action) movesMoney() bool { return a == ActionTransfer }

// Approval methods (payments.approval_method).
const (
	MethodBiometric = "BIOMETRIC"
	MethodPIN       = "PIN"
)

// Defaults and fixed limits (ADR 0016).
const (
	DefaultTTL         = 3 * time.Minute
	DefaultPINOnlyCap  = 5_000_000 // ₦50,000 in kobo
	MaxPINAttempts     = 5
	PINSetupWindow     = 30 * time.Minute
	ApprovalKeyCooloff = 24 * time.Hour
	StaleAfter         = 7 * 24 * time.Hour
)

// Request is the action being approved, resolved from server-side data. The same
// Request is built when the challenge is created and when it is used.
type Request struct {
	UserID         string
	DeviceID       string
	Action         Action
	IdempotencyKey string

	// Transfers.
	Amount          int64 // kobo
	RecipientUserID string
	RecipientHandle string // display only; the recipient is bound by user id

	// Approval-key replacement: SHA-256 fingerprint of the new key.
	KeyFingerprint string
}

// Hash identifies what is approved, for comparing a retry with the original.
func (r Request) Hash() string {
	sum := sha256.Sum256([]byte(strings.Join([]string{"request/v1", string(r.Action),
		strconv.FormatInt(r.Amount, 10), "NGN", r.RecipientUserID, r.KeyFingerprint}, "\n")))
	return hex.EncodeToString(sum[:])
}

func (r Request) validate() error {
	if r.UserID == "" || r.DeviceID == "" || len(r.IdempotencyKey) < 8 || len(r.IdempotencyKey) > 128 {
		return fmt.Errorf("%w: user, device and an 8-128 character idempotency key are required", ErrInvalidRequest)
	}
	switch r.Action {
	case ActionTransfer:
		if r.Amount <= 0 || r.RecipientUserID == "" || r.RecipientHandle == "" {
			return fmt.Errorf("%w: transfer needs an amount and a recipient", ErrInvalidRequest)
		}
		if r.RecipientUserID == r.UserID {
			return fmt.Errorf("%w: cannot send to yourself", ErrInvalidRequest)
		}
	case ActionPINChange:
	case ActionApprovalKey:
		if r.KeyFingerprint == "" {
			return fmt.Errorf("%w: new key fingerprint is required", ErrInvalidRequest)
		}
	default:
		return fmt.Errorf("%w: unknown action", ErrInvalidRequest)
	}
	return nil
}

// buildMessage returns the canonical text to sign (ADR 0016 §3), one field per
// line. Fields that do not apply are "-". It refuses control and invisible
// formatting characters, so no field can add a line or disguise the text.
//
// The payee-name line holds the text the app displays. KYC does not store a
// legal name yet, so for now that is the @handle.
func buildMessage(id, nonce string, r Request) (string, error) {
	payee, display := "-", "-"
	switch r.Action {
	case ActionTransfer:
		payee, display = r.RecipientUserID, "@"+strings.TrimPrefix(r.RecipientHandle, "@")
	case ActionApprovalKey:
		payee = r.KeyFingerprint
	}
	amount := strconv.FormatInt(r.Amount, 10)
	fields := []string{"approve/v1", id, nonce, string(r.Action), r.UserID, r.DeviceID, r.IdempotencyKey,
		amount, "NGN", "0", amount, payee, display, display}
	for _, f := range fields {
		if strings.ContainsFunc(f, func(c rune) bool {
			return unicode.IsControl(c) || unicode.In(c, unicode.Cf, unicode.Zl, unicode.Zp)
		}) {
			return "", fmt.Errorf("%w: control character in a field", ErrInvalidRequest)
		}
	}
	return strings.Join(fields, "\n"), nil
}

// Challenge is a stored approval challenge.
type Challenge struct {
	ID             string
	UserID         string
	DeviceID       string
	Action         Action
	IdempotencyKey string
	RequestHash    string
	Message        string
	Nonce          string
	ExpiresAt      time.Time
	ConsumedAt     time.Time
	CreatedAt      time.Time
	// Methods the user may approve with. Not stored.
	Methods []string
}

// credentials is what an account can approve with right now.
type credentials struct {
	phone         string
	deviceKey     string
	approvalKey   string
	keySetAt      time.Time // approval key replaced after enrollment
	activatedAt   time.Time
	restrictUntil time.Time
	holdUntil     time.Time
	pinSet        bool
	pinLocked     bool
}

// methods lists the allowed ways to approve an action. The PIN is a fallback,
// never a free alternative to an existing approval key.
func (c credentials) methods(a Action) []string {
	switch {
	case a != ActionApprovalKey && c.approvalKey != "":
		return []string{MethodBiometric}
	case c.pinSet:
		return []string{MethodPIN}
	default:
		return []string{}
	}
}

func (c credentials) held(now time.Time) bool {
	return c.restrictUntil.After(now) || c.holdUntil.After(now)
}

// Limiter throttles by key (httpx.RateLimiter).
type Limiter interface{ Allow(key string) bool }

// Config tunes the service. Zero values take the ADR defaults; nil limiters
// disable throttling (tests).
type Config struct {
	TTL              time.Duration
	PINOnlyDailyCap  int64
	ChallengeLimiter Limiter // challenges per user (30/hour)
	PINLimiter       Limiter // Argon2 checks per user (10/hour)
}

// Service issues and checks approvals.
type Service struct {
	store *SQLStore
	cfg   Config
	now   func() time.Time
}

// Option customises the service (tests).
type Option func(*Service)

// WithClock overrides the time source.
func WithClock(now func() time.Time) Option { return func(s *Service) { s.now = now } }

// NewService wires the approvals service.
func NewService(store *SQLStore, cfg Config, opts ...Option) *Service {
	if cfg.TTL <= 0 {
		cfg.TTL = DefaultTTL
	}
	if cfg.PINOnlyDailyCap <= 0 {
		cfg.PINOnlyDailyCap = DefaultPINOnlyCap
	}
	s := &Service{store: store, cfg: cfg, now: func() time.Time { return time.Now().UTC() }}
	for _, o := range opts {
		o(s)
	}
	return s
}

// Create returns the live challenge for a request, creating it if needed. The
// same request and key always get the same live challenge; the same key with
// different details is refused.
func (s *Service) Create(ctx context.Context, r Request) (*Challenge, error) {
	if err := r.validate(); err != nil {
		return nil, err
	}
	if s.cfg.ChallengeLimiter != nil && !s.cfg.ChallengeLimiter.Allow(r.UserID) {
		return nil, ErrRateLimited
	}
	cred, err := s.store.credentials(ctx, r.UserID, r.DeviceID)
	if err != nil {
		return nil, err
	}
	now := s.now()
	if !r.Action.movesMoney() && cred.held(now) {
		return nil, ErrSecurityHold
	}
	id, err := randomHex()
	if err != nil {
		return nil, err
	}
	nonce, err := randomHex()
	if err != nil {
		return nil, err
	}
	id = "apc_" + id
	msg, err := buildMessage(id, nonce, r)
	if err != nil {
		return nil, err
	}
	c, err := s.store.createChallenge(ctx, &Challenge{ID: id, UserID: r.UserID, DeviceID: r.DeviceID, Action: r.Action,
		IdempotencyKey: r.IdempotencyKey, RequestHash: r.Hash(), Message: msg, Nonce: nonce,
		ExpiresAt: now.Add(s.cfg.TTL), CreatedAt: now})
	if err != nil {
		return nil, err
	}
	switch {
	case c.RequestHash != r.Hash():
		return nil, ErrKeyReused
	case !c.ConsumedAt.IsZero():
		return nil, ErrApprovalUsed
	}
	c.Methods = cred.methods(r.Action)
	return c, nil
}

// Proof is what the phone sends to use a challenge. Signature is over the
// challenge message: by the approval key, or by the device key when PIN is set.
type Proof struct {
	ChallengeID string
	Signature   string
	PIN         string
}

// Authorization is a verified approval, not yet consumed.
type Authorization struct {
	ID          string
	Method      string
	RequestHash string

	svc      *Service
	userID   string
	amount   int64
	capped   bool
	keySetAt time.Time
}

// Authorize checks a proof against the request it claims to approve (ADR 0016
// §4, steps 3 and 4). The result must then be consumed in the transaction that
// performs the action.
func (s *Service) Authorize(ctx context.Context, r Request, p Proof) (*Authorization, error) {
	if err := r.validate(); err != nil {
		return nil, err
	}
	if p.ChallengeID == "" || p.Signature == "" {
		return nil, ErrApprovalRequired
	}
	c, err := s.store.challenge(ctx, p.ChallengeID)
	if err != nil {
		return nil, err
	}
	now := s.now()
	switch {
	case c.UserID != r.UserID || c.DeviceID != r.DeviceID || c.Action != r.Action ||
		c.IdempotencyKey != r.IdempotencyKey || c.RequestHash != r.Hash():
		return nil, ErrApprovalInvalid
	case !c.ConsumedAt.IsZero():
		return nil, ErrApprovalUsed
	case !now.Before(c.ExpiresAt):
		return nil, ErrApprovalExpired
	}
	cred, err := s.store.credentials(ctx, r.UserID, r.DeviceID)
	if err != nil {
		return nil, err
	}
	if !r.Action.movesMoney() && cred.held(now) {
		return nil, ErrSecurityHold
	}
	method, key := MethodBiometric, cred.approvalKey
	if p.PIN != "" {
		method, key = MethodPIN, cred.deviceKey
	}
	if !slices.Contains(cred.methods(r.Action), method) {
		return nil, ErrMethodNotAllowed
	}
	// The signature comes first, so someone without the phone cannot use up PIN
	// attempts and lock its owner out.
	pub, err := devicekey.ParsePublicKey(key)
	if err != nil {
		return nil, fmt.Errorf("approvals: stored key: %w", err)
	}
	if err := pub.Verify([]byte(c.Message), p.Signature); err != nil {
		return nil, ErrApprovalInvalid
	}
	if method == MethodPIN {
		if err := s.checkPIN(ctx, r.UserID, r.DeviceID, p.PIN); err != nil {
			return nil, err
		}
	}
	return &Authorization{ID: c.ID, Method: method, RequestHash: c.RequestHash, svc: s, userID: r.UserID, amount: r.Amount,
		capped:   r.Action.movesMoney() && (method == MethodPIN || cred.keySetAt.Add(ApprovalKeyCooloff).After(now)),
		keySetAt: cred.keySetAt}, nil
}

// Consume uses the approval up inside the caller's transaction, enforcing the
// PIN-only daily cap under a row lock so parallel payments cannot exceed it. It
// returns ErrApprovalUsed when another request consumed it first.
func (a *Authorization) Consume(ctx context.Context, q db.Querier) error {
	if q == nil {
		return errors.New("approvals: consume needs a transaction")
	}
	now := a.svc.now()
	// Consume first: a concurrent duplicate then waits here and is told the
	// approval is used, rather than being counted against the cap.
	if err := consume(ctx, q, a.ID, now); err != nil {
		return err
	}
	if !a.capped {
		return nil
	}
	used, err := lockAndSumCapped(ctx, q, a.userID, startOfDayWAT(now), a.keySetAt)
	if err != nil {
		return err
	}
	if used+a.amount > a.svc.cfg.PINOnlyDailyCap {
		return ErrPINOnlyLimit
	}
	return nil
}

// HasActiveDevice reports whether the account is bound to a phone. Such an
// account cannot move money from a session that is not on that phone.
func (s *Service) HasActiveDevice(ctx context.Context, userID string) (bool, error) {
	return s.store.hasActiveDevice(ctx, userID)
}

// Status describes what the account can approve with, for the app's screens.
type Status struct {
	PINSet       bool
	PINLocked    bool
	PINSetupOpen bool
	ApprovalKey  bool
}

// Status returns the approval setup of a device session.
func (s *Service) Status(ctx context.Context, userID, deviceID string) (Status, error) {
	c, err := s.store.credentials(ctx, userID, deviceID)
	if err != nil {
		return Status{}, err
	}
	return Status{PINSet: c.pinSet, PINLocked: c.pinLocked, ApprovalKey: c.approvalKey != "",
		PINSetupOpen: !c.pinSet && s.now().Before(c.activatedAt.Add(PINSetupWindow))}, nil
}

// ReplaceApprovalKey swaps the device's approval key after its fingerprints
// changed (ADR 0016 §6). It needs an APPROVAL_KEY approval made with the PIN.
func (s *Service) ReplaceApprovalKey(ctx context.Context, userID, deviceID, idemKey, publicKey string, p Proof) error {
	fp, err := s.NewKeyFingerprint(ctx, userID, deviceID, publicKey)
	if err != nil {
		return err
	}
	auth, err := s.Authorize(ctx, Request{UserID: userID, DeviceID: deviceID, Action: ActionApprovalKey,
		IdempotencyKey: idemKey, KeyFingerprint: fp}, p)
	if err != nil {
		return err
	}
	return s.store.replaceApprovalKey(ctx, auth, deviceID, publicKey, s.now())
}

// NewKeyFingerprint validates a proposed approval key and returns its
// fingerprint. The key must be P-256 and differ from the device's current keys.
func (s *Service) NewKeyFingerprint(ctx context.Context, userID, deviceID, publicKey string) (string, error) {
	pub, err := devicekey.ParsePublicKey(publicKey)
	if err != nil {
		return "", fmt.Errorf("%w: approval key: %w", ErrInvalidRequest, err)
	}
	cred, err := s.store.credentials(ctx, userID, deviceID)
	if err != nil {
		return "", err
	}
	for _, existing := range []string{cred.deviceKey, cred.approvalKey} {
		if existing == "" {
			continue
		}
		k, err := devicekey.ParsePublicKey(existing)
		if err != nil {
			return "", fmt.Errorf("approvals: stored key: %w", err)
		}
		if k.Fingerprint() == pub.Fingerprint() {
			return "", fmt.Errorf("%w: approval key is already in use", ErrInvalidRequest)
		}
	}
	return pub.Fingerprint(), nil
}

// DeleteStale removes unconsumed challenges StaleAfter past their expiry.
func (s *Service) DeleteStale(ctx context.Context) (int64, error) {
	return s.store.deleteStale(ctx, s.now().Add(-StaleAfter))
}

// --- PIN -------------------------------------------------------------------------

// SetPIN stores the first PIN. It is allowed once, on a device session, within
// PINSetupWindow of signup or enrollment.
func (s *Service) SetPIN(ctx context.Context, userID, deviceID, pin string) error {
	cred, err := s.store.credentials(ctx, userID, deviceID)
	if err != nil {
		return err
	}
	switch {
	case cred.pinSet:
		return ErrPINAlreadySet
	case !s.now().Before(cred.activatedAt.Add(PINSetupWindow)):
		return ErrPINSetupClosed
	}
	if err := validatePIN(pin, cred.phone); err != nil {
		return err
	}
	hash, err := identity.HashPassword(pin)
	if err != nil {
		return err
	}
	return s.store.setFirstPIN(ctx, userID, hash)
}

// ChangePIN replaces the PIN with a PIN_CHANGE approval. A locked PIN cannot be
// changed, only reset (ADR 0016 §5).
func (s *Service) ChangePIN(ctx context.Context, userID, deviceID, idemKey, newPIN string, p Proof) error {
	cred, err := s.store.credentials(ctx, userID, deviceID)
	if err != nil {
		return err
	}
	if cred.pinLocked {
		return ErrPINLocked
	}
	if err := validatePIN(newPIN, cred.phone); err != nil {
		return err
	}
	auth, err := s.Authorize(ctx, Request{UserID: userID, DeviceID: deviceID, Action: ActionPINChange, IdempotencyKey: idemKey}, p)
	if err != nil {
		return err
	}
	hash, err := identity.HashPassword(newPIN)
	if err != nil {
		return err
	}
	return s.store.changePIN(ctx, auth, deviceID, hash, s.now())
}

// checkPIN counts the attempt before checking it, so parallel guesses cannot all
// see a low count, and locks the PIN after MaxPINAttempts wrong tries.
func (s *Service) checkPIN(ctx context.Context, userID, deviceID, pin string) error {
	if s.cfg.PINLimiter != nil && !s.cfg.PINLimiter.Allow(userID) {
		return ErrRateLimited
	}
	attempt, hash, err := s.store.countPINAttempt(ctx, userID)
	if err != nil {
		return err
	}
	if attempt > MaxPINAttempts {
		return ErrPINLocked // a parallel guess already used the last attempt
	}
	err = identity.VerifyPassword(hash, pin)
	if err == nil {
		return s.store.resetPINAttempts(ctx, userID)
	}
	if !errors.Is(err, identity.ErrPasswordMismatch) {
		return err
	}
	if attempt == MaxPINAttempts {
		if err := s.store.lockPIN(ctx, userID, deviceID, s.now()); err != nil {
			return err
		}
		return ErrPINLocked
	}
	return WrongPINError{AttemptsLeft: MaxPINAttempts - attempt}
}

// validatePIN requires six ASCII digits that are not one repeated digit, a
// straight run up or down, or the end of the account's phone number.
func validatePIN(pin, phone string) error {
	if len(pin) != 6 {
		return fmt.Errorf("%w: must be 6 digits", ErrWeakPIN)
	}
	same, up, down := true, true, true
	for i := range len(pin) {
		if pin[i] < '0' || pin[i] > '9' {
			return fmt.Errorf("%w: must be 6 digits", ErrWeakPIN)
		}
		if i > 0 {
			step := int(pin[i]) - int(pin[i-1])
			same, up, down = same && step == 0, up && step == 1, down && step == -1
		}
	}
	if same || up || down || strings.HasSuffix(phone, pin) {
		return ErrWeakPIN
	}
	return nil
}

var wat = time.FixedZone("WAT", 60*60) // no DST in Nigeria

func startOfDayWAT(now time.Time) time.Time {
	n := now.In(wat)
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, wat)
}

func randomHex() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("approvals: random: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}
