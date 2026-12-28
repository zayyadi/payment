package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"payments/internal/events"
)

// Recipient is the contact info for a user.
type Recipient struct {
	Email string
	Phone string
}

// UserLookup finds a user's contact details.
type UserLookup interface {
	Recipient(ctx context.Context, userID string) (Recipient, error)
}

// CreditRule is a "notify when credit > threshold" rule.
type CreditRule struct {
	ID            string
	ThresholdKobo int64
}

// CreditRuleLookup returns a user's enabled credit-alert rules.
type CreditRuleLookup interface {
	CreditRules(ctx context.Context, userID string) ([]CreditRule, error)
}

// Service turns payment events into notifications and sends daily statements.
type Service struct {
	dispatcher *Dispatcher
	users      UserLookup
	rules      CreditRuleLookup
}

// NewService wires the notification service.
func NewService(d *Dispatcher, users UserLookup, rules CreditRuleLookup) *Service {
	return &Service{dispatcher: d, users: users, rules: rules}
}

type eventPayload struct {
	PaymentID          string `json:"payment_id"`
	UserID             string `json:"user_id"`
	CounterpartyUserID string `json:"counterparty_user_id"`
	Kind               string `json:"kind"`
	Amount             int64  `json:"amount"`
	Reference          string `json:"reference"`
}

func templateForTopic(topic string) string {
	switch topic {
	case events.TopicPaymentSucceeded:
		return "payment.succeeded"
	case events.TopicPaymentFailed:
		return "payment.failed"
	case events.TopicPaymentReversed:
		return "payment.reversed"
	case events.TopicWithdrawalSettled:
		return "withdrawal.settled"
	case events.TopicSecurityPINLocked, events.TopicSecurityPINChanged, events.TopicSecurityPINReset,
		events.TopicSecurityApprovalKeyReplaced:
		return topic
	default:
		return ""
	}
}

// HandleEvent notifies the user about a payment state change and evaluates their
// credit-alert rules. Duplicate and rate-limited sends are ignored.
func (s *Service) HandleEvent(ctx context.Context, e events.Event) error {
	var p eventPayload
	if len(e.Payload) > 0 {
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			return fmt.Errorf("notifications: decode event %s: %w", e.ID, err)
		}
	}
	if p.UserID == "" {
		return nil
	}
	tpl := templateForTopic(e.Topic)
	if tpl == "" {
		return nil
	}
	recip, err := s.users.Recipient(ctx, p.UserID)
	if err != nil {
		return fmt.Errorf("notifications: user %s: %w", p.UserID, err)
	}

	subject, body := Render(tpl, Data{AmountKobo: p.Amount, Reference: p.Reference, Kind: p.Kind})
	dedupe := p.PaymentID
	if dedupe == "" {
		dedupe = e.ID // security events have no payment
	}
	if err := s.send(ctx, p.UserID, recip, tpl, subject, body, fmt.Sprintf("%s:%s", tpl, dedupe)); err != nil {
		return err
	}

	// Credit-alert rules apply to money coming in: a top-up credits the payer,
	// and a transfer credits the recipient (counterparty).
	if e.Topic == events.TopicPaymentSucceeded {
		switch p.Kind {
		case "TOPUP":
			if err := s.applyCreditRules(ctx, p.UserID, p.Amount, p.PaymentID, p.Reference); err != nil {
				return err
			}
		case "TRANSFER":
			if err := s.applyCreditRules(ctx, p.CounterpartyUserID, p.Amount, p.PaymentID, p.Reference); err != nil {
				return err
			}
		}
	}
	return nil
}

// applyCreditRules sends a credit alert to userID for each of their rules whose
// threshold amount exceeds.
func (s *Service) applyCreditRules(ctx context.Context, userID string, amount int64, paymentID, reference string) error {
	if s.rules == nil || userID == "" {
		return nil
	}
	rules, err := s.rules.CreditRules(ctx, userID)
	if err != nil {
		return fmt.Errorf("notifications: credit rules %s: %w", userID, err)
	}
	if len(rules) == 0 {
		return nil
	}
	recip, err := s.users.Recipient(ctx, userID)
	if err != nil {
		return fmt.Errorf("notifications: user %s: %w", userID, err)
	}
	for _, r := range rules {
		if amount > r.ThresholdKobo {
			subj, body := Render("credit.alert", Data{AmountKobo: amount, Reference: reference})
			key := fmt.Sprintf("credit.alert:%s:%s", r.ID, paymentID)
			if err := s.send(ctx, userID, recip, "credit.alert", subj, body, key); err != nil {
				return err
			}
		}
	}
	return nil
}

// SendStatement sends a user's daily statement email/SMS (deduped per day).
func (s *Service) SendStatement(ctx context.Context, userID, handle string, recip Recipient, balanceKobo int64, day string) error {
	subject, body := Render("statement.daily", Data{Handle: handle, BalanceKobo: balanceKobo})
	return s.send(ctx, userID, recip, "statement.daily", subject, body, "statement.daily:"+userID+":"+day)
}

func (s *Service) send(ctx context.Context, userID string, recip Recipient, template, subject, body, dedupeBase string) error {
	var firstErr error
	if recip.Email != "" {
		err := s.dispatcher.Dispatch(ctx, Message{
			UserID: userID, Channel: ChannelEmail, Template: template, To: recip.Email,
			Subject: subject, Body: body, DedupeKey: dedupeBase + ":email",
		})
		if err != nil && !isIgnorable(err) && firstErr == nil {
			firstErr = err
		}
	}
	if recip.Phone != "" {
		err := s.dispatcher.Dispatch(ctx, Message{
			UserID: userID, Channel: ChannelSMS, Template: template, To: recip.Phone,
			Subject: subject, Body: body, DedupeKey: dedupeBase + ":sms",
		})
		if err != nil && !isIgnorable(err) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func isIgnorable(err error) bool {
	return errors.Is(err, ErrDuplicate) || errors.Is(err, ErrRateLimited)
}
