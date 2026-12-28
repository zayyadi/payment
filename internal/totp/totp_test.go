package totp

import (
	"strings"
	"testing"
	"time"
)

func TestGenerateCodeAndVerify(t *testing.T) {
	secret, err := GenerateSecret()
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	code, err := Code(secret, now)
	if err != nil {
		t.Fatalf("code: %v", err)
	}
	if len(code) != 6 {
		t.Fatalf("code %q is not 6 digits", code)
	}
	if !Verify(secret, code, now) {
		t.Error("valid code rejected")
	}
	if Verify(secret, "000000", now) && code != "000000" {
		t.Error("wrong code accepted")
	}
	// One step of skew is allowed in both directions.
	if !Verify(secret, code, now.Add(30*time.Second)) {
		t.Error("code should be accepted one step later")
	}
	if !Verify(secret, code, now.Add(-30*time.Second)) {
		t.Error("code should be accepted one step earlier")
	}
	if Verify(secret, code, now.Add(5*time.Minute)) {
		t.Error("code should be rejected well outside the window")
	}
}

func TestVerifyRejectsMalformed(t *testing.T) {
	if Verify("not-base32!!!", "123456", time.Now()) {
		t.Error("expected false for malformed secret")
	}
	if Verify("JBSWY3DPEHPK3PXP", "", time.Now()) {
		t.Error("expected false for empty code")
	}
}

func TestProvisioningURI(t *testing.T) {
	uri := ProvisioningURI("Payments", "boss@example.com", "ABCDEF")
	if uri[:15] != "otpauth://totp/" {
		t.Errorf("unexpected URI: %s", uri)
	}
	if !strings.Contains(uri, "secret=ABCDEF") {
		t.Errorf("URI missing secret: %s", uri)
	}
}
