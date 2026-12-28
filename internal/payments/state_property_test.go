package payments

import (
	"testing"

	"pgregory.net/rapid"
)

// allStates is every state in the payment lifecycle.
var allStates = []State{
	StateInitiated,
	StatePending,
	StateAwaitingConfirmation,
	StateSucceeded,
	StateFailed,
	StateReversed,
}

// specEdges is an independent specification of the legal NON-self transitions,
// written from the PRD/state diagram rather than derived from the `transitions`
// map. The property test cross-checks the implementation against this oracle, so
// a change to the map that is not reflected in the spec fails the test.
var specEdges = map[State]map[State]bool{
	StateInitiated: {
		StatePending:              true,
		StateSucceeded:            true,
		StateFailed:               true,
		StateAwaitingConfirmation: true,
	},
	StatePending: {
		StateSucceeded:            true,
		StateFailed:               true,
		StateAwaitingConfirmation: true,
	},
	StateAwaitingConfirmation: {
		StateSucceeded: true,
		StateFailed:    true,
	},
	StateSucceeded: {StateReversed: true},
	StateFailed:    {},
	StateReversed:  {},
}

// specAllows encodes the full rule, including the idempotent self-transition
// that Transition treats as legal.
func specAllows(from, to State) bool {
	if from == to {
		return true
	}
	return specEdges[from][to]
}

// TestPropertyTransitionMatchesSpec checks every (from, to) pair in the state
// space: Transition must accept exactly the edges the specification allows.
func TestPropertyTransitionMatchesSpec(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		from := rapid.SampledFrom(allStates).Draw(t, "from")
		to := rapid.SampledFrom(allStates).Draw(t, "to")

		got := Transition(from, to) == nil
		want := specAllows(from, to)
		if got != want {
			t.Fatalf("Transition(%s, %s) accepted=%v, spec=%v", from, to, got, want)
		}
	})
}

// TestPropertyTerminalStatesHaveNoExit checks that once a payment reaches a
// terminal state it can only "transition" to itself (never to a new state).
func TestPropertyTerminalStatesHaveNoExit(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		from := rapid.SampledFrom([]State{StateFailed, StateReversed}).Draw(t, "terminal")
		to := rapid.SampledFrom(allStates).Draw(t, "to")

		if to == from {
			return // self-transition is a no-op, always allowed
		}
		if Transition(from, to) == nil {
			t.Fatalf("terminal state %s accepted transition to %s", from, to)
		}
	})
}

// TestPropertyRandomWalkStaysLegal drives the machine with a random sequence of
// requested transitions and asserts it never leaves the legal graph: any move
// the machine accepts must be a legal edge, and from a terminal state only
// self-transitions are accepted.
func TestPropertyRandomWalkStaysLegal(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := StateInitiated
		steps := rapid.IntRange(0, 30).Draw(t, "steps")
		for i := 0; i < steps; i++ {
			next := rapid.SampledFrom(allStates).Draw(t, "next")
			if err := Transition(s, next); err != nil {
				continue // illegal move rejected, state unchanged
			}
			if !specAllows(s, next) {
				t.Fatalf("machine accepted illegal edge %s -> %s", s, next)
			}
			if s.Terminal() && next != s {
				t.Fatalf("machine left terminal state %s for %s", s, next)
			}
			s = next
		}
	})
}
