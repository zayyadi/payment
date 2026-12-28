package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"payments/internal/events"
)

type memStore struct {
	prefs Preferences
	seen  map[string]bool
	sms   int
}

func (m *memStore) Preferences(context.Context, string) (Preferences, error) { return m.prefs, nil }
func (m *memStore) Seen(_ context.Context, key string) (bool, error) {
	return m.seen[key], nil
}
func (m *memStore) MarkSeen(_ context.Context, msg Message) error {
	if m.seen == nil {
		m.seen = map[string]bool{}
	}
	m.seen[msg.DedupeKey] = true
	return nil
}
func (m *memStore) SMsLastHour(context.Context, string) (int, error) { return m.sms, nil }

type captureSender struct{ sent []Message }

func (c *captureSender) Send(_ context.Context, m Message) error {
	c.sent = append(c.sent, m)
	return nil
}

func TestDispatchDedupes(t *testing.T) {
	store := &memStore{prefs: Preferences{Email: true, SMS: true}}
	email := &captureSender{}
	d := NewDispatcher(store, email, &captureSender{})
	m := Message{UserID: "u1", Channel: ChannelEmail, Template: "payment.succeeded", To: "a@b.c", Subject: "s", Body: "b", DedupeKey: "k1"}

	if err := d.Dispatch(context.Background(), m); err != nil {
		t.Fatalf("first dispatch: %v", err)
	}
	if err := d.Dispatch(context.Background(), m); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("second dispatch = %v, want ErrDuplicate", err)
	}
	if len(email.sent) != 1 {
		t.Errorf("sent = %d, want 1", len(email.sent))
	}
}

func TestDispatchHonoursQuietHours(t *testing.T) {
	store := &memStore{prefs: Preferences{Email: true, QuietFrom: 22, QuietTo: 6}}
	email := &captureSender{}
	d := NewDispatcher(store, email, &captureSender{})
	d.now = func() time.Time { return time.Date(2026, 12, 26, 23, 0, 0, 0, time.UTC) }

	// Non-transactional message is suppressed during quiet hours.
	if err := d.Dispatch(context.Background(), Message{UserID: "u1", Channel: ChannelEmail, Template: "statement.daily", To: "a@b.c", DedupeKey: "daily"}); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if len(email.sent) != 0 {
		t.Errorf("quiet-hours email sent = %d, want 0", len(email.sent))
	}

	// Transactional message is not suppressed.
	if err := d.Dispatch(context.Background(), Message{UserID: "u1", Channel: ChannelEmail, Template: "payment.succeeded", To: "a@b.c", DedupeKey: "pay"}); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if len(email.sent) != 1 {
		t.Errorf("transactional email sent = %d, want 1", len(email.sent))
	}
}

func TestSMSRateLimit(t *testing.T) {
	store := &memStore{prefs: Preferences{Email: true, SMS: true}, sms: MaxSMSPerHour}
	sms := &captureSender{}
	d := NewDispatcher(store, &captureSender{}, sms)

	err := d.Dispatch(context.Background(), Message{UserID: "u1", Channel: ChannelSMS, Template: "payment.succeeded", To: "+234", DedupeKey: "sms1"})
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("err = %v, want ErrRateLimited", err)
	}
	if len(sms.sent) != 0 {
		t.Errorf("sms sent = %d, want 0", len(sms.sent))
	}
}

func TestRenderFormatsKobo(t *testing.T) {
	subject, body := Render("payment.succeeded", Data{AmountKobo: 50000, Reference: "pay_1", Kind: "TOPUP"})
	if subject != "Payment successful" {
		t.Errorf("subject = %q", subject)
	}
	if !strings.Contains(body, "₦500.00") || !strings.Contains(body, "pay_1") {
		t.Errorf("body = %q, want ₦500.00 and pay_1", body)
	}
}

type stubUsers struct{ recip Recipient }

func (s stubUsers) Recipient(context.Context, string) (Recipient, error) { return s.recip, nil }

type stubRules struct{ rules []CreditRule }

func (s stubRules) CreditRules(context.Context, string) ([]CreditRule, error) { return s.rules, nil }

func TestHandleEventSendsAndDedupes(t *testing.T) {
	store := &memStore{prefs: Preferences{Email: true, SMS: true}}
	email, sms := &captureSender{}, &captureSender{}
	d := NewDispatcher(store, email, sms)
	svc := NewService(d, stubUsers{recip: Recipient{Email: "a@b.c", Phone: "+234"}}, nil)

	payload, _ := json.Marshal(map[string]any{
		"payment_id": "pay_1", "user_id": "u1", "kind": "TOPUP",
		"amount": 50000, "reference": "pay_1",
	})
	ev := events.Event{ID: "evt_1", Topic: events.TopicPaymentSucceeded, Payload: payload}

	if err := svc.HandleEvent(context.Background(), ev); err != nil {
		t.Fatalf("handle: %v", err)
	}
	if len(email.sent) != 1 || len(sms.sent) != 1 {
		t.Fatalf("email=%d sms=%d, want 1/1", len(email.sent), len(sms.sent))
	}
	// Replaying the same event must not send again.
	if err := svc.HandleEvent(context.Background(), ev); err != nil {
		t.Fatalf("replay: %v", err)
	}
	if len(email.sent) != 1 || len(sms.sent) != 1 {
		t.Errorf("after replay email=%d sms=%d, want unchanged", len(email.sent), len(sms.sent))
	}
}

type mapUsers struct{ byID map[string]Recipient }

func (m mapUsers) Recipient(_ context.Context, id string) (Recipient, error) {
	r, ok := m.byID[id]
	if !ok {
		return Recipient{}, errors.New("not found")
	}
	return r, nil
}

type mapRules struct{ byUser map[string][]CreditRule }

func (m mapRules) CreditRules(_ context.Context, userID string) ([]CreditRule, error) {
	return m.byUser[userID], nil
}

// TestHandleEventTransferCreditAlert proves a received P2P transfer triggers the
// recipient's credit-alert rule (not the sender's).
func TestHandleEventTransferCreditAlert(t *testing.T) {
	store := &memStore{prefs: Preferences{Email: true, SMS: true}}
	email := &captureSender{}
	d := NewDispatcher(store, email, &captureSender{})
	svc := NewService(d, mapUsers{byID: map[string]Recipient{
		"alice": {Email: "alice@example.com"},
		"carol": {Email: "carol@example.com"},
	}}, mapRules{byUser: map[string][]CreditRule{
		"carol": {{ID: "trg_carol", ThresholdKobo: 1000}},
	}})

	payload, _ := json.Marshal(map[string]any{
		"payment_id": "pay_3", "user_id": "alice", "counterparty_user_id": "carol",
		"kind": "TRANSFER", "amount": 5000, "reference": "pay_3",
	})
	ev := events.Event{ID: "evt_3", Topic: events.TopicPaymentSucceeded, Payload: payload}
	if err := svc.HandleEvent(context.Background(), ev); err != nil {
		t.Fatalf("handle: %v", err)
	}
	if len(email.sent) != 2 {
		t.Fatalf("emails = %d, want 2 (sender success + recipient credit alert)", len(email.sent))
	}
	if email.sent[0].To != "alice@example.com" || email.sent[0].Template != "payment.succeeded" {
		t.Errorf("first email = %+v, want payment.succeeded to alice", email.sent[0])
	}
	if email.sent[1].To != "carol@example.com" || email.sent[1].Template != "credit.alert" {
		t.Errorf("second email = %+v, want credit.alert to carol", email.sent[1])
	}
}

func TestHandleEventCreditAlert(t *testing.T) {
	store := &memStore{prefs: Preferences{Email: true, SMS: true}}
	email := &captureSender{}
	d := NewDispatcher(store, email, &captureSender{})
	svc := NewService(d, stubUsers{recip: Recipient{Email: "a@b.c"}}, stubRules{
		rules: []CreditRule{{ID: "trg_1", ThresholdKobo: 1000}},
	})

	payload, _ := json.Marshal(map[string]any{
		"payment_id": "pay_2", "user_id": "u1", "kind": "TOPUP",
		"amount": 50000, "reference": "pay_2",
	})
	if err := svc.HandleEvent(context.Background(), events.Event{ID: "evt_2", Topic: events.TopicPaymentSucceeded, Payload: payload}); err != nil {
		t.Fatalf("handle: %v", err)
	}
	// payment.succeeded + credit.alert
	if len(email.sent) != 2 {
		t.Fatalf("emails = %d, want 2", len(email.sent))
	}
	if email.sent[1].Template != "credit.alert" {
		t.Errorf("second email template = %q, want credit.alert", email.sent[1].Template)
	}
}

// Someone draining an account at night must not be hidden by quiet hours.
func TestSecurityAlertsIgnoreQuietHours(t *testing.T) {
	sms := &captureSender{}
	d := NewDispatcher(&memStore{prefs: Preferences{SMS: true, QuietFrom: 22, QuietTo: 6}}, &captureSender{}, sms)
	d.now = func() time.Time { return time.Date(2026, 12, 26, 23, 0, 0, 0, time.UTC) }
	topics := []string{events.TopicSecurityPINLocked, events.TopicSecurityPINChanged, events.TopicSecurityPINReset,
		events.TopicSecurityApprovalKeyReplaced}
	for _, topic := range topics {
		tpl := templateForTopic(topic)
		if subject, _ := Render(tpl, Data{}); subject == "Notification" {
			t.Errorf("%s has no message of its own", topic)
		}
		if err := d.Dispatch(context.Background(), Message{UserID: "u1", Channel: ChannelSMS, Template: tpl, To: "+2348030000000", DedupeKey: topic}); err != nil {
			t.Fatalf("dispatch %s: %v", topic, err)
		}
	}
	if len(sms.sent) != len(topics) {
		t.Errorf("sent %d security alerts, want %d", len(sms.sent), len(topics))
	}
}
