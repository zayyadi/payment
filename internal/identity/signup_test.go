package identity

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"payments/internal/otp"
)

// --- fixtures ----------------------------------------------------------------

type capturedSMS struct {
	mu     sync.Mutex
	bodies []string
}

func (c *capturedSMS) SendSMS(_ context.Context, _, body string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.bodies = append(c.bodies, body)
	return nil
}

var sixDigits = regexp.MustCompile(`\b(\d{6})\b`)

func (c *capturedSMS) lastCode(t *testing.T) string {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	m := sixDigits.FindStringSubmatch(c.bodies[len(c.bodies)-1])
	if m == nil {
		t.Fatalf("no code in %q", c.bodies[len(c.bodies)-1])
	}
	return m[1]
}

func testPublicKey(t *testing.T) string {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(der)
}

type signupFixture struct {
	signup *Signup
	auth   *Service
	store  *MemoryStore
	otp    *otp.Service
	sms    *capturedSMS
	now    time.Time
}

func newSignupFixture(t *testing.T) *signupFixture {
	t.Helper()
	f := &signupFixture{store: NewMemoryStore(), sms: &capturedSMS{}, now: time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)}
	clock := func() time.Time { return f.now }
	var err error
	f.otp, err = otp.NewService(otp.NewMemoryStore(), f.sms,
		otp.Config{HMACKey: []byte("identity-test-otp-key-0123456789ab")}, otp.WithClock(clock))
	if err != nil {
		t.Fatal(err)
	}
	f.signup, err = NewSignup(f.store, f.store, f.otp, []byte("identity-test-signup-key-01234567"), WithSignupClock(clock))
	if err != nil {
		t.Fatal(err)
	}
	f.auth = NewService(f.store, WithClock(clock))
	return f
}

// verifiedToken runs start + verify and returns the signup token.
func (f *signupFixture) verifiedToken(t *testing.T, phone string) string {
	t.Helper()
	ctx := context.Background()
	otpID, err := f.signup.Start(ctx, phone)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	token, err := f.signup.Verify(ctx, otpID, f.sms.lastCode(t))
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	return token
}

func (f *signupFixture) device(t *testing.T) DeviceInput {
	return DeviceInput{PublicKey: testPublicKey(t), ApprovalPublicKey: testPublicKey(t), Platform: "ANDROID", Model: "Tecno Spark 10"}
}

// --- tests -----------------------------------------------------------------------

func TestSignupHappyPath(t *testing.T) {
	f := newSignupFixture(t)
	ctx := context.Background()
	token := f.verifiedToken(t, "0801 234 5678")

	u, pair, err := f.signup.Complete(ctx, CompleteSignupInput{
		SignupToken: token, Handle: "@Ada", Password: "s3cret-pass", Device: f.device(t),
	})
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if u.Phone != "+2348012345678" {
		t.Errorf("phone = %q, want E.164 +2348012345678", u.Phone)
	}
	if u.PhoneVerifiedAt.IsZero() {
		t.Error("phone not marked verified")
	}
	if u.Email != "" {
		t.Errorf("email = %q, want none at signup", u.Email)
	}
	if pair.AccessToken == "" || pair.RefreshToken == "" || pair.DeviceID == "" {
		t.Fatalf("incomplete token pair: %+v", pair)
	}
	if got := pair.AccessExpiresAt.Sub(f.now); got != 15*time.Minute {
		t.Errorf("access lifetime = %s, want 15m", got)
	}
	if got := pair.RefreshExpiresAt.Sub(f.now); got != 30*24*time.Hour {
		t.Errorf("refresh lifetime = %s, want 30 days", got)
	}

	// The access token is a live, device-bound session.
	resolved, err := f.auth.ResolveSession(ctx, pair.AccessToken)
	if err != nil || resolved.ID != u.ID {
		t.Fatalf("resolve access token: user=%v err=%v", resolved, err)
	}
	sess, _ := f.store.SessionByTokenHash(ctx, hashToken(pair.AccessToken))
	if sess.Kind != SessionKindDevice || sess.DeviceID != pair.DeviceID || sess.FamilyID == "" {
		t.Errorf("session = %+v, want a DEVICE session bound to %s", sess, pair.DeviceID)
	}

	// The device is active, and only hashes of the tokens are stored.
	d, err := f.store.ActiveDevice(ctx, u.ID)
	if err != nil || d.ID != pair.DeviceID || d.Status != DeviceActive {
		t.Fatalf("active device = %+v, err = %v", d, err)
	}
	if !d.RestrictedUntil.IsZero() {
		t.Error("the first device must not be restricted")
	}
	for _, rt := range f.store.refreshTokens {
		if rt.TokenHash == pair.RefreshToken {
			t.Fatal("refresh token stored in plaintext")
		}
	}
}

func TestSignupRegisteredPhoneGetsNoticeNotCode(t *testing.T) {
	f := newSignupFixture(t)
	ctx := context.Background()
	token := f.verifiedToken(t, "+2348012345678")
	if _, _, err := f.signup.Complete(ctx, CompleteSignupInput{SignupToken: token, Handle: "ada", Password: "s3cret-pass", Device: f.device(t)}); err != nil {
		t.Fatalf("first signup: %v", err)
	}

	otpID, err := f.signup.Start(ctx, "08012345678")
	if err != nil {
		t.Fatalf("start for a registered phone must look the same as for a new one: %v", err)
	}
	last := f.sms.bodies[len(f.sms.bodies)-1]
	if sixDigits.MatchString(last) || !strings.Contains(strings.ToLower(last), "already") {
		t.Errorf("registered phone got %q, want an 'already has an account' notice with no code", last)
	}
	if _, err := f.signup.Verify(ctx, otpID, "123456"); !errors.Is(err, otp.ErrInvalidCode) {
		t.Errorf("verify on a notice: err = %v, want otp.ErrInvalidCode", err)
	}
}

func TestSignupRejectsBadPhone(t *testing.T) {
	f := newSignupFixture(t)
	for _, p := range []string{"", "12345", "+14155550100", "0701234567", "080123456789", "+2346012345678"} {
		_, err := f.signup.Start(context.Background(), p)
		var ve ValidationError
		if !errors.As(err, &ve) || ve.Field != "phone" {
			t.Errorf("phone %q: err = %v, want ValidationError on phone", p, err)
		}
	}
}

func TestNormalizeNigerianPhone(t *testing.T) {
	cases := map[string]string{
		"08012345678":       "+2348012345678",
		"0801 234 5678":     "+2348012345678",
		"+234 801 234 5678": "+2348012345678",
		"2348012345678":     "+2348012345678",
		"8012345678":        "+2348012345678",
		"09012345678":       "+2349012345678",
		"07012345678":       "+2347012345678",
	}
	for in, want := range cases {
		got, err := NormalizeNigerianPhone(in)
		if err != nil || got != want {
			t.Errorf("NormalizeNigerianPhone(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestSignupTokenRules(t *testing.T) {
	f := newSignupFixture(t)
	ctx := context.Background()
	token := f.verifiedToken(t, "08012345678")
	in := func(tok string) CompleteSignupInput {
		return CompleteSignupInput{SignupToken: tok, Handle: "ada", Password: "s3cret-pass", Device: f.device(t)}
	}

	tampered := token[:len(token)-2] + "00"
	if tampered == token {
		tampered = token[:len(token)-2] + "11"
	}
	for name, tok := range map[string]string{"empty": "", "garbage": "abc", "tampered": tampered} {
		if _, _, err := f.signup.Complete(ctx, in(tok)); !errors.Is(err, ErrInvalidSignupToken) {
			t.Errorf("%s token: err = %v, want ErrInvalidSignupToken", name, err)
		}
	}

	// Expired after 15 minutes.
	f.now = f.now.Add(15*time.Minute + time.Second)
	if _, _, err := f.signup.Complete(ctx, in(token)); !errors.Is(err, ErrInvalidSignupToken) {
		t.Errorf("expired token: err = %v, want ErrInvalidSignupToken", err)
	}
}

func TestSignupTokenIsSingleUse(t *testing.T) {
	f := newSignupFixture(t)
	ctx := context.Background()
	token := f.verifiedToken(t, "08012345678")
	if _, _, err := f.signup.Complete(ctx, CompleteSignupInput{SignupToken: token, Handle: "ada", Password: "s3cret-pass", Device: f.device(t)}); err != nil {
		t.Fatalf("first: %v", err)
	}
	_, _, err := f.signup.Complete(ctx, CompleteSignupInput{SignupToken: token, Handle: "bola", Password: "s3cret-pass", Device: f.device(t)})
	if !errors.Is(err, ErrPhoneTaken) {
		t.Fatalf("reuse: err = %v, want ErrPhoneTaken", err)
	}
}

func TestSignupValidatesDevice(t *testing.T) {
	f := newSignupFixture(t)
	ctx := context.Background()
	good := testPublicKey(t)
	cases := map[string]DeviceInput{
		"bad key":          {PublicKey: "nope", Platform: "ANDROID"},
		"bad approval key": {PublicKey: good, ApprovalPublicKey: "nope", Platform: "ANDROID"},
		"same keys":        {PublicKey: good, ApprovalPublicKey: good, Platform: "IOS"},
		"unknown platform": {PublicKey: good, Platform: "WINDOWS"},
		"control in model": {PublicKey: good, Platform: "IOS", Model: "iPhone\n15"},
	}
	for name, dev := range cases {
		token := f.verifiedToken(t, "08012345678")
		_, _, err := f.signup.Complete(ctx, CompleteSignupInput{SignupToken: token, Handle: "ada", Password: "s3cret-pass", Device: dev})
		var ve ValidationError
		if !errors.As(err, &ve) || !strings.HasPrefix(ve.Field, "device") {
			t.Errorf("%s: err = %v, want a device ValidationError", name, err)
		}
		f.now = f.now.Add(16 * time.Minute) // stay under the per-phone OTP limit
	}
}

func TestSignupVerifyRejectsCodeForAnotherPurpose(t *testing.T) {
	f := newSignupFixture(t)
	ctx := context.Background()
	id, err := f.otp.Issue(ctx, otp.IssueInput{Purpose: otp.PurposePINReset, Phone: "+2348012345678", UserID: "usr_x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.signup.Verify(ctx, id, f.sms.lastCode(t)); !errors.Is(err, otp.ErrInvalidCode) {
		t.Fatalf("PIN-reset code used for signup: err = %v, want otp.ErrInvalidCode", err)
	}
}

func TestNewSignupRejectsShortKey(t *testing.T) {
	f := newSignupFixture(t)
	if _, err := NewSignup(f.store, f.store, f.otp, []byte("short")); err == nil {
		t.Fatal("expected an error for a signup token key under 32 bytes")
	}
}
