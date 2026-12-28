package otp

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// SQLStore is the PostgreSQL Store (table otp_challenges, migration 0011).
type SQLStore struct{ db *sql.DB }

// NewSQLStore wraps a database handle.
func NewSQLStore(db *sql.DB) *SQLStore { return &SQLStore{db: db} }

const challengeColumns = `id, purpose, user_id, enrollment_id, phone, code_hmac,
	attempts, expires_at, consumed_at, created_at`

// Create inserts a challenge.
func (s *SQLStore) Create(ctx context.Context, c *Challenge) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO otp_challenges (`+challengeColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		c.ID, string(c.Purpose), nullString(c.UserID), nullString(c.EnrollmentID), c.Phone,
		c.CodeHMAC, c.Attempts, c.ExpiresAt, nullTime(c.ConsumedAt), c.CreatedAt)
	if err != nil {
		return fmt.Errorf("otp: insert %s: %w", c.ID, err)
	}
	return nil
}

// Get loads a challenge by id.
func (s *SQLStore) Get(ctx context.Context, id string) (*Challenge, error) {
	var (
		c                    Challenge
		purpose              string
		userID, enrollmentID sql.NullString
		consumedAt           sql.NullTime
	)
	err := s.db.QueryRowContext(ctx, `SELECT `+challengeColumns+` FROM otp_challenges WHERE id = $1`, id).
		Scan(&c.ID, &purpose, &userID, &enrollmentID, &c.Phone, &c.CodeHMAC,
			&c.Attempts, &c.ExpiresAt, &consumedAt, &c.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("otp: get %s: %w", id, err)
	}
	c.Purpose = Purpose(purpose)
	c.UserID = userID.String
	c.EnrollmentID = enrollmentID.String
	if consumedAt.Valid {
		c.ConsumedAt = consumedAt.Time.UTC()
	}
	c.ExpiresAt = c.ExpiresAt.UTC()
	c.CreatedAt = c.CreatedAt.UTC()
	return &c, nil
}

// IncrementAttempt adds one attempt in a single statement, so concurrent
// verifications are serialised by the row lock and can never exceed max.
func (s *SQLStore) IncrementAttempt(ctx context.Context, id string, max int) (int, bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `
		UPDATE otp_challenges SET attempts = attempts + 1
		WHERE id = $1 AND consumed_at IS NULL AND attempts < $2
		RETURNING attempts`, id, max).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("otp: increment %s: %w", id, err)
	}
	return n, true, nil
}

// Consume marks the challenge used exactly once.
func (s *SQLStore) Consume(ctx context.Context, id string, at time.Time) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE otp_challenges SET consumed_at = $2 WHERE id = $1 AND consumed_at IS NULL`, id, at)
	if err != nil {
		return false, fmt.Errorf("otp: consume %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("otp: consume %s: rows affected: %w", id, err)
	}
	return n == 1, nil
}

// CountSentSince counts challenges for phone created at or after since
// (otp_challenges_phone_idx).
func (s *SQLStore) CountSentSince(ctx context.Context, phone string, since time.Time) (int, error) {
	var n int
	if err := s.db.QueryRowContext(ctx,
		`SELECT count(*) FROM otp_challenges WHERE phone = $1 AND created_at >= $2`, phone, since).Scan(&n); err != nil {
		return 0, fmt.Errorf("otp: count for phone: %w", err)
	}
	return n, nil
}

// CountAllSince counts all challenges created at or after since
// (otp_challenges_created_idx).
func (s *SQLStore) CountAllSince(ctx context.Context, since time.Time) (int, error) {
	var n int
	if err := s.db.QueryRowContext(ctx,
		`SELECT count(*) FROM otp_challenges WHERE created_at >= $1`, since).Scan(&n); err != nil {
		return 0, fmt.Errorf("otp: count all: %w", err)
	}
	return n, nil
}

// DeleteExpired removes challenges that expired before cutoff (retention: 24h
// after expiry; otp_challenges_expires_idx).
func (s *SQLStore) DeleteExpired(ctx context.Context, cutoff time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM otp_challenges WHERE expires_at < $1`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("otp: delete expired: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("otp: delete expired: rows affected: %w", err)
	}
	return n, nil
}

func nullString(s string) sql.NullString {
	return sql.NullString{String: s, Valid: s != ""}
}

func nullTime(t time.Time) sql.NullTime {
	return sql.NullTime{Time: t, Valid: !t.IsZero()}
}
