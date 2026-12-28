// Command migrate applies the embedded SQL migrations and exits.
//
// Usage:
//
//	DATABASE_URL=postgres://... go run ./cmd/migrate
//
// It shares the exact migration runner used by the server at startup.
package main

import (
	"context"
	"fmt"
	"os"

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
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	ctx := context.Background()
	database, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer database.Close()

	if err := db.Migrate(ctx, database); err != nil {
		return err
	}
	fmt.Println("migrations applied")
	return nil
}
