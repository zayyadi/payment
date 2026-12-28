package ledger

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

// This file implements the continuous ledger invariant checker required by the
// PRD (N-6): every transaction must balance, and the whole ledger must net to
// zero. Drift is a money-correctness incident, so the checker logs at ERROR and
// is meant to be scraped/alarmed on.

// UnbalancedTransaction is a transaction whose debits do not equal its credits.
type UnbalancedTransaction struct {
	ID        string
	Reference string
	Imbalance int64 // debits - credits
}

// LedgerTotals is a cheap whole-ledger summary used as a first-line check.
type LedgerTotals struct {
	Transactions int64
	Entries      int64
	// NetMinor is the signed sum of every entry (credits - debits). It must be
	// zero because every transaction balances.
	NetMinor int64
}

// IntegrityReader is the read surface the Checker needs. Keeping it separate
// from Store means the checker is optional and stores stay simple.
type IntegrityReader interface {
	// UnbalancedTransactions returns up to limit transactions whose debits do
	// not equal their credits.
	UnbalancedTransactions(ctx context.Context, limit int) ([]UnbalancedTransaction, error)
	// LedgerTotals returns whole-ledger counts and the net position.
	LedgerTotals(ctx context.Context) (LedgerTotals, error)
}

// IntegrityViolation is one detected problem.
type IntegrityViolation struct {
	Kind          string
	TransactionID string
	Reference     string
	Imbalance     int64
	Detail        string
}

// IntegrityReport is the result of a single check.
type IntegrityReport struct {
	Totals     LedgerTotals
	Violations []IntegrityViolation
}

// Healthy reports whether the ledger passed every check.
func (r IntegrityReport) Healthy() bool { return len(r.Violations) == 0 }

// Violation kinds.
const (
	ViolationUnbalanced = "UNBALANCED_TRANSACTION"
	ViolationNonZeroNet = "NONZERO_NET_POSITION"
)

// Checker periodically verifies the ledger's structural invariants.
type Checker struct {
	reader   IntegrityReader
	interval time.Duration
	log      *slog.Logger
}

// NewChecker builds a Checker. A non-positive interval falls back to 5 minutes
// (the PRD's cadence).
func NewChecker(reader IntegrityReader, interval time.Duration, log *slog.Logger) *Checker {
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	if log == nil {
		log = slog.Default()
	}
	return &Checker{reader: reader, interval: interval, log: log}
}

// Check runs every invariant once and returns a report. It never returns a
// report with an error; a read failure is returned as an error.
func (c *Checker) Check(ctx context.Context) (IntegrityReport, error) {
	totals, err := c.reader.LedgerTotals(ctx)
	if err != nil {
		return IntegrityReport{}, fmt.Errorf("ledger: check totals: %w", err)
	}

	unbalanced, err := c.reader.UnbalancedTransactions(ctx, 100)
	if err != nil {
		return IntegrityReport{}, fmt.Errorf("ledger: check unbalanced: %w", err)
	}

	report := IntegrityReport{Totals: totals}
	for _, u := range unbalanced {
		report.Violations = append(report.Violations, IntegrityViolation{
			Kind:          ViolationUnbalanced,
			TransactionID: u.ID,
			Reference:     u.Reference,
			Imbalance:     u.Imbalance,
			Detail:        "debits do not equal credits",
		})
	}
	if totals.NetMinor != 0 {
		report.Violations = append(report.Violations, IntegrityViolation{
			Kind:   ViolationNonZeroNet,
			Detail: "sum of all entries is not zero",
		})
	}
	return report, nil
}

// Run checks on a ticker until ctx is cancelled. Drift is logged at ERROR with
// enough detail to investigate; a healthy pass is logged at DEBUG to keep noise
// down.
func (c *Checker) Run(ctx context.Context) {
	ticker := time.NewTicker(c.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			c.log.Info("ledger checker stopped")
			return
		case <-ticker.C:
			report, err := c.Check(ctx)
			if err != nil {
				c.log.Error("ledger check failed", "error", err)
				continue
			}
			if !report.Healthy() {
				c.log.Error("ledger integrity violation",
					"violations", len(report.Violations),
					"net_minor", report.Totals.NetMinor,
					"transactions", report.Totals.Transactions,
					"entries", report.Totals.Entries,
				)
				for _, v := range report.Violations {
					c.log.Error("ledger integrity detail",
						"kind", v.Kind,
						"transaction_id", v.TransactionID,
						"reference", v.Reference,
						"imbalance", v.Imbalance,
						"detail", v.Detail,
					)
				}
				continue
			}
			c.log.Debug("ledger integrity ok",
				"transactions", report.Totals.Transactions,
				"entries", report.Totals.Entries,
			)
		}
	}
}
