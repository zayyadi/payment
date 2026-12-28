// Package devicekey verifies signatures made by keys held in a phone's security
// hardware (iOS Secure Enclave, Android StrongBox/TEE), per ADR 0015 and ADR 0016.
//
// Keys are ECDSA P-256, registered as base64 SubjectPublicKeyInfo DER;
// signatures are ASN.1 DER over SHA-256 of the message, as both platforms
// produce natively. It uses only the standard library.
package devicekey

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
)

var (
	// ErrInvalidKey is returned for a public key that is not a base64 SPKI P-256 key.
	ErrInvalidKey = errors.New("devicekey: invalid public key")
	// ErrBadSignature is returned when a signature is malformed or does not verify.
	ErrBadSignature = errors.New("devicekey: bad signature")
)

// PublicKey is a parsed device or approval public key.
type PublicKey struct {
	key *ecdsa.PublicKey
	der []byte
}

// ParsePublicKey parses a base64 (standard encoding) SPKI DER public key and
// requires it to be ECDSA on the P-256 curve.
func ParsePublicKey(b64 string) (*PublicKey, error) {
	der, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(der) == 0 {
		return nil, fmt.Errorf("%w: not base64", ErrInvalidKey)
	}
	parsed, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, fmt.Errorf("%w: not SPKI", ErrInvalidKey)
	}
	pub, ok := parsed.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P256() {
		return nil, fmt.Errorf("%w: not an ECDSA P-256 key", ErrInvalidKey)
	}
	return &PublicKey{key: pub, der: der}, nil
}

// Verify checks a base64 ASN.1 DER ECDSA signature over SHA-256(message).
func (k *PublicKey) Verify(message []byte, sigB64 string) error {
	sig, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil || len(sig) == 0 {
		return fmt.Errorf("%w: not base64", ErrBadSignature)
	}
	sum := sha256.Sum256(message)
	if !ecdsa.VerifyASN1(k.key, sum[:], sig) {
		return ErrBadSignature
	}
	return nil
}

// Fingerprint returns the hex SHA-256 of the key's SPKI DER. It identifies a key
// in logs and approval messages without exposing the key itself.
func (k *PublicKey) Fingerprint() string {
	sum := sha256.Sum256(k.der)
	return hex.EncodeToString(sum[:])
}
