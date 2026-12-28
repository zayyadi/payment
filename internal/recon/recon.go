// Package recon matches Paystack settlement against the ledger and records
// every discrepancy as a recon exception for review (PRD F-9 / US-7).
package recon

import (
	"context"
	"strings"
	"time"
)

// Exception kinds.
const (
	KindMissingInLedger     = "MISSING_IN_LEDGER"
	KindMissingInSettlement = "MISSING_IN_SETTLEMENT"
	KindAmountMismatch      = "AMOUNT_MISMATCH"
	KindStatusMismatch      = "STATUS_MISMATCH"
)

// SettlementRow is one line of the PSP settlement file.
type SettlementRow struct {
	Reference string
	Amount    int64 // minor units
	Status    string
	SettledAt time.Time
}

// LedgerRow is the ledger's view of a reference.
type LedgerRow struct {
	Reference string
	Amount    int64
	State     string
}

// Exception captures a single reconciliation discrepancy.
type Exception struct {
	BusinessDate   time.Time `json:"business_date"`
	Kind           string    `json:"kind"`
	Reference      string    `json:"reference,omitempty"`
	ExpectedAmount int64     `json:"expected_amount,omitempty"`
	ActualAmount   int64     `json:"actual_amount,omitempty"`
	Detail         string    `json:"detail,omitempty"`
}

// Report summarises a reconciliation run.
type Report struct {
	BusinessDate   time.Time   `json:"business_date"`
	SettlementRows int         `json:"settlement_rows"`
	LedgerRows     int         `json:"ledger_rows"`
	Matched        int         `json:"matched"`
	AutoResolved   int         `json:"auto_resolved"`
	Exceptions     []Exception `json:"exceptions,omitempty"`
}

// SettlementSource yields the settlement rows for a business date.
type SettlementSource interface {
	Fetch(ctx context.Context, date time.Time) ([]SettlementRow, error)
}

// LedgerReader yields the ledger's rows for a business date.
type LedgerReader interface {
	Fetch(ctx context.Context, date time.Time) ([]LedgerRow, error)
}

// ExceptionStore persists exceptions.
type ExceptionStore interface {
	Save(ctx context.Context, exceptions []Exception) error
}

// Resolver converges an in-flight payment to its true PSP state. It is used to
// auto-resolve STATUS_MISMATCH exceptions; it is optional.
type Resolver interface {
	Resolve(ctx context.Context, reference string) error
}

// Reconciler runs the daily match.
type Reconciler struct {
	settlement SettlementSource
	ledger     LedgerReader
	exceptions ExceptionStore
	resolver   Resolver
}

// Option customises the reconciler.
type Option func(*Reconciler)

// WithResolver wires the payment resolver used to auto-resolve STATUS_MISMATCH.
func WithResolver(r Resolver) Option { return func(c *Reconciler) { c.resolver = r } }

// New builds a Reconciler.
func New(settlement SettlementSource, ledger LedgerReader, exceptions ExceptionStore, opts ...Option) *Reconciler {
	c := &Reconciler{settlement: settlement, ledger: ledger, exceptions: exceptions}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// Run matches settlement rows against ledger rows for one business date.
//
// Matching rules:
//   - Reference present in both, equal amounts and equal status  -> matched
//   - Status differs                                            -> STATUS_MISMATCH; auto-resolved
//     via the resolver when one is wired
//   - Amounts differ                                            -> AMOUNT_MISMATCH (human review)
//   - Only in settlement                                        -> MISSING_IN_LEDGER (human review)
//   - Only in ledger                                            -> MISSING_IN_SETTLEMENT
func (r *Reconciler) Run(ctx context.Context, date time.Time) (Report, error) {
	settlement, err := r.settlement.Fetch(ctx, date)
	if err != nil {
		return Report{}, err
	}
	ledgerRows, err := r.ledger.Fetch(ctx, date)
	if err != nil {
		return Report{}, err
	}

	byRef := make(map[string]LedgerRow, len(ledgerRows))
	for _, lr := range ledgerRows {
		byRef[lr.Reference] = lr
	}

	report := Report{BusinessDate: date, SettlementRows: len(settlement), LedgerRows: len(ledgerRows)}

	for _, s := range settlement {
		lr, ok := byRef[s.Reference]
		if !ok {
			report.Exceptions = append(report.Exceptions, Exception{
				BusinessDate:   date,
				Kind:           KindMissingInLedger,
				Reference:      s.Reference,
				ExpectedAmount: s.Amount,
				Detail:         "present in settlement, absent from ledger",
			})
			continue
		}
		delete(byRef, s.Reference)

		if lr.Amount != s.Amount {
			report.Exceptions = append(report.Exceptions, Exception{
				BusinessDate:   date,
				Kind:           KindAmountMismatch,
				Reference:      s.Reference,
				ExpectedAmount: s.Amount,
				ActualAmount:   lr.Amount,
				Detail:         "settlement amount differs from ledger",
			})
			continue
		}

		if canonicalStatus(s.Status) != canonicalStatus(lr.State) {
			// The PSP is the source of truth: converge our payment to it and, if
			// that succeeds, the mismatch is auto-resolved rather than flagged.
			if r.resolver != nil {
				if rerr := r.resolver.Resolve(ctx, s.Reference); rerr == nil {
					report.AutoResolved++
					continue
				}
			}
			report.Exceptions = append(report.Exceptions, Exception{
				BusinessDate:   date,
				Kind:           KindStatusMismatch,
				Reference:      s.Reference,
				ExpectedAmount: s.Amount,
				ActualAmount:   lr.Amount,
				Detail:         "settlement status " + s.Status + " differs from ledger state " + lr.State,
			})
			continue
		}

		report.Matched++
	}

	for ref, lr := range byRef {
		report.Exceptions = append(report.Exceptions, Exception{
			BusinessDate: date,
			Kind:         KindMissingInSettlement,
			Reference:    ref,
			ActualAmount: lr.Amount,
			Detail:       "present in ledger, absent from settlement",
		})
	}

	if len(report.Exceptions) > 0 && r.exceptions != nil {
		if err := r.exceptions.Save(ctx, report.Exceptions); err != nil {
			return report, err
		}
	}
	return report, nil
}

// canonicalStatus maps a PSP status or a payment state to a comparable token, so
// "success"/"SUCCEEDED"/"completed" compare equal. An empty value stays empty and
// therefore compares equal only to another empty value.
func canonicalStatus(s string) string {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "":
		return ""
	case "SUCCEEDED", "SUCCESS", "SUCCESSFUL", "COMPLETED", "SETTLED", "PAID":
		return "SUCCEEDED"
	case "FAILED", "FAILURE", "DECLINED", "REJECTED":
		return "FAILED"
	case "PENDING", "ONGOING", "PROCESSING", "QUEUED", "INITIATED", "AWAITING_CONFIRMATION":
		return "PENDING"
	default:
		return strings.ToUpper(strings.TrimSpace(s))
	}
}
