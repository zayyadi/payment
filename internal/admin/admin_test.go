package admin

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"payments/internal/audit"
	"payments/internal/identity"
	"payments/internal/payments"
	"payments/internal/platform/db"
	"payments/internal/totp"
)

type fakeWallets struct {
	user        *identity.User
	set         string
	kycTier     int
	kycStat     string
	totpSecret  string
	totpEnabled bool
}

func (f *fakeWallets) SetKYC(_ context.Context, _ string, tier int, status string) error {
	f.kycTier = tier
	f.kycStat = status
	return nil
}

func (f *fakeWallets) SetTOTP(_ context.Context, _ string, secret string, enabled bool) error {
	f.totpSecret = secret
	f.totpEnabled = enabled
	if f.user != nil {
		f.user.TOTPSecret = secret
		f.user.TOTPEnabled = enabled
	}
	return nil
}

func (f *fakeWallets) UserByID(context.Context, string) (*identity.User, error) {
	if f.user == nil {
		return nil, identity.ErrNotFound
	}
	return f.user, nil
}
func (f *fakeWallets) WalletStatus(context.Context, string) (string, error) { return "ACTIVE", nil }
func (f *fakeWallets) SetWalletStatus(_ context.Context, _ string, status string) error {
	f.set = status
	return nil
}

type fakeAudit struct{ entries []audit.Entry }

func (f *fakeAudit) Record(_ context.Context, e audit.Entry) (audit.Entry, error) {
	f.entries = append(f.entries, e)
	return e, nil
}
func (f *fakeAudit) RecordWith(_ context.Context, _ db.Querier, e audit.Entry) (audit.Entry, error) {
	f.entries = append(f.entries, e)
	return e, nil
}
func (f *fakeAudit) List(context.Context, int) ([]audit.Entry, error) { return f.entries, nil }
func (f *fakeAudit) Verify(context.Context) error                     { return nil }

type fakePayments struct{ p *payments.Payment }

func (f *fakePayments) Get(context.Context, string) (*payments.Payment, error) {
	if f.p == nil {
		return nil, payments.ErrNotFound
	}
	return f.p, nil
}

func newServiceForTest(p *payments.Payment) (*Service, *fakeWallets, *fakeAudit) {
	w := &fakeWallets{user: &identity.User{ID: "usr_1", Email: "admin@example.com"}}
	a := &fakeAudit{}
	return NewService(&fakePayments{p: p}, nil, nil, nil, a, w), w, a
}

func TestEnrollAndConfirmTOTP(t *testing.T) {
	svc, wallets, _ := newServiceForTest(nil)
	ctx := context.Background()

	secret, uri, err := svc.EnrollTOTP(ctx, "usr_1")
	if err != nil {
		t.Fatalf("enroll: %v", err)
	}
	if secret == "" || !strings.Contains(uri, "otpauth://totp/") {
		t.Fatalf("secret=%q uri=%q", secret, uri)
	}
	if wallets.totpEnabled {
		t.Error("2FA should not be enabled before confirming a code")
	}

	code, err := totp.Code(secret, time.Now())
	if err != nil {
		t.Fatalf("code: %v", err)
	}
	if err := svc.ConfirmTOTP(ctx, "usr_1", code); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	if !wallets.totpEnabled {
		t.Error("2FA should be enabled after confirming a valid code")
	}

	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	if err := svc.ConfirmTOTP(ctx, "usr_1", wrong); !errors.Is(err, ErrInvalidTOTP) {
		t.Errorf("wrong code err = %v, want ErrInvalidTOTP", err)
	}
}

func TestFreezeWalletSetsStatusAndAudits(t *testing.T) {
	svc, wallets, aud := newServiceForTest(nil)
	if err := svc.FreezeWallet(context.Background(), "admin_1", "usr_1", "fraud review"); err != nil {
		t.Fatalf("freeze: %v", err)
	}
	if wallets.set != "FROZEN" {
		t.Errorf("wallet status = %q, want FROZEN", wallets.set)
	}
	if len(aud.entries) != 1 {
		t.Fatalf("audit entries = %d, want 1", len(aud.entries))
	}
	if aud.entries[0].Action != "wallet.freeze" || aud.entries[0].Actor != "admin_1" {
		t.Errorf("audit entry = %+v, want wallet.freeze by admin_1", aud.entries[0])
	}
}

func TestUnfreezeWalletSetsActive(t *testing.T) {
	svc, wallets, _ := newServiceForTest(nil)
	if err := svc.UnfreezeWallet(context.Background(), "admin_1", "usr_1", "cleared"); err != nil {
		t.Fatalf("unfreeze: %v", err)
	}
	if wallets.set != "ACTIVE" {
		t.Errorf("wallet status = %q, want ACTIVE", wallets.set)
	}
}

func TestFreezeUnknownUser(t *testing.T) {
	svc := NewService(&fakePayments{}, nil, nil, nil, &fakeAudit{}, &fakeWallets{})
	err := svc.FreezeWallet(context.Background(), "admin_1", "ghost", "x")
	if !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestReversePaymentRejectsNonSucceeded(t *testing.T) {
	svc, _, _ := newServiceForTest(&payments.Payment{ID: "pay_1", Kind: payments.KindTransfer, State: payments.StatePending})
	_, err := svc.ReversePayment(context.Background(), "admin_1", "pay_1", "x")
	if !errors.Is(err, ErrNotReversible) {
		t.Fatalf("err = %v, want ErrNotReversible", err)
	}
}

func TestReversePaymentRejectsWithdrawal(t *testing.T) {
	svc, _, _ := newServiceForTest(&payments.Payment{ID: "pay_2", Kind: payments.KindWithdrawal, State: payments.StateSucceeded})
	_, err := svc.ReversePayment(context.Background(), "admin_1", "pay_2", "x")
	if !errors.Is(err, ErrNotReversible) {
		t.Fatalf("err = %v, want ErrNotReversible for a withdrawal", err)
	}
}
