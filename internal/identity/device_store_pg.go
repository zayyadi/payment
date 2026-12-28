package identity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"payments/internal/events"
)

// This file implements DeviceStore on *SQLStore (ADR 0015; migrations 0011,
// 0013). Every multi-row change runs in one transaction.

// inTx runs fn in a transaction, committing on success.
func (s *SQLStore) inTx(ctx context.Context, what string, fn func(tx *sql.Tx) error) (err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("identity: begin %s: %w", what, err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	if err = fn(tx); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("identity: commit %s: %w", what, err)
	}
	return nil
}

// CreateNonce stores a nonce hash.
func (s *SQLStore) CreateNonce(ctx context.Context, hash string, expiresAt time.Time) error {
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO auth_nonces (nonce_hash, expires_at) VALUES ($1, $2)`, hash, expiresAt); err != nil {
		return fmt.Errorf("identity: create nonce: %w", err)
	}
	return nil
}

// ConsumeNonce marks an unexpired, unused nonce used, exactly once.
func (s *SQLStore) ConsumeNonce(ctx context.Context, hash string, at time.Time) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE auth_nonces SET consumed_at = $2
		WHERE nonce_hash = $1 AND consumed_at IS NULL AND expires_at > $2`, hash, at)
	if err != nil {
		return false, fmt.Errorf("identity: consume nonce: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("identity: consume nonce: %w", err)
	}
	return n == 1, nil
}

// DeleteExpiredNonces removes nonces that expired before cutoff.
func (s *SQLStore) DeleteExpiredNonces(ctx context.Context, cutoff time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM auth_nonces WHERE expires_at < $1`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("identity: delete nonces: %w", err)
	}
	return res.RowsAffected()
}

// DeviceByID returns a device in any state.
func (s *SQLStore) DeviceByID(ctx context.Context, id string) (*Device, error) {
	var (
		d                              Device
		approval                       sql.NullString
		restricted, activated, revoked sql.NullTime
	)
	err := s.db.QueryRowContext(ctx, `SELECT `+deviceColumns+` FROM devices WHERE id = $1`, id).
		Scan(&d.ID, &d.UserID, &d.PublicKey, &approval, &d.Platform, &d.Model, &d.Status,
			&d.Attestation, &restricted, &d.CreatedAt, &activated, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: device %s", ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("identity: device %s: %w", id, err)
	}
	d.ApprovalPublicKey = approval.String
	d.RestrictedUntil = restricted.Time
	d.ActivatedAt = activated.Time
	d.RevokedAt = revoked.Time
	return &d, nil
}

// CreateDeviceSession stores a new access session and refresh token.
func (s *SQLStore) CreateDeviceSession(ctx context.Context, sess *Session, r *RefreshToken) error {
	return s.inTx(ctx, "device session", func(tx *sql.Tx) error {
		if err := insertSession(ctx, tx, sess); err != nil {
			return err
		}
		return insertRefreshToken(ctx, tx, r)
	})
}

// RefreshByHash returns a refresh token and its family's start time.
func (s *SQLStore) RefreshByHash(ctx context.Context, hash string) (*RefreshToken, time.Time, error) {
	var (
		r             RefreshToken
		used, revoked sql.NullTime
		successor     sql.NullString
		familyStart   time.Time
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT r.id, r.family_id, r.user_id, r.device_id, r.token_hash, r.created_at, r.expires_at,
		       r.used_at, r.successor_id, r.revoked_at,
		       (SELECT min(f.created_at) FROM refresh_tokens f WHERE f.family_id = r.family_id)
		FROM refresh_tokens r WHERE r.token_hash = $1`, hash).
		Scan(&r.ID, &r.FamilyID, &r.UserID, &r.DeviceID, &r.TokenHash, &r.CreatedAt, &r.ExpiresAt,
			&used, &successor, &revoked, &familyStart)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, time.Time{}, fmt.Errorf("%w: refresh token", ErrNotFound)
	}
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("identity: refresh token: %w", err)
	}
	r.UsedAt, r.RevokedAt, r.SuccessorID = used.Time, revoked.Time, successor.String
	return &r, familyStart, nil
}

// RotateRefresh marks old used and stores the successor, atomically.
func (s *SQLStore) RotateRefresh(ctx context.Context, old *RefreshToken, sess *Session, r *RefreshToken, at time.Time) (bool, error) {
	rotated := false
	err := s.inTx(ctx, "rotate refresh", func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE refresh_tokens SET used_at = $2, successor_id = $3
			WHERE id = $1 AND used_at IS NULL AND revoked_at IS NULL`, old.ID, at, r.ID)
		if err != nil {
			return fmt.Errorf("identity: rotate refresh: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return err // lost the race: commit nothing
		}
		rotated = true
		if err := insertSession(ctx, tx, sess); err != nil {
			return err
		}
		return insertRefreshToken(ctx, tx, r)
	})
	return rotated, err
}

// ReplaceSuccessor revokes old's unused successor and installs a new one.
func (s *SQLStore) ReplaceSuccessor(ctx context.Context, old *RefreshToken, sess *Session, r *RefreshToken, at time.Time) (bool, error) {
	replaced := false
	err := s.inTx(ctx, "replace successor", func(tx *sql.Tx) error {
		// Lock the old token's row so concurrent retries take turns, each seeing
		// the successor the previous one installed.
		var successor sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT successor_id FROM refresh_tokens
			WHERE id = $1 AND revoked_at IS NULL FOR UPDATE`, old.ID).Scan(&successor); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return fmt.Errorf("identity: lock refresh token: %w", err)
		}
		res, err := tx.ExecContext(ctx, `UPDATE refresh_tokens SET revoked_at = $2
			WHERE id = $1 AND used_at IS NULL AND revoked_at IS NULL`, successor.String, at)
		if err != nil {
			return fmt.Errorf("identity: revoke successor: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE refresh_tokens SET successor_id = $2 WHERE id = $1`, old.ID, r.ID); err != nil {
			return fmt.Errorf("identity: relink successor: %w", err)
		}
		replaced = true
		if err := insertSession(ctx, tx, sess); err != nil {
			return err
		}
		return insertRefreshToken(ctx, tx, r)
	})
	return replaced, err
}

func revokeFamilyTx(ctx context.Context, tx *sql.Tx, where string, arg any, at time.Time) error {
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET revoked_at = $2 WHERE `+where+` AND revoked_at IS NULL`, arg, at); err != nil {
		return fmt.Errorf("identity: revoke sessions: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE refresh_tokens SET revoked_at = $2 WHERE `+where+` AND revoked_at IS NULL`, arg, at); err != nil {
		return fmt.Errorf("identity: revoke refresh tokens: %w", err)
	}
	return nil
}

// RevokeFamily revokes a family and optionally records an event.
func (s *SQLStore) RevokeFamily(ctx context.Context, familyID string, at time.Time, ev *events.Event) error {
	return s.inTx(ctx, "revoke family", func(tx *sql.Tx) error {
		if err := revokeFamilyTx(ctx, tx, "family_id = $1", familyID, at); err != nil {
			return err
		}
		if ev != nil {
			return events.RecordWith(ctx, tx, *ev)
		}
		return nil
	})
}

// RevokeAllForUser revokes all of a user's sessions and refresh tokens.
func (s *SQLStore) RevokeAllForUser(ctx context.Context, userID string, at time.Time) error {
	return s.inTx(ctx, "revoke all", func(tx *sql.Tx) error {
		return revokeFamilyTx(ctx, tx, "user_id = $1", userID, at)
	})
}

const enrollmentColumns = `id, user_id, device_id, otp_id, otp_done_at, liveness_required,
	liveness_done_at, liveness_failures, expires_at, completed_at, cancelled_at, created_at`

func scanEnrollment(row rowScanner) (*Enrollment, error) {
	var (
		e                                      Enrollment
		otpDone, livenessDone, done, cancelled sql.NullTime
	)
	if err := row.Scan(&e.ID, &e.UserID, &e.DeviceID, &e.OTPID, &otpDone, &e.LivenessRequired,
		&livenessDone, &e.LivenessFailures, &e.ExpiresAt, &done, &cancelled, &e.CreatedAt); err != nil {
		return nil, err
	}
	e.OTPDoneAt, e.LivenessDoneAt, e.CompletedAt, e.CancelledAt = otpDone.Time, livenessDone.Time, done.Time, cancelled.Time
	return &e, nil
}

// CreateEnrollment stores a PENDING device and its enrollment.
func (s *SQLStore) CreateEnrollment(ctx context.Context, d *Device, e *Enrollment) error {
	return s.inTx(ctx, "create enrollment", func(tx *sql.Tx) error {
		if err := insertDevice(ctx, tx, d); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO device_enrollments
			(id, user_id, device_id, otp_id, liveness_required, expires_at, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			e.ID, e.UserID, e.DeviceID, e.OTPID, e.LivenessRequired, e.ExpiresAt, e.CreatedAt)
		if err != nil {
			return fmt.Errorf("identity: insert enrollment: %w", err)
		}
		return nil
	})
}

// EnrollmentByID returns an enrollment.
func (s *SQLStore) EnrollmentByID(ctx context.Context, id string) (*Enrollment, error) {
	e, err := scanEnrollment(s.db.QueryRowContext(ctx, `SELECT `+enrollmentColumns+` FROM device_enrollments WHERE id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: enrollment %s", ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("identity: enrollment %s: %w", id, err)
	}
	return e, nil
}

// MarkEnrollmentOTP records that the SMS code was verified.
func (s *SQLStore) MarkEnrollmentOTP(ctx context.Context, id string, at time.Time) error {
	if _, err := s.db.ExecContext(ctx,
		`UPDATE device_enrollments SET otp_done_at = $2 WHERE id = $1 AND otp_done_at IS NULL`, id, at); err != nil {
		return fmt.Errorf("identity: mark enrollment otp: %w", err)
	}
	return nil
}

// RecordLiveness stores a liveness decision; the max-th failure cancels the
// enrollment and holds the account.
func (s *SQLStore) RecordLiveness(ctx context.Context, id string, passed bool, at time.Time, maxFailures int, holdUntil time.Time) (*Enrollment, error) {
	var out *Enrollment
	err := s.inTx(ctx, "record liveness", func(tx *sql.Tx) error {
		var q string
		if passed {
			q = `UPDATE device_enrollments SET liveness_done_at = $2 WHERE id = $1 AND liveness_done_at IS NULL RETURNING ` + enrollmentColumns
		} else {
			q = `UPDATE device_enrollments SET liveness_failures = liveness_failures + 1 WHERE id = $1 AND liveness_done_at IS NULL RETURNING ` + enrollmentColumns
		}
		args := []any{id}
		if passed {
			args = append(args, at)
		}
		e, err := scanEnrollment(tx.QueryRowContext(ctx, q, args...))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrEnrollmentInvalid
		}
		if err != nil {
			return fmt.Errorf("identity: record liveness: %w", err)
		}
		if !passed && e.LivenessFailures >= maxFailures {
			if _, err := tx.ExecContext(ctx, `UPDATE device_enrollments SET cancelled_at = $2 WHERE id = $1`, id, at); err != nil {
				return fmt.Errorf("identity: cancel enrollment: %w", err)
			}
			if _, err := tx.ExecContext(ctx, `UPDATE devices SET status = 'REVOKED', revoked_at = $2 WHERE id = $1 AND status = 'PENDING'`, e.DeviceID, at); err != nil {
				return fmt.Errorf("identity: revoke pending device: %w", err)
			}
			if _, err := tx.ExecContext(ctx, `UPDATE users SET security_hold_until = GREATEST(COALESCE(security_hold_until, $2), $2) WHERE id = $1`, e.UserID, holdUntil); err != nil {
				return fmt.Errorf("identity: hold user: %w", err)
			}
			e.CancelledAt = at
		}
		out = e
		return nil
	})
	return out, err
}

// CompleteEnrollment swaps the active device and issues the new pair.
func (s *SQLStore) CompleteEnrollment(ctx context.Context, e *Enrollment, restrictedUntil time.Time, sess *Session, r *RefreshToken, ev events.Event, at time.Time) error {
	return s.inTx(ctx, "complete enrollment", func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE device_enrollments SET completed_at = $2
			WHERE id = $1 AND completed_at IS NULL AND cancelled_at IS NULL`, e.ID, at)
		if err != nil {
			return fmt.Errorf("identity: complete enrollment: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			if err != nil {
				return err
			}
			return ErrEnrollmentInvalid
		}
		// Revoke the old device(s) and everything issued to them.
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET revoked_at = $2
			WHERE user_id = $1 AND revoked_at IS NULL`, e.UserID, at); err != nil {
			return fmt.Errorf("identity: revoke old sessions: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE refresh_tokens SET revoked_at = $2
			WHERE user_id = $1 AND revoked_at IS NULL`, e.UserID, at); err != nil {
			return fmt.Errorf("identity: revoke old refresh tokens: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE devices SET status = 'REVOKED', revoked_at = $2
			WHERE user_id = $1 AND status = 'ACTIVE'`, e.UserID, at); err != nil {
			return fmt.Errorf("identity: revoke old device: %w", err)
		}
		res, err = tx.ExecContext(ctx, `UPDATE devices SET status = 'ACTIVE', activated_at = $2, restricted_until = $3
			WHERE id = $1 AND status = 'PENDING'`, e.DeviceID, at, restrictedUntil)
		if err != nil {
			return fmt.Errorf("identity: activate device: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			if err != nil {
				return err
			}
			return ErrEnrollmentInvalid
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET phone_verified_at = COALESCE(phone_verified_at, $2)
			WHERE id = $1`, e.UserID, at); err != nil {
			return fmt.Errorf("identity: verify phone: %w", err)
		}
		if err := insertSession(ctx, tx, sess); err != nil {
			return err
		}
		if err := insertRefreshToken(ctx, tx, r); err != nil {
			return err
		}
		return events.RecordWith(ctx, tx, ev)
	})
}

// OpenLivenessEnrollments lists enrollments waiting for a liveness decision.
func (s *SQLStore) OpenLivenessEnrollments(ctx context.Context, now time.Time, limit int) ([]*Enrollment, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+enrollmentColumns+` FROM device_enrollments
		WHERE completed_at IS NULL AND cancelled_at IS NULL AND expires_at > $1
		  AND liveness_required AND liveness_done_at IS NULL AND otp_done_at IS NOT NULL
		ORDER BY created_at LIMIT $2`, now, limit)
	if err != nil {
		return nil, fmt.Errorf("identity: open enrollments: %w", err)
	}
	defer rows.Close()
	var out []*Enrollment
	for rows.Next() {
		e, err := scanEnrollment(rows)
		if err != nil {
			return nil, fmt.Errorf("identity: scan enrollment: %w", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("identity: iterate enrollments: %w", err)
	}
	return out, nil
}

var _ DeviceStore = (*SQLStore)(nil)
