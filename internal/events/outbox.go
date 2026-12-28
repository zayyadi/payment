package events

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// ErrNoEvents signals an empty outbox claim.
var ErrNoEvents = errors.New("events: no pending events")

// Outbox is the durable event store.
type Outbox interface {
	Record(ctx context.Context, e Event) error
	// Claim atomically locks up to limit pending events for delivery.
	Claim(ctx context.Context, limit int) ([]Event, error)
	MarkDelivered(ctx context.Context, id string) error
	MarkFailed(ctx context.Context, id string, cause error) error
}

// DefaultMaxAttempts is how many delivery attempts an event gets before it is
// dead-lettered.
const DefaultMaxAttempts = 10

// DefaultClaimTimeout is how long a claim is honoured before another poller may
// re-claim an undelivered event (e.g. after a poller crash).
const DefaultClaimTimeout = 5 * time.Minute

// SQLOutbox is the PostgreSQL implementation of Outbox.
type SQLOutbox struct {
	db           *sql.DB
	maxAttempts  int
	claimTimeout time.Duration
}

// Option customises the SQLOutbox.
type Option func(*SQLOutbox)

// WithMaxAttempts sets how many failures an event tolerates before it is
// dead-lettered. Non-positive values are ignored.
func WithMaxAttempts(n int) Option {
	return func(o *SQLOutbox) {
		if n > 0 {
			o.maxAttempts = n
		}
	}
}

// WithClaimTimeout sets how long a claim is honoured before the event can be
// re-claimed. Non-positive values are ignored.
func WithClaimTimeout(d time.Duration) Option {
	return func(o *SQLOutbox) {
		if d > 0 {
			o.claimTimeout = d
		}
	}
}

// NewSQLOutbox wraps a database handle.
func NewSQLOutbox(db *sql.DB, opts ...Option) *SQLOutbox {
	o := &SQLOutbox{db: db, maxAttempts: DefaultMaxAttempts, claimTimeout: DefaultClaimTimeout}
	for _, opt := range opts {
		opt(o)
	}
	return o
}

// Stats is an outbox health snapshot.
type Stats struct {
	// Pending is the number of undelivered, non-dead-lettered events.
	Pending int64
	// OldestPending is the age of the oldest such event (the outbox lag).
	OldestPending time.Duration
	// DeadLettered is the number of events that exhausted their attempts.
	DeadLettered int64
	// TotalAttempts is the sum of attempts across all events.
	TotalAttempts int64
}

// StatsReader is implemented by outboxes that can report their queue health.
type StatsReader interface {
	Stats(ctx context.Context) (Stats, error)
}

// DB exposes the underlying handle (used by service layers to enlist the
// outbox in a caller-managed transaction).
func (o *SQLOutbox) DB() *sql.DB { return o.db }

// Record inserts an event. Callers that need transactional emission should
// insert within their own transaction using the same table.
func (o *SQLOutbox) Record(ctx context.Context, e Event) error {
	return RecordWith(ctx, o.db, e)
}

// Execer is satisfied by *sql.DB and *sql.Tx, letting RecordWith run inside a
// caller's transaction.
type Execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// RecordWith inserts an event using the provided executor (DB or Tx).
func RecordWith(ctx context.Context, exec Execer, e Event) error {
	if e.ID == "" {
		e.ID = newEventID()
	}
	if e.CreatedAt.IsZero() {
		e.CreatedAt = time.Now()
	}
	payload := e.Payload
	if len(payload) == 0 {
		payload = []byte("{}")
	}
	_, err := exec.ExecContext(ctx, `
		INSERT INTO outbox_events
			(id, topic, aggregate_type, aggregate_id, payload, created_at, available_at)
		VALUES ($1, $2, $3, $4, $5, $6, $6)`,
		e.ID, e.Topic, e.AggregateType, e.AggregateID, []byte(payload), e.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("events: record %s: %w", e.Topic, err)
	}
	return nil
}

// Claim atomically marks up to limit pending events as claimed (in-progress) and
// returns them. The claim is persisted in claimed_at, so a concurrent or later
// poller cannot re-claim the same event until the visibility timeout elapses;
// FOR UPDATE SKIP LOCKED keeps concurrent claims from blocking each other.
func (o *SQLOutbox) Claim(ctx context.Context, limit int) ([]Event, error) {
	rows, err := o.db.QueryContext(ctx, `
		UPDATE outbox_events AS o
		SET claimed_at = now()
		FROM (
			SELECT id FROM outbox_events
			WHERE delivered_at IS NULL
			  AND dead_lettered_at IS NULL
			  AND available_at <= now()
			  AND (claimed_at IS NULL OR claimed_at < now() - ($2 * interval '1 second'))
			ORDER BY created_at, id
			FOR UPDATE SKIP LOCKED
			LIMIT $1
		) AS pick
		WHERE o.id = pick.id
		RETURNING o.id, o.topic, o.aggregate_type, o.aggregate_id, o.payload, o.attempts, o.created_at`,
		limit, o.claimTimeout.Seconds())
	if err != nil {
		return nil, fmt.Errorf("events: claim: %w", err)
	}
	defer rows.Close()

	var claimed []Event
	for rows.Next() {
		var (
			e       Event
			payload []byte
		)
		if err := rows.Scan(&e.ID, &e.Topic, &e.AggregateType, &e.AggregateID, &payload, &e.Attempts, &e.CreatedAt); err != nil {
			return nil, fmt.Errorf("events: scan claim: %w", err)
		}
		e.Payload = payload
		claimed = append(claimed, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("events: iterate claim: %w", err)
	}
	if len(claimed) == 0 {
		return nil, ErrNoEvents
	}
	return claimed, nil
}

// MarkDelivered flags an event as successfully processed.
func (o *SQLOutbox) MarkDelivered(ctx context.Context, id string) error {
	_, err := o.db.ExecContext(ctx,
		`UPDATE outbox_events SET delivered_at = now() WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("events: mark delivered %s: %w", id, err)
	}
	return nil
}

// MarkFailed records the error and schedules a retry with linear backoff. Once
// an event reaches the maximum number of attempts it is dead-lettered (stamped
// with dead_lettered_at) and no longer claimed.
func (o *SQLOutbox) MarkFailed(ctx context.Context, id string, cause error) error {
	msg := ""
	if cause != nil {
		msg = cause.Error()
	}
	_, err := o.db.ExecContext(ctx, `
		UPDATE outbox_events
		SET attempts = attempts + 1,
		    last_error = $2,
		    claimed_at = NULL,
		    dead_lettered_at = CASE WHEN attempts + 1 >= $3 THEN now() ELSE dead_lettered_at END,
		    available_at = CASE
		        WHEN attempts + 1 >= $3 THEN available_at
		        ELSE now() + (interval '1 second' * (attempts + 1))
		    END
		WHERE id = $1`, id, msg, o.maxAttempts)
	if err != nil {
		return fmt.Errorf("events: mark failed %s: %w", id, err)
	}
	return nil
}

// Stats reports queue depth, lag and dead-letter counts.
func (o *SQLOutbox) Stats(ctx context.Context) (Stats, error) {
	var (
		pending     int64
		oldestSecs  sql.NullFloat64
		deadLetters int64
		attempts    int64
	)
	err := o.db.QueryRowContext(ctx, `
		SELECT
		    count(*) FILTER (WHERE delivered_at IS NULL AND dead_lettered_at IS NULL),
		    extract(epoch FROM now() - min(created_at) FILTER (WHERE delivered_at IS NULL AND dead_lettered_at IS NULL)),
		    count(*) FILTER (WHERE dead_lettered_at IS NOT NULL),
		    coalesce(sum(attempts), 0)
		FROM outbox_events`).Scan(&pending, &oldestSecs, &deadLetters, &attempts)
	if err != nil {
		return Stats{}, fmt.Errorf("events: stats: %w", err)
	}
	st := Stats{Pending: pending, DeadLettered: deadLetters, TotalAttempts: attempts}
	if oldestSecs.Valid && oldestSecs.Float64 > 0 {
		st.OldestPending = time.Duration(oldestSecs.Float64 * float64(time.Second))
	}
	return st, nil
}

// PurgeDelivered deletes delivered events older than the cutoff, bounding table
// growth. Operators can schedule it periodically.
func (o *SQLOutbox) PurgeDelivered(ctx context.Context, olderThan time.Time) (int64, error) {
	res, err := o.db.ExecContext(ctx,
		`DELETE FROM outbox_events WHERE delivered_at IS NOT NULL AND delivered_at < $1`, olderThan)
	if err != nil {
		return 0, fmt.Errorf("events: purge delivered: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func newEventID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "evt_unknown"
	}
	return "evt_" + hex.EncodeToString(b[:])
}
