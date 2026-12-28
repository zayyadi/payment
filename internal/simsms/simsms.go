// Package simsms is the in-house stand-in for an SMS provider. Messages are kept
// in memory and shown on the development page /dev/sms instead of being sent,
// so the prototype runs with no external service. Never use it in production:
// anyone who can open the page can read one-time codes.
package simsms

import (
	"context"
	"errors"
	"sync"
	"time"

	"payments/internal/notifications"
)

// DefaultCapacity is how many messages the inbox keeps before dropping the
// oldest.
const DefaultCapacity = 1000

// Message is one simulated SMS.
type Message struct {
	To   string
	Body string
	At   time.Time
}

// Inbox stores simulated SMS. It implements otp.SMS and notifications.Sender.
type Inbox struct {
	mu   sync.Mutex
	msgs []Message // oldest first
	max  int
	now  func() time.Time
}

// Option customises an Inbox.
type Option func(*Inbox)

// WithClock overrides the time source (tests).
func WithClock(now func() time.Time) Option { return func(i *Inbox) { i.now = now } }

// New builds an inbox keeping at most capacity messages (DefaultCapacity when
// capacity <= 0).
func New(capacity int, opts ...Option) *Inbox {
	if capacity <= 0 {
		capacity = DefaultCapacity
	}
	in := &Inbox{max: capacity, now: func() time.Time { return time.Now().UTC() }}
	for _, o := range opts {
		o(in)
	}
	return in
}

var errNoRecipient = errors.New("simsms: missing recipient")

// SendSMS stores a message (otp.SMS).
func (in *Inbox) SendSMS(_ context.Context, phone, body string) error {
	if phone == "" {
		return errNoRecipient
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	in.msgs = append(in.msgs, Message{To: phone, Body: body, At: in.now()})
	if over := len(in.msgs) - in.max; over > 0 {
		in.msgs = append(in.msgs[:0:0], in.msgs[over:]...)
	}
	return nil
}

// Send stores a notification SMS (notifications.Sender).
func (in *Inbox) Send(ctx context.Context, m notifications.Message) error {
	return in.SendSMS(ctx, m.To, m.Body)
}

// Recent returns up to limit messages for phone, newest first.
func (in *Inbox) Recent(phone string, limit int) []Message {
	in.mu.Lock()
	defer in.mu.Unlock()
	var out []Message
	for i := len(in.msgs) - 1; i >= 0 && len(out) < limit; i-- {
		if in.msgs[i].To == phone {
			out = append(out, in.msgs[i])
		}
	}
	return out
}
