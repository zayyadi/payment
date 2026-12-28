package kyc

import (
	"context"
	"errors"
	"testing"

	"payments/internal/identity"
)

type memStore struct {
	recs []*Verification
}

func (m *memStore) RecordVerification(_ context.Context, v *Verification) error {
	m.recs = append(m.recs, v)
	return nil
}

func seedUser(t *testing.T, users *identity.MemoryStore, id string) {
	t.Helper()
	if err := users.CreateUser(context.Background(), &identity.User{
		ID: id, Handle: "ada", Email: "ada@example.com", Phone: "+2348010000001",
		PasswordHash: "x", KYCTier: 0, KYCStatus: StatusPending,
	}); err != nil {
		t.Fatalf("seed user: %v", err)
	}
}

func newKYCService(t *testing.T) (*Service, *identity.MemoryStore, *memStore) {
	t.Helper()
	users := identity.NewMemoryStore()
	seedUser(t, users, "usr_1")
	store := &memStore{}
	return NewService(users, store, FakeProvider{}), users, store
}

func TestSubmitBVNGrantsTier1AndRecordsLast4(t *testing.T) {
	svc, users, store := newKYCService(t)
	ctx := context.Background()

	u, err := svc.Submit(ctx, SubmitInput{UserID: "usr_1", BVN: "12345678901"})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if u.KYCTier != int(Tier1) || u.KYCStatus != StatusVerified {
		t.Errorf("kyc = (%d, %s), want (%d, VERIFIED)", u.KYCTier, u.KYCStatus, Tier1)
	}
	// The raw BVN must never be stored; only the last four digits.
	if len(store.recs) != 1 {
		t.Fatalf("verifications = %d, want 1", len(store.recs))
	}
	if store.recs[0].IDLast4 != "8901" {
		t.Errorf("id_last4 = %q, want 8901", store.recs[0].IDLast4)
	}
	if store.recs[0].Provider != "fake" {
		t.Errorf("provider = %q, want fake", store.recs[0].Provider)
	}
	// Persisted on the user store too.
	got, _ := users.UserByID(ctx, "usr_1")
	if got.KYCTier != int(Tier1) {
		t.Errorf("persisted tier = %d, want %d", got.KYCTier, Tier1)
	}
}

func TestSubmitBVNAndNINAGrantsTier2(t *testing.T) {
	svc, _, store := newKYCService(t)
	u, err := svc.Submit(context.Background(), SubmitInput{UserID: "usr_1", BVN: "12345678901", NIN: "10987654321"})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if u.KYCTier != int(Tier2) {
		t.Errorf("tier = %d, want %d", u.KYCTier, Tier2)
	}
	if len(store.recs) != 2 {
		t.Errorf("verifications = %d, want 2", len(store.recs))
	}
}

func TestSubmitRejectionKeepsTierAndMarksRejected(t *testing.T) {
	svc, users, _ := newKYCService(t)
	_, err := svc.Submit(context.Background(), SubmitInput{UserID: "usr_1", BVN: "00000000000"})
	if !errors.Is(err, ErrNotVerified) {
		t.Fatalf("err = %v, want ErrNotVerified", err)
	}
	got, _ := users.UserByID(context.Background(), "usr_1")
	if got.KYCTier != 0 || got.KYCStatus != StatusRejected {
		t.Errorf("kyc = (%d, %s), want (0, REJECTED)", got.KYCTier, got.KYCStatus)
	}
}

func TestSubmitValidation(t *testing.T) {
	svc, _, _ := newKYCService(t)
	ctx := context.Background()

	if _, err := svc.Submit(ctx, SubmitInput{UserID: "usr_1"}); !errors.Is(err, ErrNoDocuments) {
		t.Errorf("no docs = %v, want ErrNoDocuments", err)
	}
	_, err := svc.Submit(ctx, SubmitInput{UserID: "usr_1", BVN: "123"})
	var ve ValidationError
	if !errors.As(err, &ve) || ve.Field != "bvn" {
		t.Errorf("bad bvn = %v, want ValidationError(bvn)", err)
	}
}

func TestSubmitDoesNotDowngradeHigherTier(t *testing.T) {
	svc, users, _ := newKYCService(t)
	if err := users.SetKYC(context.Background(), "usr_1", int(Tier3), StatusVerified); err != nil {
		t.Fatalf("seed tier: %v", err)
	}
	u, err := svc.Submit(context.Background(), SubmitInput{UserID: "usr_1", BVN: "12345678901"})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if u.KYCTier != int(Tier3) {
		t.Errorf("tier = %d, want %d (never downgrade)", u.KYCTier, Tier3)
	}
}

func TestDailyLimits(t *testing.T) {
	cases := map[Tier]int64{
		TierUnverified: 0,
		Tier1:          5_000_000,
		Tier2:          50_000_000,
		Tier3:          500_000_000,
	}
	for tier, want := range cases {
		if got := tier.DailyLimit(); got != want {
			t.Errorf("tier %d limit = %d, want %d", tier, got, want)
		}
	}
}
