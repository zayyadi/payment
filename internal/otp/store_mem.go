package otp

import (
	"context"
	"sync"
	"time"
)

// MemoryStore is an in-memory Store for tests and local development.
type MemoryStore struct {
	mu sync.Mutex
	m  map[string]*Challenge
}

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore { return &MemoryStore{m: map[string]*Challenge{}} }

// Create stores a copy of c.
func (s *MemoryStore) Create(_ context.Context, c *Challenge) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *c
	s.m[c.ID] = &cp
	return nil
}

// Get returns a copy of the challenge.
func (s *MemoryStore) Get(_ context.Context, id string) (*Challenge, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.m[id]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *c
	return &cp, nil
}

// IncrementAttempt adds one attempt under the lock, mirroring the SQL
// UPDATE ... WHERE attempts < max RETURNING attempts.
func (s *MemoryStore) IncrementAttempt(_ context.Context, id string, max int) (int, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.m[id]
	if !ok || !c.ConsumedAt.IsZero() || c.Attempts >= max {
		return 0, false, nil
	}
	c.Attempts++
	return c.Attempts, true, nil
}

// Consume marks the challenge used once.
func (s *MemoryStore) Consume(_ context.Context, id string, at time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.m[id]
	if !ok || !c.ConsumedAt.IsZero() {
		return false, nil
	}
	c.ConsumedAt = at
	return true, nil
}

// CountSentSince counts challenges for phone created at or after since.
func (s *MemoryStore) CountSentSince(_ context.Context, phone string, since time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, c := range s.m {
		if c.Phone == phone && !c.CreatedAt.Before(since) {
			n++
		}
	}
	return n, nil
}

// CountAllSince counts all challenges created at or after since.
func (s *MemoryStore) CountAllSince(_ context.Context, since time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, c := range s.m {
		if !c.CreatedAt.Before(since) {
			n++
		}
	}
	return n, nil
}
