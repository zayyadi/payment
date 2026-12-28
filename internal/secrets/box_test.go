package secrets

import (
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"
)

func TestEncryptDecryptRoundTrip(t *testing.T) {
	box := DevBox()
	enc, err := box.Encrypt("JBSWY3DPEHPK3PXP")
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if !strings.HasPrefix(enc, prefixV2) || strings.Contains(enc, "JBSWY3DPEHPK3PXP") {
		t.Fatalf("ciphertext not protected: %q", enc)
	}
	got, err := box.Decrypt(enc)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if got != "JBSWY3DPEHPK3PXP" {
		t.Errorf("decrypt = %q", got)
	}
}

func TestDecryptTamperAndLegacy(t *testing.T) {
	box := DevBox()
	// Legacy plaintext passes through.
	if got, err := box.Decrypt("PLAINTEXT"); err != nil || got != "PLAINTEXT" {
		t.Errorf("legacy = (%q,%v), want PLAINTEXT", got, err)
	}
	// Tampering is detected. The changed character is outside the last base64
	// group, whose spare bits are ignored when decoding.
	enc, _ := box.Encrypt("secret")
	i := len(enc) - 5
	repl := byte('A')
	if enc[i] == 'A' {
		repl = 'B'
	}
	tampered := enc[:i] + string(repl) + enc[i+1:]
	if _, err := box.Decrypt(tampered); err == nil {
		t.Error("tampered ciphertext should fail")
	}
}

func TestLegacyV1CiphertextStillDecrypts(t *testing.T) {
	box := DevBox()
	nonce := make([]byte, box.primary.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	sealed := box.primary.aead.Seal(nonce, nonce, []byte("legacy-secret"), nil)
	v1 := prefixV1 + base64.StdEncoding.EncodeToString(sealed)

	if got, err := box.Decrypt(v1); err != nil || got != "legacy-secret" {
		t.Fatalf("v1 decrypt = (%q,%v), want legacy-secret", got, err)
	}
}

func TestKeyRingRotation(t *testing.T) {
	oldKey := make([]byte, 32)
	newKey := make([]byte, 32)
	for i := range oldKey {
		oldKey[i] = 1
		newKey[i] = 2
	}
	oldBox, err := NewBox(oldKey)
	if err != nil {
		t.Fatal(err)
	}
	oldEnc, err := oldBox.Encrypt("secret")
	if err != nil {
		t.Fatal(err)
	}

	// Rotated server: new primary + old previous key.
	ring, err := NewBoxRing(newKey, oldKey)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ring.Decrypt(oldEnc); err != nil || got != "secret" {
		t.Fatalf("ring decrypt of old value = (%q,%v)", got, err)
	}
	// Re-encrypt with the new primary.
	newEnc, err := ring.Encrypt("secret")
	if err != nil {
		t.Fatal(err)
	}
	if newEnc == oldEnc {
		t.Fatal("re-encryption should use the new key")
	}

	newBox, _ := NewBox(newKey)
	if got, err := newBox.Decrypt(newEnc); err != nil || got != "secret" {
		t.Errorf("new key decrypt = (%q,%v)", got, err)
	}
	if _, err := newBox.Decrypt(oldEnc); err == nil {
		t.Error("new key alone should not decrypt a value encrypted with the old key")
	}
	if _, err := oldBox.Decrypt(newEnc); err == nil {
		t.Error("old key should not decrypt a value encrypted with the new key")
	}
}

func TestParseKey(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	for _, s := range []string{
		base64.StdEncoding.EncodeToString(key),
		base64.RawStdEncoding.EncodeToString(key),
		strings.ToUpper(toHex(key)),
	} {
		got, err := ParseKey(s)
		if err != nil {
			t.Fatalf("parse %q: %v", s, err)
		}
		if len(got) != 32 {
			t.Errorf("len = %d, want 32", len(got))
		}
	}
	if _, err := ParseKey("too-short"); err == nil {
		t.Error("short key should fail")
	}
	if _, err := NewBox([]byte("short")); err == nil {
		t.Error("short key should fail")
	}
}

func toHex(b []byte) string {
	const hexdigits = "0123456789abcdef"
	out := make([]byte, 0, len(b)*2)
	for _, c := range b {
		out = append(out, hexdigits[c>>4], hexdigits[c&0x0f])
	}
	return string(out)
}
