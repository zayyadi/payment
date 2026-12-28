// Package notifications delivers email and SMS messages for payment state
// transitions, honouring user preferences, quiet hours and deduplication.
package notifications

import (
	"context"
	"errors"
	"strings"
	"time"
)

// Channel is a delivery channel.
type Channel string

const (
	ChannelEmail Channel = "email"
	ChannelSMS   Channel = "sms"
)

// Message is a rendered notification ready to send.
type Message struct {
	UserID    string
	Channel   Channel
	Template  string
	To        string
	Subject   string
	Body      string
	DedupeKey string
}

// Sender delivers a single message through a provider (Resend, Termii).
type Sender interface {
	Send(ctx context.Context, m Message) error
}

// Preferences holds a user's notification settings.
type Preferences struct {
	Email     bool
	SMS       bool
	QuietFrom int // hour 0..23 (WAT)
	QuietTo   int
}

// MaxSMSPerHour is the per-user SMS cap (PRD F-6: <= 10 SMS/user/hour).
const MaxSMSPerHour = 10

// Store loads preferences, records sends (for dedupe/audit) and counts recent
// SMS.
type Store interface {
	Preferences(ctx context.Context, userID string) (Preferences, error)
	// Seen reports whether a dedupe key was already delivered.
	Seen(ctx context.Context, dedupeKey string) (bool, error)
	// MarkSeen records a delivered message after a successful send.
	MarkSeen(ctx context.Context, m Message) error
	// SMsLastHour counts SMS sent to the user in the last hour.
	SMsLastHour(ctx context.Context, userID string) (int, error)
}

// ErrDuplicate is returned when a message was already delivered.
var ErrDuplicate = errors.New("notifications: duplicate message suppressed")

// ErrRateLimited is returned when a user has hit the hourly SMS cap.
var ErrRateLimited = errors.New("notifications: sms rate limit reached")

// Dispatcher applies preferences, quiet hours and dedup before sending.
type Dispatcher struct {
	store Store
	email Sender
	sms   Sender
	now   func() time.Time
}

// NewDispatcher wires the dispatcher.
func NewDispatcher(store Store, email, sms Sender) *Dispatcher {
	return &Dispatcher{store: store, email: email, sms: sms, now: time.Now}
}

// Dispatch sends a message unless it is disabled, quiet, or a duplicate.
func (d *Dispatcher) Dispatch(ctx context.Context, m Message) error {
	prefs, err := d.store.Preferences(ctx, m.UserID)
	if err != nil {
		return err
	}
	if !channelEnabled(prefs, m.Channel) {
		return nil
	}
	// Quiet hours apply to non-transactional messages only; transactional
	// payment notices and security alerts always send. Callers mark transactional via Template.
	if !isTransactional(m.Template) && inQuietHours(prefs, d.now()) {
		return nil
	}

	seen, err := d.store.Seen(ctx, m.DedupeKey)
	if err != nil {
		return err
	}
	if seen {
		return ErrDuplicate
	}

	if m.Channel == ChannelSMS {
		n, err := d.store.SMsLastHour(ctx, m.UserID)
		if err != nil {
			return err
		}
		if n >= MaxSMSPerHour {
			return ErrRateLimited
		}
	}

	sender := d.senderFor(m.Channel)
	if sender == nil {
		return nil
	}
	if err := sender.Send(ctx, m); err != nil {
		return err
	}
	return d.store.MarkSeen(ctx, m)
}

func (d *Dispatcher) senderFor(ch Channel) Sender {
	switch ch {
	case ChannelEmail:
		return d.email
	case ChannelSMS:
		return d.sms
	default:
		return nil
	}
}

func channelEnabled(p Preferences, ch Channel) bool {
	switch ch {
	case ChannelEmail:
		return p.Email
	case ChannelSMS:
		return p.SMS
	default:
		return false
	}
}

func inQuietHours(p Preferences, now time.Time) bool {
	h := now.Hour()
	if p.QuietFrom == p.QuietTo {
		return false
	}
	if p.QuietFrom < p.QuietTo {
		return h >= p.QuietFrom && h < p.QuietTo
	}
	// Window wraps midnight.
	return h >= p.QuietFrom || h < p.QuietTo
}

// isTransactional reports whether a message ignores quiet hours: payment notices
// and security alerts.
func isTransactional(template string) bool {
	if strings.HasPrefix(template, "security.") {
		return true
	}
	switch template {
	case "payment.succeeded", "payment.failed", "payment.reversed", "withdrawal.settled":
		return true
	default:
		return false
	}
}
