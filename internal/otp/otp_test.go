package otp

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeSMS struct {
	mu   sync.Mutex
	sent []string // bodies
	to   []string
	err  error
}

func (f *fakeSMS) SendSMS(_ context.Context, phone, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.to = append(f.to, phone)
	f.sent = append(f.sent, body)
	return nil
}

var codeRE = regexp.MustCompile(`\b(\d{6})\b`)

func (f *fakeSMS) lastCode(t *testing.T) string {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sent) == 0 {
		t.Fatal("no SMS sent")
	}
	m := codeRE.FindStringSubmatch(f.sent[len(f.sent)-1])
	if m == nil {
		t.Fatalf("no 6-digit code in %q", f.sent[len(f.sent)-1])
	}
	return m[1]
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }

func newTestService(cfg Config) (*Service, *fakeSMS, *clock, *MemoryStore) {
	sms := &fakeSMS{}
	clk := &clock{t: time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)}
	store := NewMemoryStore()
	if cfg.HMACKey == nil {
		cfg.HMACKey = []byte("test-hmac-key-test-hmac-key-0001")
	}
	svc, err := NewService(store, sms, cfg, WithClock(clk.now))
	if err != nil {
		panic(err) // test setup only
	}
	return svc, sms, clk, store
}

const phone = "+2348012345678"

func TestIssueAndVerify(t *testing.T) {
	svc, sms, _, store := newTestService(Config{})
	ctx := context.Background()

	id, err := svc.Issue(ctx, IssueInput{Purpose: PurposeSignup, Phone: phone})
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if sms.to[0] != phone {
		t.Errorf("sent to %q, want %q", sms.to[0], phone)
	}
	code := sms.lastCode(t)

	ch, _ := store.Get(ctx, id)
	if strings.Contains(ch.CodeHMAC, code) {
		t.Fatal("stored challenge contains the plaintext code")
	}

	got, err := svc.Verify(ctx, id, code)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if got.Purpose != PurposeSignup || got.Phone != phone {
		t.Errorf("verified challenge = %+v", got)
	}
	// A code works once.
	if _, err := svc.Verify(ctx, id, code); !errors.Is(err, ErrInvalidCode) {
		t.Errorf("second use: err = %v, want ErrInvalidCode", err)
	}
}

func TestVerifyRejectsWrongExpiredAndUnknown(t *testing.T) {
	svc, sms, clk, _ := newTestService(Config{})
	ctx := context.Background()
	id, _ := svc.Issue(ctx, IssueInput{Purpose: PurposeSignup, Phone: phone})
	code := sms.lastCode(t)

	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	if _, err := svc.Verify(ctx, id, wrong); !errors.Is(err, ErrInvalidCode) {
		t.Errorf("wrong code: err = %v, want ErrInvalidCode", err)
	}
	if _, err := svc.Verify(ctx, "otp_missing", code); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown id: err = %v, want ErrNotFound", err)
	}
	clk.advance(5*time.Minute + time.Second)
	if _, err := svc.Verify(ctx, id, code); !errors.Is(err, ErrExpired) {
		t.Errorf("expired: err = %v, want ErrExpired", err)
	}
}

func TestVerifyLocksAfterMaxAttempts(t *testing.T) {
	svc, sms, _, _ := newTestService(Config{})
	ctx := context.Background()
	id, _ := svc.Issue(ctx, IssueInput{Purpose: PurposeSignup, Phone: phone})
	code := sms.lastCode(t)
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	for i := 0; i < 5; i++ {
		_, _ = svc.Verify(ctx, id, wrong)
	}
	// The right code no longer works once the attempts are used up.
	if _, err := svc.Verify(ctx, id, code); !errors.Is(err, ErrLocked) {
		t.Fatalf("after 5 wrong attempts: err = %v, want ErrLocked", err)
	}
}

// TestConcurrentGuessesCannotExceedMaxAttempts proves the attempt counter is
// incremented atomically before the code is compared: 50 parallel guesses get
// at most 5 comparisons.
func TestConcurrentGuessesCannotExceedMaxAttempts(t *testing.T) {
	svc, _, _, store := newTestService(Config{})
	ctx := context.Background()
	id, _ := svc.Issue(ctx, IssueInput{Purpose: PurposeSignup, Phone: phone})

	var wg sync.WaitGroup
	var mu sync.Mutex
	compared := 0
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := svc.Verify(ctx, id, "999999")
			if errors.Is(err, ErrInvalidCode) {
				mu.Lock()
				compared++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	if compared > 5 {
		t.Errorf("%d guesses were compared, want at most 5", compared)
	}
	ch, _ := store.Get(ctx, id)
	if ch.Attempts > 5 {
		t.Errorf("attempts = %d, want <= 5", ch.Attempts)
	}
}

func TestIssueEnforcesPerPhoneLimits(t *testing.T) {
	svc, _, clk, _ := newTestService(Config{})
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := svc.Issue(ctx, IssueInput{Purpose: PurposeSignup, Phone: phone}); err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
	}
	if _, err := svc.Issue(ctx, IssueInput{Purpose: PurposeSignup, Phone: phone}); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("4th in 15 min: err = %v, want ErrRateLimited", err)
	}
	// Another phone is unaffected.
	if _, err := svc.Issue(ctx, IssueInput{Purpose: PurposeSignup, Phone: "+2348099999999"}); err != nil {
		t.Fatalf("other phone: %v", err)
	}
	// After the window, more are allowed, up to 10 a day.
	sent := 3
	for sent < 10 {
		clk.advance(16 * time.Minute)
		for j := 0; j < 3 && sent < 10; j++ {
			if _, err := svc.Issue(ctx, IssueInput{Purpose: PurposeSignup, Phone: phone}); err != nil {
				t.Fatalf("send %d: %v", sent, err)
			}
			sent++
		}
	}
	clk.advance(16 * time.Minute)
	if _, err := svc.Issue(ctx, IssueInput{Purpose: PurposeSignup, Phone: phone}); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("11th in a day: err = %v, want ErrRateLimited", err)
	}
}

func TestIssueStopsAtGlobalDailyBudget(t *testing.T) {
	svc, sms, _, _ := newTestService(Config{DailyBudget: 2})
	ctx := context.Background()
	for _, p := range []string{"+2348010000001", "+2348010000002"} {
		if _, err := svc.Issue(ctx, IssueInput{Purpose: PurposeSignup, Phone: p}); err != nil {
			t.Fatalf("issue %s: %v", p, err)
		}
	}
	if _, err := svc.Issue(ctx, IssueInput{Purpose: PurposeSignup, Phone: "+2348010000003"}); !errors.Is(err, ErrBudgetExhausted) {
		t.Fatalf("over budget: err = %v, want ErrBudgetExhausted", err)
	}
	if len(sms.sent) != 2 {
		t.Errorf("sms sent = %d, want 2 (no send once the budget is spent)", len(sms.sent))
	}
}

func TestIssuePropagatesSendFailure(t *testing.T) {
	svc, sms, _, _ := newTestService(Config{})
	sms.err = errors.New("provider down")
	if _, err := svc.Issue(context.Background(), IssueInput{Purpose: PurposeSignup, Phone: phone}); err == nil {
		t.Fatal("expected the SMS failure to be returned")
	}
}

func TestIssueValidatesInput(t *testing.T) {
	svc, _, _, _ := newTestService(Config{})
	ctx := context.Background()
	if _, err := svc.Issue(ctx, IssueInput{Purpose: "BOGUS", Phone: phone}); err == nil {
		t.Error("unknown purpose accepted")
	}
	if _, err := svc.Issue(ctx, IssueInput{Purpose: PurposeSignup, Phone: ""}); err == nil {
		t.Error("empty phone accepted")
	}
}

func TestNewServiceRejectsShortKey(t *testing.T) {
	if _, err := NewService(NewMemoryStore(), &fakeSMS{}, Config{HMACKey: []byte("short")}); err == nil {
		t.Error("expected an error for an HMAC key shorter than 32 bytes")
	}
}

// TestNotifySharesLimitsAndNeverVerifies proves a notice (sent instead of a code,
// e.g. "this number already has an account") counts against the same limits and
// returns an id that behaves exactly like a real challenge with a wrong code.
func TestNotifySharesLimitsAndNeverVerifies(t *testing.T) {
	svc, sms, _, _ := newTestService(Config{})
	ctx := context.Background()

	id, err := svc.Notify(ctx, PurposeSignup, phone, "This number already has an account.")
	if err != nil {
		t.Fatalf("notify: %v", err)
	}
	if !strings.HasPrefix(id, "otp_") {
		t.Errorf("id = %q, want an otp_ id indistinguishable from a real one", id)
	}
	if sms.sent[0] != "This number already has an account." {
		t.Errorf("body = %q", sms.sent[0])
	}
	for _, guess := range []string{"000000", "123456", ""} {
		if _, err := svc.Verify(ctx, id, guess); !errors.Is(err, ErrInvalidCode) {
			t.Fatalf("guess %q on a notice: err = %v, want ErrInvalidCode", guess, err)
		}
	}
	// Two more sends reach the 3-per-15-minutes limit.
	_, _ = svc.Notify(ctx, PurposeSignup, phone, "x")
	_, _ = svc.Issue(ctx, IssueInput{Purpose: PurposeSignup, Phone: phone})
	if _, err := svc.Notify(ctx, PurposeSignup, phone, "x"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("4th send: err = %v, want ErrRateLimited", err)
	}
}
