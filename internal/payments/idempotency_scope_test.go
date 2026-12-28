package payments

import (
	"context"
	"testing"

	"payments/internal/payments/psp"
)

// TestIdempotencyKeyIsScopedToUser proves that two users who happen to send the
// same Idempotency-Key each get their own payment. Before the fix, the second
// user received the first user's payment (and its details) back, and their own
// transfer silently never happened.
func TestIdempotencyKeyIsScopedToUser(t *testing.T) {
	store := newMemPaymentStore()
	svc, books := newTestService(store, &fakePSP{}, &capturingRecorder{})
	ctx := context.Background()

	for _, acct := range []string{"acct_alice", "acct_bob"} {
		if _, err := books.Transfer(ctx, "acct_settlement", acct, 10_000, "fund-"+acct); err != nil {
			t.Fatalf("fund %s: %v", acct, err)
		}
	}

	alicePay, err := svc.Transfer(ctx, TransferInput{
		SenderUserID: "alice", RecipientUserID: "carol", Amount: 1_000, IdempotencyKey: "shared-key",
	})
	if err != nil {
		t.Fatalf("alice transfer: %v", err)
	}
	bobPay, err := svc.Transfer(ctx, TransferInput{
		SenderUserID: "bob", RecipientUserID: "carol", Amount: 2_500, IdempotencyKey: "shared-key",
	})
	if err != nil {
		t.Fatalf("bob transfer: %v", err)
	}

	if bobPay.ID == alicePay.ID {
		t.Fatalf("bob got alice's payment %s back for a reused key", alicePay.ID)
	}
	if bobPay.UserID != "bob" || bobPay.Amount != 2_500 {
		t.Errorf("bob's payment = user %q amount %d, want bob 2500", bobPay.UserID, bobPay.Amount)
	}
	bal, err := books.Balance(ctx, "acct_bob")
	if err != nil {
		t.Fatalf("bob balance: %v", err)
	}
	if bal != 7_500 {
		t.Errorf("bob balance = %d, want 7500 (his transfer must actually run)", bal)
	}
}

// TestIdempotencyKeyIsScopedToKind proves that one user reusing a key on a
// different kind of payment gets a new payment of that kind, not the earlier
// payment of another kind.
func TestIdempotencyKeyIsScopedToKind(t *testing.T) {
	store := newMemPaymentStore()
	client := &fakePSP{chargeResult: psp.ChargeResult{Status: psp.StatusSucceeded, ProviderRef: "ch_1"}}
	svc, books := newTestService(store, client, &capturingRecorder{})
	ctx := context.Background()

	if _, err := books.Transfer(ctx, "acct_settlement", "acct_alice", 10_000, "fund"); err != nil {
		t.Fatalf("fund: %v", err)
	}
	transfer, err := svc.Transfer(ctx, TransferInput{
		SenderUserID: "alice", RecipientUserID: "carol", Amount: 1_000, IdempotencyKey: "k",
	})
	if err != nil {
		t.Fatalf("transfer: %v", err)
	}
	topUp, err := svc.TopUp(ctx, TopUpInput{UserID: "alice", Amount: 3_000, Channel: psp.ChannelCard, IdempotencyKey: "k"})
	if err != nil {
		t.Fatalf("top-up: %v", err)
	}
	if topUp.ID == transfer.ID || topUp.Kind != KindTopUp {
		t.Fatalf("top-up returned payment %s of kind %s, want a new TOPUP", topUp.ID, topUp.Kind)
	}
	if client.chargeCalls != 1 {
		t.Errorf("charge calls = %d, want 1", client.chargeCalls)
	}
}

// TestIdempotencyKeyReplaysForSameUserAndKind guards the behaviour the fix must
// keep: the same user retrying the same kind with the same key gets the
// original payment back and nothing moves twice.
func TestIdempotencyKeyReplaysForSameUserAndKind(t *testing.T) {
	store := newMemPaymentStore()
	svc, books := newTestService(store, &fakePSP{}, &capturingRecorder{})
	ctx := context.Background()

	if _, err := books.Transfer(ctx, "acct_settlement", "acct_alice", 10_000, "fund"); err != nil {
		t.Fatalf("fund: %v", err)
	}
	in := TransferInput{SenderUserID: "alice", RecipientUserID: "carol", Amount: 1_000, IdempotencyKey: "retry"}
	first, err := svc.Transfer(ctx, in)
	if err != nil {
		t.Fatalf("first: %v", err)
	}
	second, err := svc.Transfer(ctx, in)
	if err != nil {
		t.Fatalf("second: %v", err)
	}
	if second.ID != first.ID {
		t.Errorf("retry returned %s, want original %s", second.ID, first.ID)
	}
	bal, _ := books.Balance(ctx, "acct_alice")
	if bal != 9_000 {
		t.Errorf("alice balance = %d, want 9000 (debited once)", bal)
	}
}
