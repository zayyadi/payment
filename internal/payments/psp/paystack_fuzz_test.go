package psp

import (
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"testing"
)

// FuzzVerifyWebhook proves the verifier never panics on arbitrary input and
// accepts a correctly-computed signature.
func FuzzVerifyWebhook(f *testing.F) {
	f.Add("secret", []byte(`{"data":{"reference":"r1"}}`), "")
	f.Add("secret", []byte(`{}`), "deadbeef")
	f.Add("", []byte(``), "")
	f.Fuzz(func(t *testing.T, secret string, body []byte, signature string) {
		_ = VerifyWebhook(secret, body, signature)

		mac := hmac.New(sha512.New, []byte(secret))
		mac.Write(body)
		good := hex.EncodeToString(mac.Sum(nil))
		if !VerifyWebhook(secret, body, good) {
			t.Fatal("a valid HMAC signature was rejected")
		}
	})
}
