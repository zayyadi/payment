package events

import (
	"context"
	"errors"
	"log/slog"
	"time"
)

// Poller drains the outbox and hands events to a Handler. It runs until the
// context is cancelled.
type Poller struct {
	outbox    Outbox
	handler   Handler
	interval  time.Duration
	batch     int
	log       *slog.Logger
	lastStats time.Time
}

// NewPoller builds a Poller. interval and batch fall back to safe defaults.
func NewPoller(outbox Outbox, handler Handler, interval time.Duration, batch int, log *slog.Logger) *Poller {
	if interval <= 0 {
		interval = time.Second
	}
	if batch <= 0 {
		batch = 100
	}
	if log == nil {
		log = slog.Default()
	}
	return &Poller{
		outbox:   outbox,
		handler:  handler,
		interval: interval,
		batch:    batch,
		log:      log,
	}
}

// Run polls on a ticker until ctx is cancelled.
func (p *Poller) Run(ctx context.Context) {
	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			p.log.Info("outbox poller stopped")
			return
		case <-ticker.C:
			p.Drain(ctx)
		}
	}
}

// Drain processes one batch of pending events. It is exported so tests and
// one-shot jobs can drive delivery deterministically.
func (p *Poller) Drain(ctx context.Context) {
	claimed, err := p.outbox.Claim(ctx, p.batch)
	if errors.Is(err, ErrNoEvents) {
		return
	}
	if err != nil {
		p.log.Error("outbox claim failed", "error", err)
		return
	}

	for _, e := range claimed {
		if err := p.handler.Handle(ctx, e); err != nil {
			p.log.Error("event handler failed",
				"event_id", e.ID, "topic", e.Topic, "error", err)
			if markErr := p.outbox.MarkFailed(ctx, e.ID, err); markErr != nil {
				p.log.Error("outbox mark failed error", "event_id", e.ID, "error", markErr)
			}
			continue
		}
		if err := p.outbox.MarkDelivered(ctx, e.ID); err != nil {
			p.log.Error("outbox mark delivered failed", "event_id", e.ID, "error", err)
		}
	}

	p.logStats(ctx)
}

// logStats emits an outbox health heartbeat at most once every 30s (AGENTS.md
// §10: background workers log a heartbeat with queue depth).
func (p *Poller) logStats(ctx context.Context) {
	if sr, ok := p.outbox.(StatsReader); ok && (p.lastStats.IsZero() || time.Since(p.lastStats) >= 30*time.Second) {
		if st, err := sr.Stats(ctx); err == nil {
			p.log.Info("outbox stats",
				"pending", st.Pending,
				"oldest_pending", st.OldestPending.String(),
				"dead_lettered", st.DeadLettered,
				"total_attempts", st.TotalAttempts)
			p.lastStats = time.Now()
		}
	}
}
