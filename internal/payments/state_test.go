package payments

import "testing"

func TestTransitionAllowsLegalEdges(t *testing.T) {
	legal := [][2]State{
		{StateInitiated, StatePending},
		{StateInitiated, StateSucceeded},
		{StateInitiated, StateFailed},
		{StateInitiated, StateAwaitingConfirmation},
		{StatePending, StateSucceeded},
		{StatePending, StateFailed},
		{StatePending, StateAwaitingConfirmation},
		{StateAwaitingConfirmation, StateSucceeded},
		{StateAwaitingConfirmation, StateFailed},
		{StateSucceeded, StateReversed},
	}
	for _, edge := range legal {
		if err := Transition(edge[0], edge[1]); err != nil {
			t.Errorf("Transition(%s, %s) = %v, want nil", edge[0], edge[1], err)
		}
	}
}

func TestTransitionRejectsIllegalEdges(t *testing.T) {
	illegal := [][2]State{
		{StateSucceeded, StatePending},
		{StateSucceeded, StateFailed},
		{StateFailed, StateSucceeded},
		{StateReversed, StateSucceeded},
		{StateFailed, StatePending},
	}
	for _, edge := range illegal {
		if err := Transition(edge[0], edge[1]); err == nil {
			t.Errorf("Transition(%s, %s) = nil, want error", edge[0], edge[1])
		}
	}
}

func TestTerminalStates(t *testing.T) {
	for _, s := range []State{StateFailed, StateReversed} {
		if !s.Terminal() {
			t.Errorf("%s should be terminal", s)
		}
	}
	for _, s := range []State{StateInitiated, StatePending, StateAwaitingConfirmation, StateSucceeded} {
		if s.Terminal() {
			t.Errorf("%s should not be terminal", s)
		}
	}
}
