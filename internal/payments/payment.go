package payments

import "time"

// Payment is the aggregate root for a single money movement.
type Payment struct {
	ID                 string
	Kind               Kind
	State              State
	UserID             string
	CounterpartyUserID string
	Amount             int64 // minor units (kobo)
	Currency           string
	Reference          string
	ProviderRef        string
	FailureReason      string
	ReversalOf         string
	IdempotencyKey     string
	// How the user approved it (ADR 0016). Empty for top-ups and for sessions
	// that are not bound to a phone.
	ApprovalID     string
	ApprovalMethod string // BIOMETRIC | PIN
	RequestHash    string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// apply transitions the payment after validating the change.
func (p *Payment) apply(to State, now time.Time) error {
	if err := Transition(p.State, to); err != nil {
		return err
	}
	p.State = to
	p.UpdatedAt = now
	return nil
}

// Reverse transitions a succeeded payment to REVERSED. It is used by an
// admin/system reversal, which also posts a compensating ledger transaction; the
// state machine only permits SUCCEEDED -> REVERSED, so any other state is
// rejected.
func (p *Payment) Reverse(now time.Time) error {
	return p.apply(StateReversed, now)
}
