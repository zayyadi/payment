package triggers

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"
)

func TestCronSlotAndDueUseWAT(t *testing.T) {
	tr := Trigger{ID: "t", Kind: KindCron, Name: "daily", Config: json.RawMessage(`{"hour":8,"minute":0}`)}

	// 06:00 UTC is 07:00 WAT -> before 08:00 WAT.
	before := time.Date(2026, 12, 26, 6, 0, 0, 0, time.UTC)
	if Due(tr, before) {
		t.Error("should not be due before 08:00 WAT")
	}
	// 07:00 UTC is 08:00 WAT -> due.
	after := time.Date(2026, 12, 26, 7, 0, 0, 0, time.UTC)
	if !Due(tr, after) {
		t.Error("should be due at 08:00 WAT")
	}
	slot, ok := CronSlot(tr, after)
	if !ok {
		t.Fatal("expected a cron slot")
	}
	if !slot.UTC().Equal(after) {
		t.Errorf("slot = %s, want %s", slot.UTC(), after)
	}
	if _, ok := CronSlot(Trigger{Kind: KindEvent}, after); ok {
		t.Error("event triggers have no cron slot")
	}
	if Due(Trigger{ID: "e", Kind: KindEvent}, after) {
		t.Error("event triggers are not cron-due")
	}
}

type fakeStore struct{ due []Trigger }

func (f fakeStore) Due(context.Context, time.Time) ([]Trigger, error) { return f.due, nil }

type fakeLocker struct {
	mu    sync.Mutex
	won   map[string]bool
	calls int
}

func (l *fakeLocker) Acquire(_ context.Context, id string, slot time.Time) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls++
	key := id + slot.String()
	if l.won == nil {
		l.won = map[string]bool{}
	}
	if l.won[key] {
		return false, nil
	}
	l.won[key] = true
	return true, nil
}

type countingAction struct{ n int }

func (a *countingAction) Execute(context.Context, Trigger) error {
	a.n++
	return nil
}

func TestRunnerExecutesOncePerSlot(t *testing.T) {
	tr := Trigger{ID: "daily", Kind: KindCron, Name: "daily", Config: json.RawMessage(`{"hour":8,"minute":0}`)}
	locker := &fakeLocker{}
	action := &countingAction{}
	r := NewRunner(fakeStore{due: []Trigger{tr}}, locker, action, time.Minute)
	r.now = func() time.Time { return time.Date(2026, 12, 26, 7, 0, 0, 0, time.UTC) }

	r.Tick(context.Background())
	r.Tick(context.Background())

	if action.n != 1 {
		t.Errorf("executed %d times, want 1 (locker prevents re-run)", action.n)
	}
	if locker.calls != 2 {
		t.Errorf("locker calls = %d, want 2", locker.calls)
	}
}
