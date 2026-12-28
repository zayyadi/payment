// This file implements the background workers that resolve payments the
// request path deliberately left in flight. Both call Service.Resolve, which
// asks the PSP for the authoritative status and applies the terminal
// transition through the normal state machine.
//
// Why workers exist: a top-up whose PSP call timed out becomes
// AWAITING_CONFIRMATION and must be settled even if no webhook ever arrives; a
// withdrawal accepted by the PSP sits in PENDING until the payout settles. Without
// these loops those payments would never reach a terminal state.
package payments

import (
	"context"
	"log/slog"
	"time"
)

// InquiryWorker polls top-ups stuck in AWAITING_CONFIRMATION and resolves them.
// It is the scheduler behind Service.VerifyCharge (PRD F-2 / G6).
type InquiryWorker struct {
	svc      *Service
	interval time.Duration
	minAge   time.Duration
	batch    int
	log      *slog.Logger
}

// NewInquiryWorker builds an inquiry worker. Non-positive interval/minAge/batch
// fall back to safe defaults (30s, 30s, 100).
func NewInquiryWorker(svc *Service, interval, minAge time.Duration, batch int, log *slog.Logger) *InquiryWorker {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	if minAge <= 0 {
		minAge = 30 * time.Second
	}
	if batch <= 0 {
		batch = 100
	}
	if log == nil {
		log = slog.Default()
	}
	return &InquiryWorker{svc: svc, interval: interval, minAge: minAge, batch: batch, log: log}
}

// Run polls until ctx is cancelled.
func (w *InquiryWorker) Run(ctx context.Context) {
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			w.log.Info("inquiry worker stopped")
			return
		case <-ticker.C:
			w.Tick(ctx)
		}
	}
}

// Tick performs one pass. It is exported so tests can drive it deterministically.
func (w *InquiryWorker) Tick(ctx context.Context) {
	cutoff := w.svc.now().Add(-w.minAge)
	due, err := w.svc.store.ListAwaitingConfirmation(ctx, cutoff, w.batch)
	if err != nil {
		w.log.Error("inquiry list failed", "error", err)
		return
	}
	for _, p := range due {
		resolved, err := w.svc.Resolve(ctx, p.Reference)
		if err != nil {
			w.log.Warn("inquiry resolve failed",
				"payment_id", p.ID, "reference", p.Reference, "error", err)
			continue
		}
		if resolved.State != p.State {
			w.log.Info("inquiry resolved payment",
				"payment_id", resolved.ID, "from", p.State, "to", resolved.State)
		}
	}
}

// SettlementWorker polls withdrawals that are PENDING (accepted) or
// AWAITING_CONFIRMATION (indeterminate payout) and settles them. It is the
// scheduling behind Service.SettleWithdrawal (PRD F-4, withdrawal.settled).
type SettlementWorker struct {
	svc      *Service
	interval time.Duration
	minAge   time.Duration
	batch    int
	log      *slog.Logger
}

// NewSettlementWorker builds a settlement worker. Non-positive
// interval/minAge/batch fall back to safe defaults (30s, 30s, 100).
func NewSettlementWorker(svc *Service, interval, minAge time.Duration, batch int, log *slog.Logger) *SettlementWorker {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	if minAge <= 0 {
		minAge = 30 * time.Second
	}
	if batch <= 0 {
		batch = 100
	}
	if log == nil {
		log = slog.Default()
	}
	return &SettlementWorker{svc: svc, interval: interval, minAge: minAge, batch: batch, log: log}
}

// Run polls until ctx is cancelled.
func (w *SettlementWorker) Run(ctx context.Context) {
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			w.log.Info("settlement worker stopped")
			return
		case <-ticker.C:
			w.Tick(ctx)
		}
	}
}

// Tick performs one pass. It is exported so tests can drive it deterministically.
func (w *SettlementWorker) Tick(ctx context.Context) {
	cutoff := w.svc.now().Add(-w.minAge)
	due, err := w.svc.store.ListUnsettledWithdrawals(ctx, cutoff, w.batch)
	if err != nil {
		w.log.Error("settlement list failed", "error", err)
		return
	}
	for _, p := range due {
		resolved, err := w.svc.SettleWithdrawal(ctx, p.Reference)
		if err != nil {
			w.log.Warn("settlement resolve failed",
				"payment_id", p.ID, "reference", p.Reference, "error", err)
			continue
		}
		if resolved.State != p.State {
			w.log.Info("settlement resolved withdrawal",
				"payment_id", resolved.ID, "from", p.State, "to", resolved.State)
		}
	}
}
