package kyc

import (
	"context"
	"errors"
	"testing"
	"time"

	"payments/internal/identity"
	"payments/internal/payments"
)

type fakeUsers struct {
	user   *identity.User
	wallet string
}

func (f fakeUsers) UserByID(context.Context, string) (*identity.User, error) { return f.user, nil }

func (f fakeUsers) WalletStatus(context.Context, string) (string, error) {
	if f.wallet == "" {
		return "ACTIVE", nil
	}
	return f.wallet, nil
}

type fakeUsage struct {
	used  int64
	since time.Time
}

func (f *fakeUsage) DailyUsage(_ context.Context, _ string, since time.Time) (int64, error) {
	f.since = since
	return f.used, nil
}

func TestGateRejectsUnverified(t *testing.T) {
	g := NewGate(fakeUsers{user: &identity.User{ID: "u", KYCTier: 0}}, &fakeUsage{})
	err := g.Authorize(context.Background(), "u", payments.KindTransfer, 100)
	if !errors.Is(err, payments.ErrKYCRequired) {
		t.Fatalf("err = %v, want ErrKYCRequired", err)
	}
}

func TestGateRejectsFrozenWallet(t *testing.T) {
	g := NewGate(fakeUsers{user: &identity.User{ID: "u", KYCTier: 2}, wallet: "FROZEN"}, &fakeUsage{})
	err := g.Authorize(context.Background(), "u", payments.KindWithdrawal, 100)
	if !errors.Is(err, payments.ErrWalletFrozen) {
		t.Fatalf("err = %v, want ErrWalletFrozen", err)
	}
}

func TestGateEnforcesDailyLimit(t *testing.T) {
	users := fakeUsers{user: &identity.User{ID: "u", KYCTier: int(Tier1)}}
	usage := &fakeUsage{used: 4_000_000}
	g := NewGate(users, usage)
	ctx := context.Background()

	if err := g.Authorize(ctx, "u", payments.KindTopUp, 1_000_000); err != nil {
		t.Errorf("at the limit should be allowed: %v", err)
	}
	if err := g.Authorize(ctx, "u", payments.KindTopUp, 1_000_001); !errors.Is(err, payments.ErrLimitExceeded) {
		t.Errorf("over the limit = %v, want ErrLimitExceeded", err)
	}
}

func TestGateQueriesUsageFromWATDayStart(t *testing.T) {
	users := fakeUsers{user: &identity.User{ID: "u", KYCTier: int(Tier2)}}
	usage := &fakeUsage{}
	g := NewGate(users, usage)
	// 2026-12-11 15:00 UTC is 16:00 WAT; the day starts at 00:00 WAT = 23:00
	// UTC on 2026-12-10.
	g.now = func() time.Time { return time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC) }

	if err := g.Authorize(context.Background(), "u", payments.KindTransfer, 1); err != nil {
		t.Fatalf("authorize: %v", err)
	}
	want := time.Date(2026, 12, 10, 23, 0, 0, 0, time.UTC)
	if !usage.since.Equal(want) {
		t.Errorf("since = %s, want %s (00:00 WAT)", usage.since, want)
	}
}
