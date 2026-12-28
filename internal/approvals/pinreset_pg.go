package approvals

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"payments/internal/events"
	"payments/internal/identity"
	"payments/internal/platform/db"
)

// PIN resets (migration 0016). Transactions that write both tables lock the
// users row first, so they cannot deadlock with each other. The lock is NO KEY
// UPDATE for the reason given on lockAndSumCapped.

const pinResetColumns = `id, user_id, device_id, otp_id, otp_done_at, liveness_done_at, liveness_failures,
	expires_at, completed_at, cancelled_at, created_at`

func scanPINReset(row interface{ Scan(dest ...any) error }) (*PINReset, error) {
	var (
		r                                      PINReset
		otpDone, livenessDone, done, cancelled sql.NullTime
	)
	if err := row.Scan(&r.ID, &r.UserID, &r.DeviceID, &r.OTPID, &otpDone, &livenessDone, &r.LivenessFailures,
		&r.ExpiresAt, &done, &cancelled, &r.CreatedAt); err != nil {
		return nil, err
	}
	r.OTPDoneAt, r.LivenessDoneAt, r.CompletedAt, r.CancelledAt = otpDone.Time, livenessDone.Time, done.Time, cancelled.Time
	return &r, nil
}

func (s *SQLStore) passwordHash(ctx context.Context, userID string) (hash string, err error) {
	if err := s.db.QueryRowContext(ctx, `SELECT password_hash FROM users WHERE id = $1`, userID).Scan(&hash); err != nil {
		return "", fmt.Errorf("approvals: password hash: %w", err)
	}
	return hash, nil
}

func (s *SQLStore) pinReset(ctx context.Context, id string) (*PINReset, error) {
	r, err := scanPINReset(s.db.QueryRowContext(ctx, `SELECT `+pinResetColumns+` FROM pin_resets WHERE id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrPINResetInvalid
	}
	if err != nil {
		return nil, fmt.Errorf("approvals: pin reset: %w", err)
	}
	return r, nil
}

// createPINReset cancels the user's open reset and stores r, which inherits the
// liveness failures of the last day's unfinished resets.
func (s *SQLStore) createPINReset(ctx context.Context, r *PINReset) (*PINReset, error) {
	var out *PINReset
	err := db.SQLDB{Pool: s.db}.WithinTx(ctx, func(ctx context.Context, q db.Querier) error {
		var id string
		if err := q.QueryRowContext(ctx, `SELECT id FROM users WHERE id = $1 FOR NO KEY UPDATE`, r.UserID).Scan(&id); err != nil {
			return fmt.Errorf("approvals: lock user: %w", err)
		}
		if _, err := q.ExecContext(ctx, `UPDATE pin_resets SET cancelled_at = $2
			WHERE user_id = $1 AND completed_at IS NULL AND cancelled_at IS NULL`, r.UserID, r.CreatedAt); err != nil {
			return fmt.Errorf("approvals: cancel open pin reset: %w", err)
		}
		var err error
		out, err = scanPINReset(q.QueryRowContext(ctx, `
			INSERT INTO pin_resets (id, user_id, device_id, otp_id, expires_at, created_at, liveness_failures)
			SELECT $1, $2, $3, $4, $5, $6, COALESCE(max(liveness_failures), 0) FROM pin_resets
			WHERE user_id = $2 AND completed_at IS NULL AND created_at > $7
			RETURNING `+pinResetColumns,
			r.ID, r.UserID, r.DeviceID, r.OTPID, r.ExpiresAt, r.CreatedAt, r.CreatedAt.Add(-identity.LivenessFailureHold)))
		if err != nil {
			return fmt.Errorf("approvals: create pin reset: %w", err)
		}
		return nil
	})
	return out, err
}

func (s *SQLStore) markPINResetOTP(ctx context.Context, id string, at time.Time) (*PINReset, error) {
	r, err := scanPINReset(s.db.QueryRowContext(ctx, `UPDATE pin_resets SET otp_done_at = $2
		WHERE id = $1 AND completed_at IS NULL AND cancelled_at IS NULL RETURNING `+pinResetColumns, id, at))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrPINResetInvalid
	}
	if err != nil {
		return nil, fmt.Errorf("approvals: mark pin reset code: %w", err)
	}
	return r, nil
}

func (s *SQLStore) recordPINResetLiveness(ctx context.Context, id string, passed bool, at, holdUntil time.Time) error {
	return db.SQLDB{Pool: s.db}.WithinTx(ctx, func(ctx context.Context, q db.Querier) error {
		var userID string
		err := q.QueryRowContext(ctx, `SELECT u.id FROM users u JOIN pin_resets p ON p.user_id = u.id
			WHERE p.id = $1 FOR NO KEY UPDATE OF u`, id).Scan(&userID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrPINResetInvalid
		}
		if err != nil {
			return fmt.Errorf("approvals: lock user: %w", err)
		}
		var failures int
		err = q.QueryRowContext(ctx, `
			UPDATE pin_resets SET
				liveness_done_at  = CASE WHEN $2 THEN $3::timestamptz END,
				liveness_failures = liveness_failures + CASE WHEN $2 THEN 0 ELSE 1 END,
				cancelled_at      = CASE WHEN NOT $2 AND liveness_failures + 1 >= $4 THEN $3::timestamptz END
			WHERE id = $1 AND otp_done_at IS NOT NULL AND liveness_done_at IS NULL
			  AND completed_at IS NULL AND cancelled_at IS NULL AND expires_at > $3
			RETURNING liveness_failures`, id, passed, at, identity.MaxLivenessFailures).Scan(&failures)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrPINResetInvalid
		}
		if err != nil {
			return fmt.Errorf("approvals: record liveness: %w", err)
		}
		if passed || failures < identity.MaxLivenessFailures {
			return nil
		}
		if _, err := q.ExecContext(ctx, `UPDATE users SET security_hold_until = GREATEST(COALESCE(security_hold_until, $2), $2)
			WHERE id = $1`, userID, holdUntil); err != nil {
			return fmt.Errorf("approvals: hold user: %w", err)
		}
		return nil
	})
}

func (s *SQLStore) pinResetsAwaitingLiveness(ctx context.Context, now time.Time, limit int) ([]*PINReset, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+pinResetColumns+` FROM pin_resets
		WHERE completed_at IS NULL AND cancelled_at IS NULL AND expires_at > $1
		  AND otp_done_at IS NOT NULL AND liveness_done_at IS NULL
		ORDER BY created_at LIMIT $2`, now, limit)
	if err != nil {
		return nil, fmt.Errorf("approvals: open pin resets: %w", err)
	}
	defer rows.Close()
	var out []*PINReset
	for rows.Next() {
		r, err := scanPINReset(rows)
		if err != nil {
			return nil, fmt.Errorf("approvals: scan pin reset: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("approvals: iterate pin resets: %w", err)
	}
	return out, nil
}

// completePINReset swaps the PIN and uses the reset up, re-checking the device,
// the holds and every step inside the transaction.
func (s *SQLStore) completePINReset(ctx context.Context, r *PINReset, hash string, at time.Time) error {
	return db.SQLDB{Pool: s.db}.WithinTx(ctx, func(ctx context.Context, q db.Querier) error {
		res, err := q.ExecContext(ctx, `
			UPDATE users u SET pin_hash = $3, pin_failed_attempts = 0, pin_locked_at = NULL, updated_at = $4
			FROM devices d
			WHERE u.id = $1 AND d.id = $2 AND d.user_id = u.id AND d.status = 'ACTIVE'
			  AND (d.restricted_until IS NULL OR d.restricted_until <= $4)
			  AND (u.security_hold_until IS NULL OR u.security_hold_until <= $4)`, r.UserID, r.DeviceID, hash, at)
		if err != nil {
			return fmt.Errorf("approvals: reset pin: %w", err)
		}
		if err := oneRow(res, ErrSecurityHold); err != nil {
			return err
		}
		res, err = q.ExecContext(ctx, `UPDATE pin_resets SET completed_at = $2
			WHERE id = $1 AND otp_done_at IS NOT NULL AND liveness_done_at IS NOT NULL
			  AND completed_at IS NULL AND cancelled_at IS NULL AND expires_at > $2`, r.ID, at)
		if err != nil {
			return fmt.Errorf("approvals: complete pin reset: %w", err)
		}
		if err := oneRow(res, ErrPINResetInvalid); err != nil {
			return err // rolls the PIN back
		}
		return recordSecurityEvent(ctx, q, events.TopicSecurityPINReset, r.UserID, r.DeviceID, at)
	})
}
