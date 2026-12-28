// Package psp defines the payment-service-provider boundary. The rest of the
// system talks to Paystack (and any future provider) through this interface.
package psp

import (
	"context"
	"errors"
	"time"
)

// ErrIndeterminate signals that the PSP outcome is unknown (timeout, network
// error, 5xx). Callers must NOT map it to FAILED — the payment should enter
// AWAITING_CONFIRMATION and be resolved by inquiry or reconciliation.
var ErrIndeterminate = errors.New("psp: indeterminate outcome")

// Operation outcome labels for Observer.
const (
	OutcomeSuccess       = "success"
	OutcomeError         = "error"
	OutcomeIndeterminate = "indeterminate"
	OutcomeNotFound      = "not_found"
)

// Observer records the outcome and latency of each PSP operation for metrics.
// Implementations must be safe for concurrent use.
type Observer interface {
	Observe(operation, outcome string, d time.Duration)
}

// ErrNotFound signals that the PSP has no record of the reference (HTTP 404).
// For a verify call this means the charge/transfer was never submitted, which
// lets a recovery worker fail a claimed-but-never-sent payment instead of
// retrying forever or guessing.
var ErrNotFound = errors.New("psp: reference not found")

// Status is the normalised PSP charge status.
type Status string

const (
	StatusSucceeded Status = "SUCCEEDED"
	StatusFailed    Status = "FAILED"
	StatusPending   Status = "PENDING"
	StatusUnknown   Status = "UNKNOWN"
)

// Channel is the funding channel for a top-up.
type Channel string

const (
	ChannelCard         Channel = "card"
	ChannelMobileMoney  Channel = "mobile_money"
	ChannelBankTransfer Channel = "bank_transfer"
)

// ChargeRequest asks the PSP to collect money from a customer.
type ChargeRequest struct {
	Reference   string
	UserID      string
	Email       string
	Amount      int64 // minor units
	Currency    string
	Channel     Channel
	CallbackURL string
}

// ChargeResult is the PSP's response to a charge.
type ChargeResult struct {
	Status      Status
	Reference   string
	ProviderRef string
	Message     string
}

// TransferRequest asks the PSP to pay out to a bank account.
type TransferRequest struct {
	Reference     string
	Amount        int64
	Currency      string
	AccountName   string
	AccountNumber string
	BankCode      string
	Narration     string
}

// TransferResult is the PSP's response to a payout.
type TransferResult struct {
	Status      Status
	Reference   string
	ProviderRef string
	Message     string
}

// Client is the provider-agnostic PSP boundary.
type Client interface {
	// Charge collects funds. It returns ErrIndeterminate when the outcome is
	// unknown.
	Charge(ctx context.Context, req ChargeRequest) (ChargeResult, error)
	// Verify confirms the true status of a previously-initiated charge.
	Verify(ctx context.Context, reference string) (ChargeResult, error)
	// Transfer pays out to a bank account.
	Transfer(ctx context.Context, req TransferRequest) (TransferResult, error)
	// VerifyTransfer confirms the true status of a previously-initiated payout.
	// It is the payout counterpart to Verify and is used by the settlement
	// worker and the webhook to resolve a withdrawal's real outcome.
	VerifyTransfer(ctx context.Context, reference string) (TransferResult, error)
}
