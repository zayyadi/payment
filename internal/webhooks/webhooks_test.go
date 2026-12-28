package webhooks

import (
	"context"
	"testing"
)

func TestMemoryClaimAndForget(t *testing.T) {
	m := NewMemory()
	ctx := context.Background()

	first, err := m.Claim(ctx, "charge:123")
	if err != nil || !first {
		t.Fatalf("first claim = %v, %v; want true, nil", first, err)
	}
	again, err := m.Claim(ctx, "charge:123")
	if err != nil || again {
		t.Fatalf("second claim = %v, %v; want false, nil", again, err)
	}
	if err := m.Forget(ctx, "charge:123"); err != nil {
		t.Fatalf("forget: %v", err)
	}
	retry, err := m.Claim(ctx, "charge:123")
	if err != nil || !retry {
		t.Fatalf("claim after forget = %v, %v; want true, nil", retry, err)
	}
}
