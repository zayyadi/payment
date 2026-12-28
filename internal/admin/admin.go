// Package admin implements privileged operations for the ops persona (PRD F-8):
// freezing a wallet, reversing a payment, and reading/verifying the audit log.
// Every action writes an append-only, hash-chained audit entry.
package admin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"payments/internal/audit"
	"payments/internal/events"
	"payments/internal/identity"
	"payments/internal/kyc"
	"payments/internal/ledger"
	"payments/internal/payments"
	"payments/internal/platform/db"
	"payments/internal/recon"
	"payments/internal/totp"
)

// ErrNotReversible means the payment cannot be reversed (not succeeded, or a
// withdrawal whose payout already left via the PSP).
var ErrNotReversible = errors.New("admin: payment is not reversible")

// ErrNotFound means the target user or record does not exist.
var ErrNotFound = errors.New("admin: not found")

// ErrInvalidTOTP means the supplied 2-factor code is wrong (or not enrolled).
var ErrInvalidTOTP = errors.New("admin: invalid TOTP code")

// WalletStore is the narrow identity surface admin needs.
type WalletStore interface {
	UserByID(ctx context.Context, id string) (*identity.User, error)
	WalletStatus(ctx context.Context, userID string) (string, error)
	SetWalletStatus(ctx context.Context, userID, status string) error
	SetKYC(ctx context.Context, userID string, tier int, status string) error
	SetTOTP(ctx context.Context, userID, secret string, enabled bool) error
}

// ReconRunner runs reconciliation for one business date.
type ReconRunner interface {
	Run(ctx context.Context, date time.Time) (recon.Report, error)
}

// paymentReader is the slice of the payment store admin needs to load a payment.
type paymentReader interface {
	Get(ctx context.Context, id string) (*payments.Payment, error)
}

// txUpdater is implemented by the SQL payment store; it lets the reversal write
// the payment row inside the same transaction as the ledger reversal and audit
// entry.
type txUpdater interface {
	UpdateTx(ctx context.Context, q db.Querier, p *payments.Payment) error
}

// ReconStore reads and resolves persisted recon exceptions.
type ReconStore interface {
	List(ctx context.Context, limit int) ([]recon.StoredException, error)
	MarkResolved(ctx context.Context, id string) (bool, error)
}

// Service exposes administrative operations.
type Service struct {
	payments    paymentReader
	txUpdater   txUpdater
	ledger      *ledger.Ledger
	uow         db.UnitOfWork
	events      events.Recorder
	audit       audit.Store
	wallets     WalletStore
	recon       ReconStore
	reconRunner ReconRunner
	now         func() time.Time
	newEventID  func() string
}

// NewService wires the admin service. It detects whether the payment store can
// write through a transaction (needed for reversal).
func NewService(
	paymentStore paymentReader,
	books *ledger.Ledger,
	uow db.UnitOfWork,
	recorder events.Recorder,
	auditStore audit.Store,
	wallets WalletStore,
) *Service {
	s := &Service{
		payments:   paymentStore,
		ledger:     books,
		uow:        uow,
		events:     recorder,
		audit:      auditStore,
		wallets:    wallets,
		now:        time.Now,
		newEventID: newEventID,
	}
	if tu, ok := paymentStore.(txUpdater); ok {
		s.txUpdater = tu
	}
	return s
}

// WithClock overrides the time source (tests).
func (s *Service) WithClock(now func() time.Time) *Service {
	s.now = now
	return s
}

// WithReconStore wires the recon-exception reader used by the admin view.
func (s *Service) WithReconStore(r ReconStore) *Service {
	s.recon = r
	return s
}

// WithReconRunner wires the reconciler used by manual/re-run reconciliation.
func (s *Service) WithReconRunner(r ReconRunner) *Service {
	s.reconRunner = r
	return s
}

// EnrollTOTP generates a new TOTP secret for the admin and returns it with an
// otpauth:// URI for their authenticator app. 2-factor stays off until ConfirmTOTP
// succeeds.
func (s *Service) EnrollTOTP(ctx context.Context, actor string) (secret, uri string, err error) {
	u, err := s.wallets.UserByID(ctx, actor)
	if err != nil {
		return "", "", err
	}
	secret, err = totp.GenerateSecret()
	if err != nil {
		return "", "", err
	}
	if err := s.wallets.SetTOTP(ctx, actor, secret, false); err != nil {
		return "", "", err
	}
	return secret, totp.ProvisioningURI("Payments", u.Email, secret), nil
}

// ConfirmTOTP verifies a code against the admin's enrolled secret and enables
// 2-factor for them.
func (s *Service) ConfirmTOTP(ctx context.Context, actor, code string) error {
	u, err := s.wallets.UserByID(ctx, actor)
	if err != nil {
		return err
	}
	if u.TOTPSecret == "" {
		return fmt.Errorf("%w: not enrolled", ErrInvalidTOTP)
	}
	if !totp.Verify(u.TOTPSecret, code, s.now()) {
		return ErrInvalidTOTP
	}
	if err := s.wallets.SetTOTP(ctx, actor, u.TOTPSecret, true); err != nil {
		return err
	}
	_, err = s.audit.Record(ctx, audit.Entry{Actor: actor, Action: "totp.enabled", Target: actor})
	return err
}

// RunRecon runs reconciliation for each day in [from, to] (inclusive) and audits
// the run. It is used for manual re-runs and backfill.
func (s *Service) RunRecon(ctx context.Context, actor string, from, to time.Time) ([]recon.Report, error) {
	if s.reconRunner == nil {
		return nil, errors.New("admin: recon runner not configured")
	}
	if to.Before(from) {
		return nil, fmt.Errorf("admin: end date is before start date")
	}
	if to.Sub(from) > 31*24*time.Hour {
		return nil, fmt.Errorf("admin: date range too large (max 31 days)")
	}
	var reports []recon.Report
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		r, err := s.reconRunner.Run(ctx, d)
		if err != nil {
			return reports, err
		}
		reports = append(reports, r)
	}
	_, err := s.audit.Record(ctx, audit.Entry{
		Actor: actor, Action: "recon.run",
		Target: from.Format("2006-01-02") + ".." + to.Format("2006-01-02"),
	})
	return reports, err
}

// ListReconExceptions returns open recon exceptions, newest first.
func (s *Service) ListReconExceptions(ctx context.Context, limit int) ([]recon.StoredException, error) {
	if s.recon == nil {
		return nil, errors.New("admin: recon store not configured")
	}
	return s.recon.List(ctx, limit)
}

// GrantTier sets a user's KYC tier administratively (e.g. Tier 3, which is not
// granted automatically) and marks them VERIFIED. It is audited.
func (s *Service) GrantTier(ctx context.Context, actor, userID string, tier int, reason string) error {
	if tier < int(kyc.Tier1) || tier > int(kyc.Tier3) {
		return fmt.Errorf("admin: invalid kyc tier %d (want 1..3)", tier)
	}
	if _, err := s.wallets.UserByID(ctx, userID); err != nil {
		if errors.Is(err, identity.ErrNotFound) {
			return fmt.Errorf("%w: user %s", ErrNotFound, userID)
		}
		return err
	}
	if err := s.wallets.SetKYC(ctx, userID, tier, kyc.StatusVerified); err != nil {
		return err
	}
	if _, err := s.audit.Record(ctx, audit.Entry{
		Actor: actor, Action: "kyc.grant", Reason: reason, Target: userID,
		Detail: fmt.Sprintf("tier=%d", tier),
	}); err != nil {
		return fmt.Errorf("admin: kyc.grant audit: %w", err)
	}
	return nil
}

// ResolveReconException marks an open recon exception resolved and audits it.
func (s *Service) ResolveReconException(ctx context.Context, actor, id, reason string) error {
	if s.recon == nil {
		return errors.New("admin: recon store not configured")
	}
	ok, err := s.recon.MarkResolved(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: recon exception %s", ErrNotFound, id)
	}
	_, err = s.audit.Record(ctx, audit.Entry{
		Actor: actor, Action: "recon.resolve", Reason: reason, Target: id,
	})
	return err
}

// FreezeWallet sets the wallet to FROZEN so the gate blocks all debits.
func (s *Service) FreezeWallet(ctx context.Context, actor, userID, reason string) error {
	return s.setWallet(ctx, actor, userID, "FROZEN", "wallet.freeze", reason)
}

// UnfreezeWallet restores the wallet to ACTIVE.
func (s *Service) UnfreezeWallet(ctx context.Context, actor, userID, reason string) error {
	return s.setWallet(ctx, actor, userID, "ACTIVE", "wallet.unfreeze", reason)
}

func (s *Service) setWallet(ctx context.Context, actor, userID, status, action, reason string) error {
	if _, err := s.wallets.UserByID(ctx, userID); err != nil {
		return err
	}
	if err := s.wallets.SetWalletStatus(ctx, userID, status); err != nil {
		return err
	}
	if _, err := s.audit.Record(ctx, audit.Entry{
		Actor: actor, Action: action, Reason: reason, Target: userID,
	}); err != nil {
		return fmt.Errorf("admin: %s audit: %w", action, err)
	}
	return nil
}

// ReversePayment posts a compensating ledger transaction, moves the payment to
// REVERSED, emits payment.reversed and records an audit entry — all in one
// transaction. Only a SUCCEEDED top-up or transfer can be reversed; a withdrawal
// whose payout already left cannot be clawed back through the ledger.
//
// The wallet may go negative after a reversal (PRD F-5): the ledger reversal is
// deliberately unguarded so the books always balance, and the gate will block
// further outbound movement until funds return.
func (s *Service) ReversePayment(ctx context.Context, actor, paymentID, reason string) (*payments.Payment, error) {
	p, err := s.payments.Get(ctx, paymentID)
	if err != nil {
		return nil, err
	}
	if p.State != payments.StateSucceeded {
		return nil, fmt.Errorf("%w: state %s", ErrNotReversible, p.State)
	}
	if p.Kind == payments.KindWithdrawal {
		return nil, fmt.Errorf("%w: withdrawal payout already left", ErrNotReversible)
	}
	if err := p.Reverse(s.now()); err != nil {
		return nil, err
	}
	if s.uow == nil || s.txUpdater == nil {
		return nil, errors.New("admin: reversal requires a transaction-capable store")
	}

	err = s.uow.WithinTx(ctx, func(ctx context.Context, q db.Querier) error {
		if _, err := s.ledger.ReverseByReferenceTx(ctx, q, p.Reference, p.Reference+"-admin-reversal"); err != nil {
			return fmt.Errorf("admin: reverse ledger %s: %w", p.Reference, err)
		}
		if err := s.txUpdater.UpdateTx(ctx, q, p); err != nil {
			return err
		}
		if err := s.recordEvent(ctx, q, p); err != nil {
			return err
		}
		_, err := s.audit.RecordWith(ctx, q, audit.Entry{
			Actor: actor, Action: "payment.reverse", Reason: reason, Target: p.ID, Detail: p.Reference,
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return p, nil
}

// ListAudit returns the most recent audit entries, newest first.
func (s *Service) ListAudit(ctx context.Context, limit int) ([]audit.Entry, error) {
	return s.audit.List(ctx, limit)
}

// VerifyAudit checks the whole hash chain.
func (s *Service) VerifyAudit(ctx context.Context) error {
	return s.audit.Verify(ctx)
}

func (s *Service) recordEvent(ctx context.Context, q db.Querier, p *payments.Payment) error {
	payload, err := json.Marshal(map[string]any{
		"payment_id":           p.ID,
		"user_id":              p.UserID,
		"counterparty_user_id": p.CounterpartyUserID,
		"kind":                 p.Kind,
		"state":                p.State,
		"amount":               p.Amount,
		"currency":             p.Currency,
		"reference":            p.Reference,
	})
	if err != nil {
		return fmt.Errorf("admin: marshal reversal event: %w", err)
	}
	return events.RecordWith(ctx, q, events.Event{
		ID:            s.newEventID(),
		Topic:         events.TopicPaymentReversed,
		AggregateType: "payment",
		AggregateID:   p.ID,
		Payload:       payload,
		CreatedAt:     s.now(),
	})
}

func newEventID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("evt_%d", time.Now().UnixNano())
	}
	return "evt_" + hex.EncodeToString(b[:])
}
