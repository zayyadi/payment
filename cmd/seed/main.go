// Command seed creates demo users (optionally KYC-verified and funded) for local
// development. It is safe to run more than once: existing users are reused.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"payments/internal/identity"
	"payments/internal/ledger"
	"payments/internal/payments"
	"payments/internal/platform/config"
	"payments/internal/platform/db"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
}

func run() error {
	password := flag.String("password", "password123", "password for seeded users")
	tier := flag.Int("tier", 2, "KYC tier to grant (0-3)")
	fund := flag.Int64("fund", 100000, "kobo credited to each user's wallet (0 = none)")
	handlesFlag := flag.String("handles", "ada,chidi,ngozi", "comma-separated handles")
	flag.Parse()

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		return err
	}

	users := identity.NewSQLStore(pool)
	svc := identity.NewService(users)
	books := ledger.New(ledger.NewSQLStore(pool))
	accounts := payments.NewSQLAccountResolver(pool)
	settlement, err := accounts.PSPSettlement(ctx)
	if err != nil {
		return err
	}

	type row struct {
		handle, id, email string
		balance           int64
		tier              int
	}
	var rows []row

	for _, raw := range strings.Split(*handlesFlag, ",") {
		handle := strings.TrimSpace(strings.ToLower(raw))
		if handle == "" {
			continue
		}
		u, err := users.UserByHandle(ctx, handle)
		if errors.Is(err, identity.ErrNotFound) {
			u, _, err = svc.Register(ctx, identity.RegisterInput{
				Handle:   handle,
				Email:    handle + "@example.com",
				Phone:    phoneFor(handle),
				Password: *password,
			})
		}
		if err != nil {
			return fmt.Errorf("seed %s: %w", handle, err)
		}
		if *tier >= 1 && *tier <= 3 && u.KYCTier != *tier {
			if err := users.SetKYC(ctx, u.ID, *tier, "VERIFIED"); err != nil {
				return err
			}
			u.KYCTier = *tier
		}
		acct, err := accounts.UserWallet(ctx, u.ID)
		if err != nil {
			return err
		}
		if *fund > 0 {
			bal, err := books.Balance(ctx, acct)
			if err != nil {
				return err
			}
			if bal == 0 {
				if _, err := books.Transfer(ctx, settlement, acct, *fund, "seed-fund-"+u.ID); err != nil {
					return err
				}
			}
		}
		bal, err := books.Balance(ctx, acct)
		if err != nil {
			return err
		}
		rows = append(rows, row{handle, u.ID, u.Email, bal, u.KYCTier})
	}

	fmt.Printf("seeded %d user(s), password %q\n\n", len(rows), *password)
	fmt.Printf("%-8s %-36s %-24s %10s %5s\n", "HANDLE", "USER_ID", "EMAIL", "BALANCE", "TIER")
	for _, r := range rows {
		fmt.Printf("%-8s %-36s %-24s %10d %5d\n", r.handle, r.id, r.email, r.balance, r.tier)
	}
	fmt.Println("\nTip: put a user id in ADMIN_USER_IDS and restart the server to make it an admin.")
	return nil
}

// phoneFor derives a stable Nigerian-style phone number from a handle.
func phoneFor(handle string) string {
	sum := 0
	for _, r := range handle {
		sum = (sum*31 + int(r)) % 100000
	}
	return fmt.Sprintf("+23480100%05d", sum)
}
