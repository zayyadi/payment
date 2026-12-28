package devicekey

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"testing"

	"pgregory.net/rapid"
)

// newDeviceKey simulates the phone: a P-256 key and its SPKI public key in
// base64, as the app registers it.
func newDeviceKey(t testing.TB) (*ecdsa.PrivateKey, string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	der, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return priv, base64.StdEncoding.EncodeToString(der)
}

func sign(t testing.TB, priv *ecdsa.PrivateKey, msg []byte) string {
	t.Helper()
	sum := sha256.Sum256(msg)
	sig, err := ecdsa.SignASN1(rand.Reader, priv, sum[:])
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	return base64.StdEncoding.EncodeToString(sig)
}

func TestVerifyAcceptsValidSignature(t *testing.T) {
	priv, pubB64 := newDeviceKey(t)
	key, err := ParsePublicKey(pubB64)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	msg := []byte("refresh/v1\ndev_1\nnonce\nhash")
	if err := key.Verify(msg, sign(t, priv, msg)); err != nil {
		t.Fatalf("verify: %v", err)
	}
}

func TestVerifyRejectsTamperedMessageOrWrongKey(t *testing.T) {
	priv, pubB64 := newDeviceKey(t)
	_, otherB64 := newDeviceKey(t)
	key, _ := ParsePublicKey(pubB64)
	other, _ := ParsePublicKey(otherB64)
	msg := []byte("approve/v1\n250000")
	sig := sign(t, priv, msg)

	if err := key.Verify([]byte("approve/v1\n250001"), sig); !errors.Is(err, ErrBadSignature) {
		t.Errorf("tampered message: err = %v, want ErrBadSignature", err)
	}
	if err := other.Verify(msg, sig); !errors.Is(err, ErrBadSignature) {
		t.Errorf("wrong key: err = %v, want ErrBadSignature", err)
	}
	for _, bad := range []string{"", "not base64!", base64.StdEncoding.EncodeToString([]byte("junk"))} {
		if err := key.Verify(msg, bad); !errors.Is(err, ErrBadSignature) {
			t.Errorf("signature %q: err = %v, want ErrBadSignature", bad, err)
		}
	}
}

func TestParseRejectsNonP256AndGarbage(t *testing.T) {
	p384, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	der, _ := x509.MarshalPKIXPublicKey(&p384.PublicKey)
	cases := map[string]string{
		"empty":     "",
		"not b64":   "%%%",
		"not spki":  base64.StdEncoding.EncodeToString([]byte("hello")),
		"p-384 key": base64.StdEncoding.EncodeToString(der),
	}
	for name, in := range cases {
		if _, err := ParsePublicKey(in); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("%s: err = %v, want ErrInvalidKey", name, err)
		}
	}
}

func TestFingerprintIsStableAndDistinct(t *testing.T) {
	_, a := newDeviceKey(t)
	_, b := newDeviceKey(t)
	ka, _ := ParsePublicKey(a)
	ka2, _ := ParsePublicKey(a)
	kb, _ := ParsePublicKey(b)
	if ka.Fingerprint() != ka2.Fingerprint() {
		t.Error("fingerprint of the same key differs")
	}
	if ka.Fingerprint() == kb.Fingerprint() {
		t.Error("fingerprints of different keys collide")
	}
}

// TestVerifyOnlyAcceptsExactMessage is a property test: a signature verifies
// for exactly the message that was signed, and never after any single-byte
// change.
func TestVerifyOnlyAcceptsExactMessage(t *testing.T) {
	priv, pubB64 := newDeviceKey(t)
	key, _ := ParsePublicKey(pubB64)
	rapid.Check(t, func(rt *rapid.T) {
		msg := rapid.SliceOfN(rapid.Byte(), 1, 256).Draw(rt, "msg")
		sig := sign(t, priv, msg)
		if err := key.Verify(msg, sig); err != nil {
			rt.Fatalf("exact message rejected: %v", err)
		}
		i := rapid.IntRange(0, len(msg)-1).Draw(rt, "i")
		flip := rapid.ByteRange(1, 255).Draw(rt, "flip")
		changed := append([]byte(nil), msg...)
		changed[i] ^= flip
		if err := key.Verify(changed, sig); !errors.Is(err, ErrBadSignature) {
			rt.Fatalf("changed message accepted (byte %d)", i)
		}
	})
}
