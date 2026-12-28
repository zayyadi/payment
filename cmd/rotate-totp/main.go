// Command rotate-totp re-encrypts every stored TOTP secret with the current
// TOTP_ENCRYPTION_KEY.
//
// Rotation steps:
//  1. Set TOTP_ENCRYPTION_KEY to the new key and TOTP_ENCRYPTION_KEY_PREVIOUS to
//     the old key, then restart the server (old secrets still decrypt).
//  2. Run this command (make rotate-totp) to re-encrypt all secrets with the new key.
//  3. Remove TOTP_ENCRYPTION_KEY_PREVIOUS and restart again.
package main

import (
	"context"
	"fmt"
	"os"

	"payments/internal/identity"
	"payments/internal/platform/config"
	"payments/internal/platform/db"
	"payments/internal/secrets"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	primary := secrets.DevKey()
	if cfg.TOTPEncryptionKey != "" {
		if primary, err = secrets.ParseKey(cfg.TOTPEncryptionKey); err != nil {
			return fmt.Errorf("config: TOTP_ENCRYPTION_KEY: %w", err)
		}
	}
	var previous [][]byte
	for _, s := range cfg.TOTPEncryptionKeyPrevious {
		k, kerr := secrets.ParseKey(s)
		if kerr != nil {
			return fmt.Errorf("config: TOTP_ENCRYPTION_KEY_PREVIOUS: %w", kerr)
		}
		previous = append(previous, k)
	}
	box, err := secrets.NewBoxRing(primary, previous...)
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

	store := identity.NewSQLStore(pool, box)
	users, err := store.ListUsers(ctx)
	if err != nil {
		return err
	}
	rotated := 0
	for _, u := range users {
		if u.TOTPSecret == "" {
			continue
		}
		if err := store.SetTOTP(ctx, u.ID, u.TOTPSecret, u.TOTPEnabled); err != nil {
			return fmt.Errorf("re-encrypt %s: %w", u.ID, err)
		}
		rotated++
	}
	fmt.Printf("re-encrypted %d TOTP secret(s) with the current key\n", rotated)
	return nil
}
