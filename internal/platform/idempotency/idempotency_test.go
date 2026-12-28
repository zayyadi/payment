package idempotency

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"payments/internal/platform/httpx"
)

type memStore struct {
	mu sync.Mutex
	m  map[string]Record
}

func newMemStore() *memStore { return &memStore{m: map[string]Record{}} }

func (s *memStore) Get(_ context.Context, key string) (Record, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.m[key]
	return rec, ok, nil
}

func (s *memStore) Put(_ context.Context, rec Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.m[rec.Key]; !ok {
		s.m[rec.Key] = rec
	}
	return nil
}

func serve(h http.Handler, key, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/v1/transfers", strings.NewReader(body))
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestReplayReturnsStoredResponse(t *testing.T) {
	var calls int
	handler := httpx.Chain(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		httpx.WriteJSON(w, http.StatusCreated, map[string]string{"id": "pay_1"})
	}), Middleware(newMemStore(), nil))

	first := serve(handler, "k1", `{"amount":100}`)
	if first.Code != http.StatusCreated {
		t.Fatalf("first status = %d, want 201", first.Code)
	}

	second := serve(handler, "k1", `{"amount":100}`)
	if calls != 1 {
		t.Fatalf("handler calls = %d, want 1 (second should replay)", calls)
	}
	if second.Code != http.StatusCreated {
		t.Errorf("replay status = %d, want 201", second.Code)
	}
	if second.Body.String() != first.Body.String() {
		t.Errorf("replay body = %q, want %q", second.Body.String(), first.Body.String())
	}
	if second.Header().Get("Idempotency-Replayed") != "true" {
		t.Error("missing Idempotency-Replayed header on replay")
	}
}

func TestSameKeyDifferentBodyConflicts(t *testing.T) {
	var calls int
	handler := httpx.Chain(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		httpx.WriteJSON(w, http.StatusCreated, map[string]string{"ok": "1"})
	}), Middleware(newMemStore(), nil))

	serve(handler, "k1", `{"amount":100}`)
	conflict := serve(handler, "k1", `{"amount":999}`)

	if conflict.Code != http.StatusConflict {
		t.Errorf("status = %d, want 409", conflict.Code)
	}
	if calls != 1 {
		t.Errorf("handler calls = %d, want 1", calls)
	}
}

func TestNoKeyBypassesMiddleware(t *testing.T) {
	var calls int
	handler := httpx.Chain(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		httpx.WriteJSON(w, http.StatusCreated, map[string]string{"ok": "1"})
	}), Middleware(newMemStore(), nil))

	serve(handler, "", `{"amount":100}`)
	serve(handler, "", `{"amount":100}`)
	if calls != 2 {
		t.Errorf("handler calls = %d, want 2", calls)
	}
}

// TestUserScopedKeyConflictsAcrossUsers proves the request hash includes the
// caller, so the same key+body from a different user is treated as key reuse
// rather than replaying the first user's response.
func TestUserScopedKeyConflictsAcrossUsers(t *testing.T) {
	store := newMemStore()
	var calls int
	body := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		httpx.WriteJSON(w, http.StatusCreated, map[string]string{"ok": "1"})
	})
	asUser := func(id string) func(context.Context) string {
		return func(context.Context) string { return id }
	}

	alice := httpx.Chain(body, Middleware(store, asUser("usr_alice")))
	bob := httpx.Chain(body, Middleware(store, asUser("usr_bob")))

	if rec := serve(alice, "shared-key", `{"amount":100}`); rec.Code != http.StatusCreated {
		t.Fatalf("alice status = %d", rec.Code)
	}
	if rec := serve(alice, "shared-key", `{"amount":100}`); rec.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatal("alice's own retry should replay")
	}
	if rec := serve(bob, "shared-key", `{"amount":100}`); rec.Code != http.StatusConflict {
		t.Fatalf("bob status = %d, want 409 (key scoped to alice)", rec.Code)
	}
	if calls != 1 {
		t.Errorf("handler calls = %d, want 1", calls)
	}
}
