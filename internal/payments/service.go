package payments

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"payments/internal/events"
	"payments/internal/ledger"
	"payments/internal/payments/psp"
	"payments/internal/platform/db"

	"go.opentelemetry.io/otel"
)

// ErrInsufficientFunds is returned when a wallet cannot cover a transfer.
var ErrInsufficientFunds = errors.New("payments: insufficient funds")

// KYC / wallet-policy errors. The Gate (wired from the kyc package) returns
// these; the API maps them to 422 with a clear code.
var (
	// ErrKYCRequired means the user's tier does not permit the operation
	// (unverified users cannot send, top up or withdraw).
	ErrKYCRequired = errors.New("payments: kyc required")
	// ErrLimitExceeded means the operation would exceed the user's daily limit.
	ErrLimitExceeded = errors.New("payments: daily limit exceeded")
	// ErrWalletFrozen means the user's wallet is frozen.
	ErrWalletFrozen = errors.New("payments: wallet frozen")
)

// Gate authorizes a user's money movement against policy (KYC tier limits and
// wallet freeze). It is an optional dependency: when nil, no checks are applied
// (in-memory tests and pre-KYC deployments). The concrete implementation lives
// in internal/kyc, so payments depends only on this narrow consumer-side
// interface (AGENTS.md §4.1).
type Gate interface {
	Authorize(ctx context.Context, userID string, kind Kind, amount int64) error
}

// errTxUnsupported is returned when a transaction manager is configured but the
// wired store cannot enlist on it. It is a wiring bug, not a user error.
var errTxUnsupported = errors.New("payments: store does not support transactions")

// errSuperseded is an internal control-flow sentinel: another actor (a
// concurrent resolver, or the request that owns a claim) already moved an
// unsettled payment to a final state while this one was between reading it and
// taking the row lock. It never reaches callers.
var errSuperseded = errors.New("payments: update superseded by a concurrent writer")

// txPaymentStore is implemented by stores that can write through a caller's
// transaction. Only the SQL store implements it; the in-memory store used in
// tests does not, which is why the service degrades to its non-transactional
// path when no UnitOfWork is wired.
type txPaymentStore interface {
	CreateTx(ctx context.Context, q db.Querier, p *Payment) error
	UpdateTx(ctx context.Context, q db.Querier, p *Payment) error
}

// lockedPaymentStore is implemented by stores that can re-read a payment row
// with a write lock held until the caller's transaction ends. The service uses
// it to make every state update a compare-and-set: a resolver re-checks that the
// payment is still in flight (so a webhook and the inquiry worker cannot both
// credit it), and a request that claimed a row re-checks that it is still
// unsettled (so recovery cannot finalize underneath it). Only the SQL store
// implements it; the in-memory store used in tests skips the guard.
type lockedPaymentStore interface {
	GetForUpdateTx(ctx context.Context, q db.Querier, id string) (*Payment, error)
}

// Service orchestrates payments across the ledger, the PSP and the outbox.
type Service struct {
	store    Store
	ledger   *ledger.Ledger
	psp      psp.Client
	events   events.Recorder
	accounts AccountResolver
	uow      db.UnitOfWork
	gate     Gate
	now      func() time.Time
	newID    func() string
}

// Option customises the service (used in tests).
type Option func(*Service)

// WithClock overrides the time source.
func WithClock(now func() time.Time) Option { return func(s *Service) { s.now = now } }

// WithUnitOfWork wires the transaction manager used to write a payment row, its
// ledger movement and its outbox event atomically (roadmap §2.2). When it is
// nil the service falls back to per-statement writes, which is only safe for the
// in-memory stores used in tests; production must set it (see cmd/server).
func WithUnitOfWork(uow db.UnitOfWork) Option { return func(s *Service) { s.uow = uow } }

// WithGate wires the KYC/wallet policy gate consulted before any money moves.
// A nil gate disables enforcement (in-memory tests, pre-KYC deployments).
func WithGate(gate Gate) Option { return func(s *Service) { s.gate = gate } }

// NewService wires a payment service.
func NewService(
	store Store,
	ldg *ledger.Ledger,
	client psp.Client,
	recorder events.Recorder,
	accounts AccountResolver,
	opts ...Option,
) *Service {
	s := &Service{
		store:    store,
		ledger:   ldg,
		psp:      client,
		events:   recorder,
		accounts: accounts,
		now:      time.Now,
		newID:    newPaymentID,
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// TransferInput describes an internal, instant P2P transfer.
type TransferInput struct {
	SenderUserID    string
	RecipientUserID string
	Amount          int64
	IdempotencyKey  string
	// Approval is the user's verified approval, or nil when the session does not
	// need one. The API layer decides that; this package only records it.
	Approval *Approval
}

// Approval is a verified user approval to record on a payment (ADR 0016).
type Approval struct {
	ID          string
	Method      string
	RequestHash string
	// Consume uses the approval up inside the payment's transaction. An error
	// rolls the payment back.
	Consume func(ctx context.Context, q db.Querier) error
}

// Transfer performs an instant internal move with no PSP call on the hot path.
//
// The debit is guarded: the balance check and the ledger append happen in one
// atomic step, so two concurrent transfers can never overdraw the wallet
// (PRD F-3).
//
// When a UnitOfWork is wired, the guarded debit, the payment row and the
// success event commit together: if the payment row loses the idempotency-key
// race, the whole transaction rolls back and the loser's debit disappears with
// it. Without a UnitOfWork (tests) the loser's ledger move is reversed instead,
// with the same observable result.
func (s *Service) Transfer(ctx context.Context, in TransferInput) (*Payment, error) {
	ctx, span := otel.Tracer("payments").Start(ctx, "payments.Transfer")
	defer span.End()
	if existing, ok, err := s.byIdempotencyKey(ctx, in.SenderUserID, KindTransfer, in.IdempotencyKey); err != nil || ok {
		return existing, err
	}
	if err := s.authorize(ctx, in.SenderUserID, KindTransfer, in.Amount); err != nil {
		return nil, err
	}

	from, err := s.accounts.UserWallet(ctx, in.SenderUserID)
	if err != nil {
		return nil, err
	}
	to, err := s.accounts.UserWallet(ctx, in.RecipientUserID)
	if err != nil {
		return nil, err
	}

	p := s.newPayment(KindTransfer, in.SenderUserID, in.Amount, in.IdempotencyKey)
	p.CounterpartyUserID = in.RecipientUserID
	if in.Approval != nil {
		p.ApprovalID, p.ApprovalMethod, p.RequestHash = in.Approval.ID, in.Approval.Method, in.Approval.RequestHash
	}
	if err := p.apply(StateSucceeded, s.now()); err != nil {
		return nil, err
	}

	var posted *ledger.Transaction
	err = s.withinTx(ctx, func(ctx context.Context, q db.Querier) error {
		if in.Approval != nil {
			if err := in.Approval.Consume(ctx, q); err != nil {
				return err
			}
		}
		moved, err := s.moveGuarded(ctx, q, from, to, p.Amount, p.Reference)
		if err != nil {
			return err
		}
		posted = moved
		if err := s.insertPayment(ctx, q, p); err != nil {
			return err
		}
		return s.recordEvent(ctx, q, events.TopicPaymentSucceeded, p)
	})
	switch {
	case errors.Is(err, ledger.ErrInsufficientFunds):
		return nil, ErrInsufficientFunds
	case errors.Is(err, ErrDuplicatePayment) && p.IdempotencyKey != "":
		// Lost the idempotency-key race. With a transaction the rollback above
		// already undid our debit; without one, undo it explicitly so the
		// sender is not debited twice.
		if s.uow == nil {
			if _, rerr := s.ledger.Reverse(ctx, posted, p.Reference+"-reversal"); rerr != nil {
				return nil, fmt.Errorf("payments: reverse duplicate transfer %s: %w", p.Reference, rerr)
			}
		}
		return s.idempotencyWinner(ctx, p)
	case err != nil:
		return nil, err
	}
	return p, nil
}

// TopUpInput describes a card / mobile-money top-up.
type TopUpInput struct {
	UserID         string
	Email          string
	Amount         int64
	Channel        psp.Channel
	IdempotencyKey string
}

// TopUp collects funds via the PSP. An indeterminate outcome yields a payment
// in AWAITING_CONFIRMATION, never a guessed FAILED.
//
// The idempotency key is claimed by creating the payment row before the PSP is
// called, so two concurrent same-key top-ups cannot both charge the card: the
// loser returns the winner without ever reaching the PSP. The PSP charge is an
// external side effect and cannot sit inside a database transaction; once its
// answer is known the resulting state, the ledger credit (on success) and the
// event are written atomically.
func (s *Service) TopUp(ctx context.Context, in TopUpInput) (*Payment, error) {
	ctx, span := otel.Tracer("payments").Start(ctx, "payments.TopUp")
	defer span.End()
	if existing, ok, err := s.byIdempotencyKey(ctx, in.UserID, KindTopUp, in.IdempotencyKey); err != nil || ok {
		return existing, err
	}
	if err := s.authorize(ctx, in.UserID, KindTopUp, in.Amount); err != nil {
		return nil, err
	}

	p := s.newPayment(KindTopUp, in.UserID, in.Amount, in.IdempotencyKey)
	winner, claimed, err := s.claim(ctx, p)
	if err != nil {
		return nil, err
	}
	if !claimed {
		return winner, nil
	}

	result, err := s.psp.Charge(ctx, psp.ChargeRequest{
		Reference: p.Reference,
		UserID:    in.UserID,
		Email:     in.Email,
		Amount:    in.Amount,
		Currency:  p.Currency,
		Channel:   in.Channel,
	})
	p.ProviderRef = result.ProviderRef

	switch {
	case errors.Is(err, psp.ErrIndeterminate):
		// Unknown outcome: hand off to inquiry + reconciliation.
		p.FailureReason = ""
		if aerr := p.apply(StateAwaitingConfirmation, s.now()); aerr != nil {
			return nil, aerr
		}
		return s.atomicUpdate(ctx, p, events.TopicPaymentPending, nil)
	case err != nil:
		p.FailureReason = err.Error()
		if aerr := p.apply(StateFailed, s.now()); aerr != nil {
			return nil, aerr
		}
		return s.atomicUpdate(ctx, p, events.TopicPaymentFailed, nil)
	}

	if result.Status != psp.StatusSucceeded {
		p.FailureReason = result.Message
		if aerr := p.apply(StateFailed, s.now()); aerr != nil {
			return nil, aerr
		}
		return s.atomicUpdate(ctx, p, events.TopicPaymentFailed, nil)
	}

	if err := p.apply(StateSucceeded, s.now()); err != nil {
		return nil, err
	}
	return s.atomicUpdate(ctx, p, events.TopicPaymentSucceeded, func(ctx context.Context, q db.Querier) error {
		return s.creditFromPSP(ctx, q, p)
	})
}

// WithdrawalInput describes a payout to a verified bank account.
type WithdrawalInput struct {
	UserID         string
	Amount         int64
	AccountName    string
	AccountNumber  string
	BankCode       string
	IdempotencyKey string
}

// Withdraw debits the wallet immediately and pays out asynchronously.
//
// The idempotency key is claimed before any money moves or the PSP is called, so
// two concurrent same-key withdrawals cannot both submit a payout: the loser
// returns the winner having held no funds and called no PSP. The hold uses the
// guarded transfer, so a wallet cannot be overdrawn by concurrent withdrawals.
// The final state and its event are written atomically (the hold's reversal on a
// rejection commits with the FAILED row).
//
// A claim that dies before finalizing leaves the payment INITIATED. The
// settlement worker recovers it (ListUnsettledWithdrawals includes INITIATED):
// if no ledger hold exists nothing moved and it fails; if a hold exists it asks
// the PSP for the true transfer status (see SettleWithdrawal).
func (s *Service) Withdraw(ctx context.Context, in WithdrawalInput) (*Payment, error) {
	ctx, span := otel.Tracer("payments").Start(ctx, "payments.Withdraw")
	defer span.End()
	if existing, ok, err := s.byIdempotencyKey(ctx, in.UserID, KindWithdrawal, in.IdempotencyKey); err != nil || ok {
		return existing, err
	}
	if err := s.authorize(ctx, in.UserID, KindWithdrawal, in.Amount); err != nil {
		return nil, err
	}

	wallet, err := s.accounts.UserWallet(ctx, in.UserID)
	if err != nil {
		return nil, err
	}
	settlement, err := s.accounts.PSPSettlement(ctx)
	if err != nil {
		return nil, err
	}

	p := s.newPayment(KindWithdrawal, in.UserID, in.Amount, in.IdempotencyKey)
	winner, claimed, err := s.claim(ctx, p)
	if err != nil {
		return nil, err
	}
	if !claimed {
		return winner, nil
	}

	// Hold funds: debit the wallet into the settlement account up front. The
	// guard makes the balance check atomic. This commit is deliberately outside
	// the PSP round-trip so no database lock is held across the network.
	if _, err := s.ledger.TransferGuarded(ctx, wallet, settlement, in.Amount, p.Reference); err != nil {
		if errors.Is(err, ledger.ErrInsufficientFunds) {
			// Nothing was held and no payout was submitted; record the failure so
			// the idempotency key stays replayable, then report insufficient funds.
			if _, ferr := s.failAfterClaim(ctx, p, "insufficient funds"); ferr != nil {
				return nil, ferr
			}
			return nil, ErrInsufficientFunds
		}
		return nil, err
	}

	result, payErr := s.psp.Transfer(ctx, psp.TransferRequest{
		Reference:     p.Reference,
		Amount:        in.Amount,
		Currency:      p.Currency,
		AccountName:   in.AccountName,
		AccountNumber: in.AccountNumber,
		BankCode:      in.BankCode,
		Narration:     "Wallet withdrawal",
	})
	p.ProviderRef = result.ProviderRef

	switch {
	case errors.Is(payErr, psp.ErrIndeterminate):
		if aerr := p.apply(StateAwaitingConfirmation, s.now()); aerr != nil {
			return nil, aerr
		}
		return s.atomicUpdate(ctx, p, events.TopicPaymentPending, nil)
	case payErr != nil || result.Status == psp.StatusFailed:
		// Reject: reverse the hold and write the FAILED row in one transaction.
		p.FailureReason = result.Message
		if aerr := p.apply(StateFailed, s.now()); aerr != nil {
			return nil, aerr
		}
		return s.atomicUpdate(ctx, p, events.TopicPaymentFailed, func(ctx context.Context, q db.Querier) error {
			_, rerr := s.reverseByRef(ctx, q, p.Reference, p.Reference+"-reversal")
			return rerr
		})
	default:
		// Accepted by the PSP; settles asynchronously via the settlement worker.
		if aerr := p.apply(StatePending, s.now()); aerr != nil {
			return nil, aerr
		}
		return s.atomicUpdate(ctx, p, topicForState(p.State), nil)
	}
}

// Get returns a payment by id.
func (s *Service) Get(ctx context.Context, id string) (*Payment, error) {
	return s.store.Get(ctx, id)
}

// ByIdempotencyKey returns the payment the user already created for a key on
// this kind of payment, if any.
func (s *Service) ByIdempotencyKey(ctx context.Context, userID string, kind Kind, key string) (*Payment, bool, error) {
	return s.byIdempotencyKey(ctx, userID, kind, key)
}

// Resolve reconciles an in-flight payment by asking the PSP for the true
// outcome and applying it. It dispatches on the payment kind so a top-up and a
// withdrawal each take their correct settlement path. It is the single entry
// point for webhooks and background workers, and is safe to call repeatedly.
func (s *Service) Resolve(ctx context.Context, reference string) (*Payment, error) {
	ctx, span := otel.Tracer("payments").Start(ctx, "payments.Resolve")
	defer span.End()
	p, err := s.store.ByReference(ctx, reference)
	if err != nil {
		return nil, err
	}
	switch p.Kind {
	case KindTopUp:
		return s.VerifyCharge(ctx, reference)
	case KindWithdrawal:
		return s.SettleWithdrawal(ctx, reference)
	default:
		// Transfers settle synchronously and have nothing to resolve.
		return p, nil
	}
}

// VerifyCharge resolves an in-flight top-up by asking the PSP for the true
// status and applying the resulting terminal transition. It is safe to call
// repeatedly: a top-up that is not in flight (anything other than PENDING or
// AWAITING_CONFIRMATION) is returned unchanged, and an indeterminate verify
// leaves the payment in place for the next cycle. Concurrent resolves are also
// safe: the credit runs under a row lock that re-checks the state, so exactly
// one resolve wins and the rest are no-ops (see atomicUpdate).
func (s *Service) VerifyCharge(ctx context.Context, reference string) (*Payment, error) {
	ctx, span := otel.Tracer("payments").Start(ctx, "payments.VerifyCharge")
	defer span.End()
	p, err := s.store.ByReference(ctx, reference)
	if err != nil {
		return nil, err
	}
	if p.Kind != KindTopUp {
		return p, nil
	}
	// Only an unsettled top-up has an open question for the PSP. Checking the
	// exact states rather than Terminal() matters: SUCCEEDED is not Terminal()
	// (it can still become REVERSED), so a duplicate webhook for an
	// already-succeeded top-up would otherwise re-run the credit and
	// double-fund the wallet. INITIATED is included so a claimed top-up whose
	// request died before recording the outcome is recovered by the inquiry
	// worker.
	if !unsettled(p.State) {
		return p, nil
	}

	result, err := s.psp.Verify(ctx, reference)
	if errors.Is(err, psp.ErrIndeterminate) {
		return p, nil // still unknown; retry on the next inquiry cycle
	}
	if errors.Is(err, psp.ErrNotFound) {
		// The PSP has no record of the charge: a claimed top-up whose request died
		// before the charge was submitted. Nothing was collected, so fail it
		// rather than leave it stuck in flight.
		p.FailureReason = "charge not found at PSP"
		if aerr := p.apply(StateFailed, s.now()); aerr != nil {
			return nil, aerr
		}
		return s.atomicUpdate(ctx, p, events.TopicPaymentFailed, nil)
	}
	if err != nil {
		return nil, err
	}

	switch result.Status {
	case psp.StatusSucceeded:
		if err := p.apply(StateSucceeded, s.now()); err != nil {
			return nil, err
		}
		return s.atomicUpdate(ctx, p, events.TopicPaymentSucceeded, func(ctx context.Context, q db.Querier) error {
			return s.creditFromPSP(ctx, q, p)
		})
	case psp.StatusFailed:
		p.FailureReason = result.Message
		if err := p.apply(StateFailed, s.now()); err != nil {
			return nil, err
		}
		return s.atomicUpdate(ctx, p, events.TopicPaymentFailed, nil)
	default:
		return p, nil // still pending
	}
}

// SettleWithdrawal resolves an in-flight withdrawal (PENDING after acceptance,
// or AWAITING_CONFIRMATION after an indeterminate payout) by asking the PSP for
// the true transfer status:
//
//   - success: PENDING/AWAITING_CONFIRMATION -> SUCCEEDED, emit
//     withdrawal.settled. The hold already moved wallet -> settlement, so no
//     further ledger move is needed.
//   - failure: reverse the hold (settlement -> wallet), -> FAILED, emit
//     payment.failed. The reversal and the state change commit together.
//
// It is idempotent: terminal payments are returned unchanged, an indeterminate
// verify leaves the payment for the next cycle, and concurrent resolves are
// serialised by a row lock so the hold is only ever reversed or settled once.
func (s *Service) SettleWithdrawal(ctx context.Context, reference string) (*Payment, error) {
	ctx, span := otel.Tracer("payments").Start(ctx, "payments.SettleWithdrawal")
	defer span.End()
	p, err := s.store.ByReference(ctx, reference)
	if err != nil {
		return nil, err
	}
	if p.Kind != KindWithdrawal {
		return p, nil
	}
	if !unsettled(p.State) {
		return p, nil
	}

	// A claimed withdrawal that never reached PENDING may not have submitted a
	// payout (its request died after claiming but before or during the PSP call).
	// Decide conservatively from the ledger: with no committed hold nothing
	// moved and no payout can exist, so fail it; with a hold, fall through and
	// ask the PSP for the transfer's true status.
	initiated := p.State == StateInitiated
	if initiated {
		held, herr := s.withdrawalHeld(ctx, reference)
		if herr != nil {
			return nil, herr
		}
		if !held {
			p.FailureReason = "withdrawal never held funds"
			if aerr := p.apply(StateFailed, s.now()); aerr != nil {
				return nil, aerr
			}
			return s.atomicUpdate(ctx, p, events.TopicPaymentFailed, nil)
		}
	}

	result, err := s.psp.VerifyTransfer(ctx, reference)
	if errors.Is(err, psp.ErrIndeterminate) {
		return p, nil // still unknown; retry on the next cycle
	}
	if errors.Is(err, psp.ErrNotFound) {
		// No payout exists for this reference. That is expected for a claimed
		// withdrawal whose payout was never submitted: reverse the hold and fail.
		// For a payment already recorded PENDING a payout was submitted, so a
		// missing record is anomalous — surface it rather than reverse.
		if !initiated {
			return nil, fmt.Errorf("payments: transfer %s not found at PSP while %s: %w", reference, p.State, err)
		}
		p.FailureReason = "transfer not found at PSP"
		if aerr := p.apply(StateFailed, s.now()); aerr != nil {
			return nil, aerr
		}
		return s.atomicUpdate(ctx, p, events.TopicPaymentFailed, func(ctx context.Context, q db.Querier) error {
			_, rerr := s.reverseByRef(ctx, q, p.Reference, p.Reference+"-reversal")
			return rerr
		})
	}
	if err != nil {
		return nil, err
	}

	switch result.Status {
	case psp.StatusSucceeded:
		if err := p.apply(StateSucceeded, s.now()); err != nil {
			return nil, err
		}
		return s.atomicUpdate(ctx, p, events.TopicWithdrawalSettled, nil)
	case psp.StatusFailed:
		// Undo the hold; the payout never left, so the money returns to the
		// wallet. The reversal commits with the FAILED row.
		p.FailureReason = result.Message
		if err := p.apply(StateFailed, s.now()); err != nil {
			return nil, err
		}
		return s.atomicUpdate(ctx, p, events.TopicPaymentFailed, func(ctx context.Context, q db.Querier) error {
			_, rerr := s.reverseByRef(ctx, q, p.Reference, p.Reference+"-reversal")
			return rerr
		})
	default:
		return p, nil // still processing
	}
}

// claim reserves a payment's idempotency key by creating the row (state
// INITIATED) before any external side effect. It returns claimed=true with p on
// success, or claimed=false with the existing winner when another request
// already claimed the key. This is what closes the concurrent same-key race: the
// loser never holds funds or calls the PSP.
func (s *Service) claim(ctx context.Context, p *Payment) (winner *Payment, claimed bool, err error) {
	err = s.store.Create(ctx, p)
	switch {
	case errors.Is(err, ErrDuplicatePayment) && p.IdempotencyKey != "":
		w, werr := s.idempotencyWinner(ctx, p)
		return w, false, werr
	case err != nil:
		return nil, false, err
	}
	return p, true, nil
}

// failAfterClaim marks a claimed-but-not-completed payment FAILED and emits
// payment.failed. The claimed row (and its idempotency key) is kept so a retry
// replays the failure instead of re-attempting the operation.
func (s *Service) failAfterClaim(ctx context.Context, p *Payment, reason string) (*Payment, error) {
	p.FailureReason = reason
	if err := p.apply(StateFailed, s.now()); err != nil {
		return nil, err
	}
	return s.atomicUpdate(ctx, p, events.TopicPaymentFailed, nil)
}

// withdrawalHeld reports whether a withdrawal's hold has committed, i.e. a
// ledger transaction exists with the withdrawal's reference. Recovery uses it to
// tell "claimed but nothing moved" from "funds are held, ask the PSP".
func (s *Service) withdrawalHeld(ctx context.Context, reference string) (bool, error) {
	if _, err := s.ledger.TransactionByReference(ctx, reference); err != nil {
		if errors.Is(err, ledger.ErrTransactionNotFound) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// atomicUpdate writes an existing payment's new state and its event in one
// transaction, running extra first inside it so an adjacent ledger movement (a
// reversal) commits with the state change.
//
// It is a compare-and-set. When the store can lock, the row is re-read FOR
// UPDATE inside the transaction and the update only proceeds while the payment
// is still unsettled. That closes two races: two resolvers (a webhook and the
// inquiry worker) cannot both observe an in-flight payment and both credit it,
// and a recovery worker cannot finalize a payment while the request that owns
// it is still applying its own outcome. The loser returns the settled payment
// unchanged.
func (s *Service) atomicUpdate(ctx context.Context, p *Payment, topic string, extra func(context.Context, db.Querier) error) (*Payment, error) {
	err := s.withinTx(ctx, func(ctx context.Context, q db.Querier) error {
		if q != nil {
			if locked, ok := s.store.(lockedPaymentStore); ok {
				current, err := locked.GetForUpdateTx(ctx, q, p.ID)
				if err != nil {
					return err
				}
				if !unsettled(current.State) {
					return errSuperseded
				}
			}
		}
		if extra != nil {
			if err := extra(ctx, q); err != nil {
				return err
			}
		}
		if err := s.updatePayment(ctx, q, p); err != nil {
			return err
		}
		return s.recordEvent(ctx, q, topic, p)
	})
	switch {
	case errors.Is(err, errSuperseded):
		// Another writer already finalized it. Return the payment as it now
		// stands and do not apply this outcome a second time.
		return s.store.Get(ctx, p.ID)
	case err != nil:
		return nil, err
	}
	return p, nil
}

// unsettled reports whether a payment is still awaiting a final outcome, so a
// caller may still apply one. INITIATED is included because a claimed payment
// has not been finalized yet; SUCCEEDED is deliberately excluded because a
// succeeded payment (which can still become REVERSED) must never be
// settled/credited a second time.
func unsettled(s State) bool {
	return s == StateInitiated || s == StatePending || s == StateAwaitingConfirmation
}

// authorize consults the policy gate (KYC limits + wallet freeze) before any
// money moves. A nil gate allows everything (tests, pre-KYC deployments).
func (s *Service) authorize(ctx context.Context, userID string, kind Kind, amount int64) error {
	if s.gate == nil {
		return nil
	}
	return s.gate.Authorize(ctx, userID, kind, amount)
}

// withinTx runs fn inside the configured transaction, or directly (with a nil
// Querier) when none is wired. A nil Querier tells the store helpers to use
// their own connection, which is only correct for the in-memory test stores.
func (s *Service) withinTx(ctx context.Context, fn func(context.Context, db.Querier) error) error {
	if s.uow == nil {
		return fn(ctx, nil)
	}
	return s.uow.WithinTx(ctx, fn)
}

// moveGuarded performs a guarded debit either inside the caller's transaction
// or on the store's own connection.
func (s *Service) moveGuarded(ctx context.Context, q db.Querier, from, to string, amount int64, reference string) (*ledger.Transaction, error) {
	if q != nil {
		return s.ledger.TransferGuardedTx(ctx, q, from, to, amount, reference)
	}
	return s.ledger.TransferGuarded(ctx, from, to, amount, reference)
}

// move performs an unguarded transfer (a credit) inside the caller's
// transaction or on the store's own connection.
func (s *Service) move(ctx context.Context, q db.Querier, from, to string, amount int64, reference string) (*ledger.Transaction, error) {
	if q != nil {
		return s.ledger.TransferTx(ctx, q, from, to, amount, reference)
	}
	return s.ledger.Transfer(ctx, from, to, amount, reference)
}

// reverseByRef posts a compensating reversal inside the caller's transaction or
// on the store's own connection.
func (s *Service) reverseByRef(ctx context.Context, q db.Querier, reference, reversalReference string) (*ledger.Transaction, error) {
	if q != nil {
		return s.ledger.ReverseByReferenceTx(ctx, q, reference, reversalReference)
	}
	return s.ledger.ReverseByReference(ctx, reference, reversalReference)
}

// insertPayment stores a new payment row, enlisting on q when given.
func (s *Service) insertPayment(ctx context.Context, q db.Querier, p *Payment) error {
	if q != nil {
		ts, ok := s.store.(txPaymentStore)
		if !ok {
			return errTxUnsupported
		}
		return ts.CreateTx(ctx, q, p)
	}
	return s.store.Create(ctx, p)
}

// updatePayment persists a payment's mutable fields, enlisting on q when given.
func (s *Service) updatePayment(ctx context.Context, q db.Querier, p *Payment) error {
	if q != nil {
		ts, ok := s.store.(txPaymentStore)
		if !ok {
			return errTxUnsupported
		}
		return ts.UpdateTx(ctx, q, p)
	}
	return s.store.Update(ctx, p)
}

// recordEvent writes a payment event to the outbox, enlisting on q when given.
// A marshal or insert failure is returned so the enclosing transaction aborts:
// events are never silently dropped (AGENTS.md golden rule #6).
func (s *Service) recordEvent(ctx context.Context, q db.Querier, topic string, p *Payment) error {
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
		return fmt.Errorf("payments: marshal %s event for %s: %w", topic, p.ID, err)
	}
	e := events.Event{
		ID:            newEventID(),
		Topic:         topic,
		AggregateType: "payment",
		AggregateID:   p.ID,
		Payload:       payload,
		CreatedAt:     s.now(),
	}
	if q != nil {
		return events.RecordWith(ctx, q, e)
	}
	return s.events.Record(ctx, e)
}

// creditFromPSP moves the settled amount from the PSP settlement account into
// the user's wallet, enlisting on q when given.
func (s *Service) creditFromPSP(ctx context.Context, q db.Querier, p *Payment) error {
	wallet, err := s.accounts.UserWallet(ctx, p.UserID)
	if err != nil {
		return err
	}
	settlement, err := s.accounts.PSPSettlement(ctx)
	if err != nil {
		return err
	}
	_, err = s.move(ctx, q, settlement, wallet, p.Amount, p.Reference)
	return err
}

// byIdempotencyKey finds the payment this user already created for key on this
// kind of payment. Keys are scoped to (user, kind) so one user's key can never
// return another user's payment.
func (s *Service) byIdempotencyKey(ctx context.Context, userID string, kind Kind, key string) (*Payment, bool, error) {
	if key == "" {
		return nil, false, nil
	}
	return s.store.ByIdempotencyKey(ctx, userID, kind, key)
}

// idempotencyWinner re-reads the payment that won an idempotency-key race
// against lost, which carries the same (user, kind, key) scope.
func (s *Service) idempotencyWinner(ctx context.Context, lost *Payment) (*Payment, error) {
	existing, ok, err := s.store.ByIdempotencyKey(ctx, lost.UserID, lost.Kind, lost.IdempotencyKey)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("%w: idempotency key %s vanished after conflict", ErrNotFound, lost.IdempotencyKey)
	}
	return existing, nil
}

func (s *Service) newPayment(kind Kind, userID string, amount int64, idempotencyKey string) *Payment {
	now := s.now()
	id := s.newID()
	return &Payment{
		ID:             id,
		Kind:           kind,
		State:          StateInitiated,
		UserID:         userID,
		Amount:         amount,
		Currency:       "NGN",
		Reference:      id,
		IdempotencyKey: idempotencyKey,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
}

// topicForState maps a terminal/in-flight payment state to the event topic.
func topicForState(state State) string {
	switch state {
	case StateSucceeded:
		return events.TopicPaymentSucceeded
	case StateFailed:
		return events.TopicPaymentFailed
	case StateReversed:
		return events.TopicPaymentReversed
	default:
		return events.TopicPaymentPending
	}
}

func newPaymentID() string {
	return "pay_" + randomHex()
}

func newEventID() string {
	return "evt_" + randomHex()
}

func randomHex() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprint(time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}
