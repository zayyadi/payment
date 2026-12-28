// Package payments implements the payment state machine and PSP orchestration.
package payments

import "fmt"

// State is a payment's lifecycle position.
type State string

const (
	// StateInitiated is the entry state before any PSP call.
	StateInitiated State = "INITIATED"
	// StatePending is set while a PSP call is in flight / accepted.
	StatePending State = "PENDING"
	// StateAwaitingConfirmation is set when a PSP outcome is unknown
	// (timeout, network error). It is never guessed into FAILED or SUCCEEDED;
	// an inquiry worker or reconciliation resolves it.
	StateAwaitingConfirmation State = "AWAITING_CONFIRMATION"
	// StateSucceeded is a terminal success.
	StateSucceeded State = "SUCCEEDED"
	// StateFailed is a terminal failure.
	StateFailed State = "FAILED"
	// StateReversed is a terminal reversal of a previously-successful payment.
	StateReversed State = "REVERSED"
)

// ErrInvalidTransition is returned when a state change is not permitted.
type ErrInvalidTransition struct {
	From State
	To   State
}

func (e ErrInvalidTransition) Error() string {
	return fmt.Sprintf("payments: invalid transition %s -> %s", e.From, e.To)
}

// transitions is the allowed state graph.
var transitions = map[State][]State{
	StateInitiated:            {StatePending, StateSucceeded, StateFailed, StateAwaitingConfirmation},
	StatePending:              {StateSucceeded, StateFailed, StateAwaitingConfirmation},
	StateAwaitingConfirmation: {StateSucceeded, StateFailed},
	StateSucceeded:            {StateReversed},
	StateFailed:               {},
	StateReversed:             {},
}

// CanTransitionTo reports whether from -> to is allowed.
func (s State) CanTransitionTo(to State) bool {
	for _, allowed := range transitions[s] {
		if allowed == to {
			return true
		}
	}
	return false
}

// Terminal reports whether no further transition is possible.
func (s State) Terminal() bool {
	return len(transitions[s]) == 0
}

// Transition validates a state change.
func Transition(from, to State) error {
	if from == to {
		return nil
	}
	if !from.CanTransitionTo(to) {
		return ErrInvalidTransition{From: from, To: to}
	}
	return nil
}

// Kind is the category of a payment.
type Kind string

const (
	KindTopUp      Kind = "TOPUP"
	KindTransfer   Kind = "TRANSFER"
	KindWithdrawal Kind = "WITHDRAWAL"
	KindRefund     Kind = "REFUND"
)
