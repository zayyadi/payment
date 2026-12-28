// Package triggers runs scheduled (cron) and event-based automation, ensuring a
// rule fires once even when multiple app instances are running.
package triggers

import (
	"context"
	"encoding/json"
	"time"
)

// Kind distinguishes scheduled from event-driven triggers.
type Kind string

const (
	KindCron  Kind = "cron"
	KindEvent Kind = "event"
)

// Trigger is a persisted automation rule.
type Trigger struct {
	ID      string          `json:"id"`
	Kind    Kind            `json:"kind"`
	Name    string          `json:"name"`
	UserID  string          `json:"user_id,omitempty"`
	Config  json.RawMessage `json:"config"`
	Enabled bool            `json:"enabled"`
}

// Action is executed when a scheduled trigger fires.
type Action interface {
	Execute(ctx context.Context, t Trigger) error
}

// Locker guarantees single execution across instances (using the unique
// (trigger_id, fired_at) row in trigger_runs).
type Locker interface {
	// Acquire returns true only if this instance won the slot.
	Acquire(ctx context.Context, triggerID string, slot time.Time) (bool, error)
}

// Store loads due scheduled trigger definitions.
type Store interface {
	Due(ctx context.Context, now time.Time) ([]Trigger, error)
}

// Runner evaluates scheduled triggers on an interval.
type Runner struct {
	store    Store
	locker   Locker
	action   Action
	interval time.Duration
	now      func() time.Time
}

// NewRunner builds a Runner (default interval 1 minute).
func NewRunner(store Store, locker Locker, action Action, interval time.Duration) *Runner {
	if interval <= 0 {
		interval = time.Minute
	}
	return &Runner{store: store, locker: locker, action: action, interval: interval, now: time.Now}
}

// Run evaluates due triggers until the context is cancelled.
func (r *Runner) Run(ctx context.Context) {
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.Tick(ctx)
		}
	}
}

// Tick performs a single evaluation pass. Exported for deterministic tests.
func (r *Runner) Tick(ctx context.Context) {
	now := r.now()
	due, err := r.store.Due(ctx, now)
	if err != nil {
		return
	}
	for _, t := range due {
		slot, ok := CronSlot(t, now)
		if !ok {
			continue
		}
		won, err := r.locker.Acquire(ctx, t.ID, slot)
		if err != nil || !won {
			continue
		}
		_ = r.action.Execute(ctx, t)
	}
}

// wat is Nigeria time (WAT = UTC+1); Nigeria has no DST.
var wat = time.FixedZone("WAT", 60*60)

type cronConfig struct {
	Hour   int `json:"hour"`
	Minute int `json:"minute"`
}

// CronSlot returns the scheduled time for the WAT day containing now. Only daily
// schedules are supported in v1 (config {"hour":8,"minute":0}).
func CronSlot(t Trigger, now time.Time) (time.Time, bool) {
	if t.Kind != KindCron {
		return time.Time{}, false
	}
	cfg := cronConfig{Hour: 8}
	_ = json.Unmarshal(t.Config, &cfg)
	n := now.In(wat)
	return time.Date(n.Year(), n.Month(), n.Day(), cfg.Hour, cfg.Minute, 0, 0, wat), true
}

// Due reports whether now is at or after today's slot for a cron trigger.
func Due(t Trigger, now time.Time) bool {
	slot, ok := CronSlot(t, now)
	return ok && !now.Before(slot)
}
