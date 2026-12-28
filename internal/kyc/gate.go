package kyc

import (
	"context"
	"time"

	"payments/internal/identity"
	"payments/internal/payments"
)

// UserReader is the identity surface the gate needs.
type UserReader interface {
	UserByID(ctx context.Context, id string) (*identity.User, error)
	WalletStatus(ctx context.Context, userID string) (string, error)
}

// UsageReader reports how much a user has already moved today.
type UsageReader interface {
	DailyUsage(ctx context.Context, userID string, since time.Time) (int64, error)
}

// Gate enforces KYC tier limits and wallet freeze before money moves. It
// implements payments.Gate, so payments depends only on its own interface.
type Gate struct {
	users UserReader
	usage UsageReader
	now   func() time.Time
}

// NewGate wires the policy gate.
func NewGate(users UserReader, usage UsageReader) *Gate {
	return &Gate{users: users, usage: usage, now: time.Now}
}

// Authorize rejects the movement when the wallet is frozen, the user is
// unverified (tier 0), or the amount would push the user past their tier's daily
// limit. Today is measured in WAT (Africa/Lagos, UTC+1, no DST).
func (g *Gate) Authorize(ctx context.Context, userID string, _ payments.Kind, amount int64) error {
	if amount <= 0 {
		return nil
	}

	status, err := g.users.WalletStatus(ctx, userID)
	if err != nil {
		return err
	}
	if status == "FROZEN" {
		return payments.ErrWalletFrozen
	}

	u, err := g.users.UserByID(ctx, userID)
	if err != nil {
		return err
	}
	limit := Tier(u.KYCTier).DailyLimit()
	if limit <= 0 {
		return payments.ErrKYCRequired
	}

	used, err := g.usage.DailyUsage(ctx, userID, startOfDayWAT(g.now()))
	if err != nil {
		return err
	}
	if used+amount > limit {
		return payments.ErrLimitExceeded
	}
	return nil
}

// wat is Nigeria time (WAT = UTC+1); Nigeria does not observe DST, so a fixed
// zone avoids depending on the tzdata package in the runtime image.
var wat = time.FixedZone("WAT", 60*60)

// startOfDayWAT returns 00:00 WAT of now's calendar day.
func startOfDayWAT(now time.Time) time.Time {
	n := now.In(wat)
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, wat)
}
