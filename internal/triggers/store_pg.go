package triggers

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"
)

// SQLStore is the PostgreSQL implementation of Store + Locker, plus the user-facing
// credit-alert helpers.
type SQLStore struct {
	db *sql.DB
}

// NewSQLStore wraps a database handle.
func NewSQLStore(db *sql.DB) *SQLStore { return &SQLStore{db: db} }

const triggerColumns = `id, kind, name, coalesce(user_id, ''), config, enabled`

// Due returns enabled cron triggers whose schedule for today has arrived.
func (s *SQLStore) Due(ctx context.Context, now time.Time) ([]Trigger, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+triggerColumns+` FROM triggers WHERE enabled = true AND kind = 'cron' ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("triggers: due: %w", err)
	}
	defer rows.Close()
	all, err := scanTriggers(rows)
	if err != nil {
		return nil, err
	}
	var due []Trigger
	for _, t := range all {
		if Due(t, now) {
			due = append(due, t)
		}
	}
	return due, nil
}

// Acquire claims the (trigger, slot) run by inserting into trigger_runs. The
// unique (trigger_id, fired_at) constraint makes this safe across instances.
func (s *SQLStore) Acquire(ctx context.Context, triggerID string, slot time.Time) (bool, error) {
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO trigger_runs (id, trigger_id, fired_at)
		VALUES ($1, $2, $3)
		ON CONFLICT (trigger_id, fired_at) DO NOTHING`,
		newID("trn"), triggerID, slot)
	if err != nil {
		return false, fmt.Errorf("triggers: acquire %s: %w", triggerID, err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// EnsureDailyStatement seeds the daily 08:00 WAT statement trigger if missing.
func (s *SQLStore) EnsureDailyStatement(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO triggers (id, kind, name, config, enabled)
		VALUES ('trg_daily_statement', 'cron', 'daily-statement', '{"hour":8,"minute":0}'::jsonb, true)
		ON CONFLICT (id) DO NOTHING`)
	if err != nil {
		return fmt.Errorf("triggers: seed daily statement: %w", err)
	}
	return nil
}

// EventTriggers returns enabled event triggers for a user.
func (s *SQLStore) EventTriggers(ctx context.Context, userID string) ([]Trigger, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+triggerColumns+` FROM triggers
		WHERE enabled = true AND kind = 'event' AND user_id = $1 ORDER BY id`, userID)
	if err != nil {
		return nil, fmt.Errorf("triggers: event triggers: %w", err)
	}
	defer rows.Close()
	return scanTriggers(rows)
}

// SetCreditAlert creates or updates the user's single "credit > X" rule.
func (s *SQLStore) SetCreditAlert(ctx context.Context, userID string, thresholdKobo int64) error {
	cfg, err := json.Marshal(map[string]any{"threshold_kobo": thresholdKobo})
	if err != nil {
		return fmt.Errorf("triggers: marshal credit alert: %w", err)
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO triggers (id, kind, name, user_id, config, enabled)
		VALUES ($1, 'event', 'credit-alert', $2, $3, true)
		ON CONFLICT (id) DO UPDATE SET config = EXCLUDED.config, enabled = true`,
		"trg_credit_"+userID, userID, string(cfg))
	if err != nil {
		return fmt.Errorf("triggers: set credit alert: %w", err)
	}
	return nil
}

// ListForUser returns the user's triggers.
func (s *SQLStore) ListForUser(ctx context.Context, userID string) ([]Trigger, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+triggerColumns+` FROM triggers WHERE user_id = $1 ORDER BY id`, userID)
	if err != nil {
		return nil, fmt.Errorf("triggers: list: %w", err)
	}
	defer rows.Close()
	return scanTriggers(rows)
}

func scanTriggers(rows *sql.Rows) ([]Trigger, error) {
	var out []Trigger
	for rows.Next() {
		var (
			t      Trigger
			kind   string
			config []byte
		)
		if err := rows.Scan(&t.ID, &kind, &t.Name, &t.UserID, &config, &t.Enabled); err != nil {
			return nil, fmt.Errorf("triggers: scan: %w", err)
		}
		t.Kind = Kind(kind)
		t.Config = config
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("triggers: iterate: %w", err)
	}
	return out, nil
}

func newID(prefix string) string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return prefix + "_unknown"
	}
	return prefix + "_" + hex.EncodeToString(b[:])
}
