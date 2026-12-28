// Package events implements the transactional outbox and its poller.
//
// Every payment state transition is written to the outbox in the same database
// transaction as the state change, so events are never lost on crash. A poller
// then delivers them at-least-once, preserving per-aggregate order.
package events

import (
	"context"
	"encoding/json"
	"time"
)

// Well-known topics.
const (
	TopicPaymentInitiated  = "payment.initiated"
	TopicPaymentPending    = "payment.pending"
	TopicPaymentSucceeded  = "payment.succeeded"
	TopicPaymentFailed     = "payment.failed"
	TopicPaymentReversed   = "payment.reversed"
	TopicWithdrawalSettled = "withdrawal.settled"

	// Security changes to an account (ADR 0016). Payload: user_id, device_id.
	TopicSecurityPINLocked           = "security.pin_locked"
	TopicSecurityPINChanged          = "security.pin_changed"
	TopicSecurityPINReset            = "security.pin_reset"
	TopicSecurityApprovalKeyReplaced = "security.approval_key_replaced"
)

// Event is a domain event stored in the outbox.
type Event struct {
	ID            string
	Topic         string
	AggregateType string
	AggregateID   string
	Payload       json.RawMessage
	Attempts      int
	CreatedAt     time.Time
}

// Recorder writes events to the outbox. Domain services depend on this narrow
// interface so they can emit events inside their own transactions.
type Recorder interface {
	Record(ctx context.Context, e Event) error
}

// Handler consumes a delivered event. Returning an error schedules a retry.
type Handler interface {
	Handle(ctx context.Context, e Event) error
}

// HandlerFunc adapts a function to the Handler interface.
type HandlerFunc func(ctx context.Context, e Event) error

// Handle implements Handler.
func (f HandlerFunc) Handle(ctx context.Context, e Event) error { return f(ctx, e) }
