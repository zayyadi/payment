package audit

import (
	"testing"
	"time"
)

func TestComputeHashIsDeterministicAndFieldSensitive(t *testing.T) {
	at := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	base := ComputeHash("prev", "actor", "action", "reason", "target", "detail", at)
	if base != ComputeHash("prev", "actor", "action", "reason", "target", "detail", at) {
		t.Fatal("ComputeHash is not deterministic")
	}

	variants := map[string]string{
		"prev":   ComputeHash("prev2", "actor", "action", "reason", "target", "detail", at),
		"actor":  ComputeHash("prev", "actor2", "action", "reason", "target", "detail", at),
		"action": ComputeHash("prev", "actor", "action2", "reason", "target", "detail", at),
		"reason": ComputeHash("prev", "actor", "action", "reason2", "target", "detail", at),
		"target": ComputeHash("prev", "actor", "action", "reason", "target2", "detail", at),
		"detail": ComputeHash("prev", "actor", "action", "reason", "target", "detail2", at),
		"time":   ComputeHash("prev", "actor", "action", "reason", "target", "detail", at.Add(time.Nanosecond)),
	}
	for field, h := range variants {
		if h == base {
			t.Errorf("changing %s did not change the hash", field)
		}
	}
}
