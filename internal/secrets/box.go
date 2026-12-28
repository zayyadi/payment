// Package secrets encrypts small sensitive values (currently TOTP secrets) at
// rest with AES-256-GCM.
//
// Ciphertext format:
//   - enc:v2:<key-id>:<base64(nonce||ciphertext)>  (current)
//   - enc:v1:<base64(nonce||ciphertext)>           (legacy, no key id; any key in the ring is tried)
//   - anything without an "enc:" prefix            (legacy plaintext, passed through)
//
// A Box holds a primary key (used for new encryptions) and optional previous
// keys (used only to decrypt), so a key can be rotated without downtime.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

const (
	prefixV1 = "enc:v1:"
	prefixV2 = "enc:v2:"
)

// ErrInvalidKey means the key was not 32 bytes.
var ErrInvalidKey = errors.New("secrets: key must be 32 bytes")

type keyEntry struct {
	id   string
	aead cipher.AEAD
}

// Box encrypts and decrypts small strings. It may hold a ring of keys.
type Box struct {
	primary keyEntry
	keys    []keyEntry
	byID    map[string]keyEntry
}

func newKeyEntry(key []byte) (keyEntry, error) {
	if len(key) != 32 {
		return keyEntry{}, fmt.Errorf("%w (got %d bytes)", ErrInvalidKey, len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return keyEntry{}, fmt.Errorf("secrets: cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return keyEntry{}, fmt.Errorf("secrets: gcm: %w", err)
	}
	sum := sha256.Sum256(key)
	return keyEntry{id: hex.EncodeToString(sum[:4]), aead: aead}, nil
}

// NewBox builds a single-key Box.
func NewBox(key []byte) (*Box, error) { return NewBoxRing(key) }

// NewBoxRing builds a Box whose primary key encrypts new values and whose
// previous keys are still accepted for decryption (key rotation).
func NewBoxRing(primary []byte, previous ...[]byte) (*Box, error) {
	p, err := newKeyEntry(primary)
	if err != nil {
		return nil, err
	}
	b := &Box{primary: p, keys: []keyEntry{p}, byID: map[string]keyEntry{p.id: p}}
	for _, k := range previous {
		e, err := newKeyEntry(k)
		if err != nil {
			return nil, err
		}
		if _, dup := b.byID[e.id]; dup {
			continue
		}
		b.keys = append(b.keys, e)
		b.byID[e.id] = e
	}
	return b, nil
}

// ParseKey accepts a 32-byte key as base64 (std or raw) or hex.
func ParseKey(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, errors.New("secrets: empty key")
	}
	if key, err := base64.StdEncoding.DecodeString(s); err == nil && len(key) == 32 {
		return key, nil
	}
	if key, err := base64.RawStdEncoding.DecodeString(s); err == nil && len(key) == 32 {
		return key, nil
	}
	if key, err := hex.DecodeString(s); err == nil && len(key) == 32 {
		return key, nil
	}
	return nil, fmt.Errorf("%w (expected 32 bytes as base64 or hex)", ErrInvalidKey)
}

// DevKey returns the fixed development key bytes. Never use it in production.
func DevKey() []byte {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	return key
}

// DevBox returns a Box using the fixed development key.
func DevBox() *Box {
	b, _ := NewBox(DevKey())
	return b
}

// Encrypt returns an "enc:v2:"-prefixed ciphertext using the primary key. An
// empty string stays empty.
func (b *Box) Encrypt(plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	if b == nil || b.primary.aead == nil {
		return "", errors.New("secrets: nil box")
	}
	nonce := make([]byte, b.primary.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("secrets: nonce: %w", err)
	}
	sealed := b.primary.aead.Seal(nonce, nonce, []byte(plaintext), nil)
	return prefixV2 + b.primary.id + ":" + base64.StdEncoding.EncodeToString(sealed), nil
}

// Decrypt reverses Encrypt. It understands v2, legacy v1 and plaintext (no
// "enc:" prefix, passed through). Tampering or an unknown key returns an error.
func (b *Box) Decrypt(value string) (string, error) {
	if value == "" || !strings.HasPrefix(value, "enc:") {
		return value, nil
	}
	if b == nil || len(b.keys) == 0 {
		return "", errors.New("secrets: nil box")
	}
	switch {
	case strings.HasPrefix(value, prefixV2):
		rest := strings.TrimPrefix(value, prefixV2)
		kid, payload, ok := strings.Cut(rest, ":")
		if !ok {
			return "", errors.New("secrets: malformed v2 ciphertext")
		}
		entry, ok := b.byID[kid]
		if !ok {
			return "", fmt.Errorf("secrets: unknown key id %q", kid)
		}
		raw, err := base64.StdEncoding.DecodeString(payload)
		if err != nil {
			return "", fmt.Errorf("secrets: decode: %w", err)
		}
		return open(entry.aead, raw)
	case strings.HasPrefix(value, prefixV1):
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(value, prefixV1))
		if err != nil {
			return "", fmt.Errorf("secrets: decode: %w", err)
		}
		var lastErr error
		for _, e := range b.keys {
			plain, err := open(e.aead, raw)
			if err == nil {
				return plain, nil
			}
			lastErr = err
		}
		return "", fmt.Errorf("secrets: decrypt: %w", lastErr)
	default:
		return "", errors.New("secrets: unsupported ciphertext version")
	}
}

func open(aead cipher.AEAD, raw []byte) (string, error) {
	ns := aead.NonceSize()
	if len(raw) < ns {
		return "", errors.New("secrets: ciphertext too short")
	}
	plain, err := aead.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", fmt.Errorf("secrets: decrypt: %w", err)
	}
	return string(plain), nil
}
