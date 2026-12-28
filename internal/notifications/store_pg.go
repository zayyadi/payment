package notifications

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
)

// SQLStore is the PostgreSQL implementation of Store. It reads
// notification_preferences and uses the notifications table for dedupe/audit.
type SQLStore struct {
	db *sql.DB
}

// NewSQLStore wraps a database handle.
func NewSQLStore(db *sql.DB) *SQLStore { return &SQLStore{db: db} }

// Preferences loads the user's preferences; missing rows default to both
// channels enabled and no quiet hours.
func (s *SQLStore) Preferences(ctx context.Context, userID string) (Preferences, error) {
	var (
		p         Preferences
		quietFrom sql.NullInt64
		quietTo   sql.NullInt64
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT email, sms, quiet_from, quiet_to FROM notification_preferences WHERE user_id = $1`, userID).
		Scan(&p.Email, &p.SMS, &quietFrom, &quietTo)
	if errors.Is(err, sql.ErrNoRows) {
		return Preferences{Email: true, SMS: true}, nil
	}
	if err != nil {
		return Preferences{}, fmt.Errorf("notifications: preferences %s: %w", userID, err)
	}
	p.QuietFrom = int(quietFrom.Int64)
	p.QuietTo = int(quietTo.Int64)
	return p, nil
}

// Seen reports whether a dedupe key was already delivered.
func (s *SQLStore) Seen(ctx context.Context, dedupeKey string) (bool, error) {
	var exists bool
	err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM notifications WHERE dedupe_key = $1)`, dedupeKey).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("notifications: seen %s: %w", dedupeKey, err)
	}
	return exists, nil
}

// MarkSeen records a delivered message (dedupe key is unique).
func (s *SQLStore) MarkSeen(ctx context.Context, m Message) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO notifications (id, user_id, channel, template, dedupe_key, status, sent_at)
		VALUES ($1, $2, $3, $4, $5, 'SENT', now())
		ON CONFLICT (dedupe_key) DO NOTHING`,
		newID(), m.UserID, string(m.Channel), m.Template, m.DedupeKey,
	)
	if err != nil {
		return fmt.Errorf("notifications: mark seen %s: %w", m.DedupeKey, err)
	}
	return nil
}

// SMsLastHour counts SMS sent to the user in the last hour.
func (s *SQLStore) SMsLastHour(ctx context.Context, userID string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `
		SELECT count(*) FROM notifications
		WHERE user_id = $1 AND channel = 'sms' AND status = 'SENT'
		  AND sent_at > now() - interval '1 hour'`, userID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("notifications: sms count %s: %w", userID, err)
	}
	return n, nil
}

func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("ntf_%d", 0)
	}
	return "ntf_" + hex.EncodeToString(b[:])
}
