package approvals

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"payments/internal/events"
	"payments/internal/identity"
	"payments/internal/platform/db"
)

// SQLStore persists challenges and PIN state (migration 0014).
type SQLStore struct {
	db *sql.DB
}

// NewSQLStore wraps a database handle.
func NewSQLStore(database *sql.DB) *SQLStore { return &SQLStore{db: database} }

const challengeColumns = `id, user_id, device_id, action, idempotency_key, request_hash, message, nonce,
	expires_at, consumed_at, created_at`

func scanChallenge(row *sql.Row) (*Challenge, error) {
	var (
		c        Challenge
		consumed sql.NullTime
	)
	err := row.Scan(&c.ID, &c.UserID, &c.DeviceID, &c.Action, &c.IdempotencyKey, &c.RequestHash, &c.Message, &c.Nonce,
		&c.ExpiresAt, &consumed, &c.CreatedAt)
	c.ConsumedAt = consumed.Time
	return &c, err
}

// createChallenge inserts c, or returns the challenge already stored for its
// (user, action, key). An unused one that expired, or belongs to a previous
// phone, is replaced by c when it approves the same request.
func (s *SQLStore) createChallenge(ctx context.Context, c *Challenge) (*Challenge, error) {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO approval_challenges (id, user_id, device_id, action, idempotency_key, request_hash, message, nonce, expires_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (user_id, action, idempotency_key) DO UPDATE
		SET id = EXCLUDED.id, device_id = EXCLUDED.device_id, message = EXCLUDED.message, nonce = EXCLUDED.nonce,
		    expires_at = EXCLUDED.expires_at, created_at = EXCLUDED.created_at
		WHERE approval_challenges.consumed_at IS NULL
		  AND approval_challenges.request_hash = EXCLUDED.request_hash
		  AND (approval_challenges.expires_at <= EXCLUDED.created_at OR approval_challenges.device_id <> EXCLUDED.device_id)`,
		c.ID, c.UserID, c.DeviceID, string(c.Action), c.IdempotencyKey, c.RequestHash, c.Message, c.Nonce, c.ExpiresAt, c.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("approvals: create challenge: %w", err)
	}
	got, err := scanChallenge(s.db.QueryRowContext(ctx, `SELECT `+challengeColumns+` FROM approval_challenges
		WHERE user_id = $1 AND action = $2 AND idempotency_key = $3`, c.UserID, string(c.Action), c.IdempotencyKey))
	if err != nil {
		return nil, fmt.Errorf("approvals: read challenge: %w", err)
	}
	return got, nil
}

func (s *SQLStore) challenge(ctx context.Context, id string) (*Challenge, error) {
	c, err := scanChallenge(s.db.QueryRowContext(ctx, `SELECT `+challengeColumns+` FROM approval_challenges WHERE id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrApprovalInvalid
	}
	if err != nil {
		return nil, fmt.Errorf("approvals: challenge: %w", err)
	}
	return c, nil
}

// credentials loads what the user's active device can approve with.
func (s *SQLStore) credentials(ctx context.Context, userID, deviceID string) (credentials, error) {
	var (
		c                                             credentials
		approval                                      sql.NullString
		keySet, activated, restricted, hold, lockedAt sql.NullTime
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT u.phone, u.pin_hash IS NOT NULL, u.pin_locked_at, u.security_hold_until,
		       d.public_key, d.approval_public_key, d.approval_key_set_at, d.activated_at, d.restricted_until
		FROM users u JOIN devices d ON d.user_id = u.id
		WHERE u.id = $1 AND d.id = $2 AND d.status = 'ACTIVE'`, userID, deviceID).
		Scan(&c.phone, &c.pinSet, &lockedAt, &hold, &c.deviceKey, &approval, &keySet, &activated, &restricted)
	if errors.Is(err, sql.ErrNoRows) {
		return c, fmt.Errorf("%w: device is not active", ErrApprovalInvalid)
	}
	if err != nil {
		return c, fmt.Errorf("approvals: credentials: %w", err)
	}
	c.approvalKey, c.pinLocked = approval.String, lockedAt.Valid
	c.keySetAt, c.activatedAt, c.restrictUntil, c.holdUntil = keySet.Time, activated.Time, restricted.Time, hold.Time
	return c, nil
}

func (s *SQLStore) hasActiveDevice(ctx context.Context, userID string) (bool, error) {
	var ok bool
	if err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM devices WHERE user_id = $1 AND status = 'ACTIVE')`, userID).Scan(&ok); err != nil {
		return false, fmt.Errorf("approvals: active device: %w", err)
	}
	return ok, nil
}

// consume marks a challenge used, exactly once.
func consume(ctx context.Context, q db.Querier, id string, at time.Time) error {
	res, err := q.ExecContext(ctx,
		`UPDATE approval_challenges SET consumed_at = $2 WHERE id = $1 AND consumed_at IS NULL`, id, at)
	if err != nil {
		return fmt.Errorf("approvals: consume: %w", err)
	}
	return oneRow(res, ErrApprovalUsed)
}

// lockAndSumCapped serialises the user's capped payments and returns what they
// already moved since the given time: PIN-approved payments, plus everything
// sent after a recent approval-key replacement.
//
// The lock is NO KEY UPDATE on purpose. A plain FOR UPDATE would conflict with
// the foreign-key lock another user's payment takes on this row when paying
// them, and two people paying each other could deadlock.
func lockAndSumCapped(ctx context.Context, q db.Querier, userID string, since, keySetAt time.Time) (int64, error) {
	var id string
	if err := q.QueryRowContext(ctx, `SELECT id FROM users WHERE id = $1 FOR NO KEY UPDATE`, userID).Scan(&id); err != nil {
		return 0, fmt.Errorf("approvals: lock user: %w", err)
	}
	keySet := sql.NullTime{Time: keySetAt, Valid: !keySetAt.IsZero()}
	var total int64
	err := q.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(amount), 0)::bigint FROM payments
		WHERE user_id = $1 AND kind IN ('TRANSFER', 'WITHDRAWAL')
		  AND state NOT IN ('FAILED', 'REVERSED')
		  AND created_at >= $2
		  AND (approval_method = 'PIN' OR created_at >= $3::timestamptz)`, userID, since, keySet).Scan(&total)
	if err != nil {
		return 0, fmt.Errorf("approvals: capped usage: %w", err)
	}
	return total, nil
}

func (s *SQLStore) deleteStale(ctx context.Context, cutoff time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM approval_challenges WHERE consumed_at IS NULL AND expires_at < $1`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("approvals: delete stale: %w", err)
	}
	return res.RowsAffected()
}

// --- PIN state -----------------------------------------------------------------

func (s *SQLStore) setFirstPIN(ctx context.Context, userID, hash string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE users SET pin_hash = $2, updated_at = now() WHERE id = $1 AND pin_hash IS NULL`, userID, hash)
	if err != nil {
		return fmt.Errorf("approvals: set pin: %w", err)
	}
	return oneRow(res, ErrPINAlreadySet)
}

// tryPIN counts an attempt, runs verify on the PIN hash and records the outcome
// in one transaction. The row lock taken by the count is held until the outcome
// is stored, so a user's parallel attempts take turns: wrong ones cannot share a
// low count, and correct ones cannot add up to a lockout.
//
// Each waiting attempt holds a database connection, so callers must rate-limit
// attempts per user.
func (s *SQLStore) tryPIN(ctx context.Context, userID, deviceID string, at time.Time, verify func(hash string) error) error {
	// A wrong PIN must be committed, so it is reported through outcome: returning
	// it from the transaction would roll the count back.
	var outcome error
	err := db.SQLDB{Pool: s.db}.WithinTx(ctx, func(ctx context.Context, q db.Querier) error {
		var (
			attempt int
			hash    string
		)
		err := q.QueryRowContext(ctx, `
			UPDATE users SET pin_failed_attempts = pin_failed_attempts + 1
			WHERE id = $1 AND pin_hash IS NOT NULL AND pin_locked_at IS NULL
			RETURNING pin_failed_attempts, pin_hash`, userID).Scan(&attempt, &hash)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrPINLocked
		}
		if err != nil {
			return fmt.Errorf("approvals: count pin attempt: %w", err)
		}
		switch err := verify(hash); {
		case err == nil:
			if _, err := q.ExecContext(ctx, `UPDATE users SET pin_failed_attempts = 0 WHERE id = $1`, userID); err != nil {
				return fmt.Errorf("approvals: reset pin attempts: %w", err)
			}
			return nil
		case !errors.Is(err, identity.ErrPasswordMismatch):
			return fmt.Errorf("approvals: verify pin: %w", err)
		}
		if attempt < MaxPINAttempts {
			outcome = WrongPINError{AttemptsLeft: MaxPINAttempts - attempt}
			return nil
		}
		outcome = ErrPINLocked
		if _, err := q.ExecContext(ctx, `UPDATE users SET pin_locked_at = $2 WHERE id = $1`, userID, at); err != nil {
			return fmt.Errorf("approvals: lock pin: %w", err)
		}
		return recordSecurityEvent(ctx, q, events.TopicSecurityPINLocked, userID, deviceID, at)
	})
	if err != nil {
		return err
	}
	return outcome
}

func (s *SQLStore) changePIN(ctx context.Context, auth *Authorization, deviceID, hash string, at time.Time) error {
	return db.SQLDB{Pool: s.db}.WithinTx(ctx, func(ctx context.Context, q db.Querier) error {
		if err := auth.Consume(ctx, q); err != nil {
			return err
		}
		res, err := q.ExecContext(ctx, `UPDATE users SET pin_hash = $2, pin_failed_attempts = 0, updated_at = $3
			WHERE id = $1 AND pin_locked_at IS NULL`, auth.userID, hash, at)
		if err != nil {
			return fmt.Errorf("approvals: change pin: %w", err)
		}
		if err := oneRow(res, ErrPINLocked); err != nil {
			return err
		}
		return recordSecurityEvent(ctx, q, events.TopicSecurityPINChanged, auth.userID, deviceID, at)
	})
}

func (s *SQLStore) replaceApprovalKey(ctx context.Context, auth *Authorization, deviceID, publicKey string, at time.Time) error {
	return db.SQLDB{Pool: s.db}.WithinTx(ctx, func(ctx context.Context, q db.Querier) error {
		if err := auth.Consume(ctx, q); err != nil {
			return err
		}
		res, err := q.ExecContext(ctx, `UPDATE devices SET approval_public_key = $3, approval_key_set_at = $4
			WHERE id = $1 AND user_id = $2 AND status = 'ACTIVE'`, deviceID, auth.userID, publicKey, at)
		if err != nil {
			return fmt.Errorf("approvals: replace approval key: %w", err)
		}
		if err := oneRow(res, ErrApprovalInvalid); err != nil {
			return err
		}
		return recordSecurityEvent(ctx, q, events.TopicSecurityApprovalKeyReplaced, auth.userID, deviceID, at)
	})
}

func recordSecurityEvent(ctx context.Context, q db.Querier, topic, userID, deviceID string, at time.Time) error {
	payload, err := json.Marshal(map[string]string{"user_id": userID, "device_id": deviceID})
	if err != nil {
		return fmt.Errorf("approvals: marshal %s: %w", topic, err)
	}
	return events.RecordWith(ctx, q, events.Event{Topic: topic, AggregateType: "user", AggregateID: userID, Payload: payload, CreatedAt: at})
}

// oneRow returns otherwise unless exactly one row changed.
func oneRow(res sql.Result, otherwise error) error {
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("approvals: rows affected: %w", err)
	}
	if n != 1 {
		return otherwise
	}
	return nil
}
