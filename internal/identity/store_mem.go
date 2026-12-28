package identity

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// MemoryStore is an in-memory Store used by unit tests. It enforces the same
// uniqueness rules as the SQL store.
type MemoryStore struct {
	mu            sync.Mutex
	users         map[string]*User
	sessions      map[string]*Session
	walletStatus  map[string]string
	devices       map[string]*Device
	refreshTokens map[string]*RefreshToken
}

// NewMemoryStore builds an empty in-memory identity store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		users:         map[string]*User{},
		sessions:      map[string]*Session{},
		walletStatus:  map[string]string{},
		devices:       map[string]*Device{},
		refreshTokens: map[string]*RefreshToken{},
	}
}

// CreateUser stores a new user, rejecting duplicate handle, email or phone.
func (s *MemoryStore) CreateUser(_ context.Context, u *User) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkUniqueLocked(u); err != nil {
		return err
	}
	cp := *u
	s.users[u.ID] = &cp
	return nil
}

// checkUniqueLocked mirrors the SQL uniqueness rules. An empty email means "no
// email" (NULL in SQL) and never collides.
func (s *MemoryStore) checkUniqueLocked(u *User) error {
	for _, existing := range s.users {
		switch {
		case existing.Handle == u.Handle:
			return ErrHandleTaken
		case u.Email != "" && existing.Email == u.Email:
			return ErrEmailTaken
		case existing.Phone == u.Phone:
			return ErrPhoneTaken
		}
	}
	return nil
}

// CreateAccount stores the user, device, session and refresh token together,
// or none of them.
func (s *MemoryStore) CreateAccount(_ context.Context, u *User, d *Device, sess *Session, r *RefreshToken) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkUniqueLocked(u); err != nil {
		return err
	}
	if d.Status == DeviceActive {
		for _, existing := range s.devices {
			if existing.UserID == d.UserID && existing.Status == DeviceActive {
				return fmt.Errorf("identity: user %s already has an active device", d.UserID)
			}
		}
	}
	uc, dc, sc, rc := *u, *d, *sess, *r
	s.users[u.ID] = &uc
	s.devices[d.ID] = &dc
	s.sessions[sess.ID] = &sc
	s.refreshTokens[r.ID] = &rc
	return nil
}

// ActiveDevice returns the user's ACTIVE device.
func (s *MemoryStore) ActiveDevice(_ context.Context, userID string) (*Device, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.devices {
		if d.UserID == userID && d.Status == DeviceActive {
			cp := *d
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("%w: active device for %s", ErrNotFound, userID)
}

// UserByID returns the user with the given id.
func (s *MemoryStore) UserByID(_ context.Context, id string) (*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[id]
	if !ok {
		return nil, ErrNotFound
	}
	return u, nil
}

// UserByHandle returns the user with the given (normalised) handle.
func (s *MemoryStore) UserByHandle(_ context.Context, handle string) (*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.users {
		if u.Handle == handle {
			return u, nil
		}
	}
	return nil, ErrNotFound
}

// UserByLogin finds a user by email, phone or handle.
func (s *MemoryStore) UserByLogin(_ context.Context, identifier string) (*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.users {
		if (u.Email != "" && u.Email == identifier) || u.Phone == identifier || u.Handle == identifier {
			return u, nil
		}
	}
	return nil, ErrNotFound
}

// CreateSession stores a new session.
func (s *MemoryStore) CreateSession(_ context.Context, sess *Session) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *sess
	s.sessions[sess.ID] = &cp
	return nil
}

// SessionByTokenHash returns the session with the given token hash.
func (s *MemoryStore) SessionByTokenHash(_ context.Context, tokenHash string) (*Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sess := range s.sessions {
		if sess.TokenHash == tokenHash {
			return sess, nil
		}
	}
	return nil, ErrNotFound
}

// RevokeSession stamps revoked_at on the session with the given token hash.
func (s *MemoryStore) RevokeSession(_ context.Context, tokenHash string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sess := range s.sessions {
		if sess.TokenHash == tokenHash {
			sess.RevokedAt = at
			return nil
		}
	}
	return nil
}

// SetKYC updates a user's KYC tier and status.
func (s *MemoryStore) SetKYC(_ context.Context, userID string, tier int, status string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[userID]
	if !ok {
		return ErrNotFound
	}
	u.KYCTier = tier
	u.KYCStatus = status
	return nil
}

// WalletStatus returns the user's wallet status (ACTIVE when unset).
func (s *MemoryStore) WalletStatus(_ context.Context, userID string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st, ok := s.walletStatus[userID]; ok {
		return st, nil
	}
	return "ACTIVE", nil
}

// SetWalletStatus creates or updates a user's wallet status.
func (s *MemoryStore) SetWalletStatus(_ context.Context, userID, status string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.walletStatus[userID] = status
	return nil
}

// SetTOTP stores the user's TOTP secret and enabled flag.
func (s *MemoryStore) SetTOTP(_ context.Context, userID, secret string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[userID]
	if !ok {
		return ErrNotFound
	}
	u.TOTPSecret = secret
	u.TOTPEnabled = enabled
	return nil
}

// ListUsers returns all users.
func (s *MemoryStore) ListUsers(_ context.Context) ([]*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*User, 0, len(s.users))
	for _, u := range s.users {
		out = append(out, u)
	}
	return out, nil
}
