package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"time"

	"payments/migrations"
)

// migrateLockKey is the Postgres advisory-lock key that serialises migrations
// across instances starting at the same time.
const migrateLockKey int64 = 0x4d494752415445 // "MIGRATE"

const createMigrationsTable = `
CREATE TABLE IF NOT EXISTS schema_migrations (
	version    text PRIMARY KEY,
	applied_at timestamptz NOT NULL DEFAULT now(),
	checksum   text NOT NULL DEFAULT ''
);`

// Migrate applies every embedded migration that has not yet been recorded in
// schema_migrations, in lexicographic order. Each migration runs in its own
// transaction, so a failure leaves previously-applied migrations intact. The
// checksum of each applied file is recorded; editing an already-applied
// migration is rejected.
func Migrate(ctx context.Context, database *sql.DB) error {
	// Serialise concurrent migrations: hold a session-level advisory lock on a
	// dedicated connection for the whole run. Closing the connection releases it.
	conn, err := database.Conn(ctx)
	if err != nil {
		return fmt.Errorf("db: migration lock connection: %w", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, migrateLockKey); err != nil {
		return fmt.Errorf("db: acquire migration lock: %w", err)
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = conn.ExecContext(unlockCtx, `SELECT pg_advisory_unlock($1)`, migrateLockKey)
	}()

	if _, err := database.ExecContext(ctx, createMigrationsTable); err != nil {
		return fmt.Errorf("db: create schema_migrations: %w", err)
	}
	// Existing installs created before checksums existed.
	if _, err := database.ExecContext(ctx,
		`ALTER TABLE schema_migrations ADD COLUMN IF NOT EXISTS checksum text NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("db: ensure checksum column: %w", err)
	}

	entries, err := migrations.FS.ReadDir(".")
	if err != nil {
		return fmt.Errorf("db: read migrations: %w", err)
	}

	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	for _, name := range names {
		body, err := migrations.FS.ReadFile(name)
		if err != nil {
			return fmt.Errorf("db: read %s: %w", name, err)
		}
		sum := checksum(body)

		applied, stored, err := migrationState(ctx, database, name)
		if err != nil {
			return err
		}
		if applied {
			if stored == "" {
				// Backfill checksum for rows applied before checksums were recorded.
				if _, err := database.ExecContext(ctx,
					`UPDATE schema_migrations SET checksum = $2 WHERE version = $1`, name, sum); err != nil {
					return fmt.Errorf("db: backfill checksum %s: %w", name, err)
				}
			} else if stored != sum {
				return fmt.Errorf("db: migration %s was modified after it was applied (checksum mismatch)", name)
			}
			continue
		}
		if err := applyMigration(ctx, database, name, string(body), sum); err != nil {
			return err
		}
	}
	return nil
}

func migrationState(ctx context.Context, database *sql.DB, version string) (applied bool, checksum string, err error) {
	err = database.QueryRowContext(ctx,
		`SELECT checksum FROM schema_migrations WHERE version = $1`, version,
	).Scan(&checksum)
	if errors.Is(err, sql.ErrNoRows) {
		return false, "", nil
	}
	if err != nil {
		return false, "", fmt.Errorf("db: check migration %s: %w", version, err)
	}
	return true, checksum, nil
}

func applyMigration(ctx context.Context, database *sql.DB, version, body, checksum string) error {
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("db: begin migration %s: %w", version, err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, body); err != nil {
		return fmt.Errorf("db: exec migration %s: %w", version, err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO schema_migrations (version, checksum) VALUES ($1, $2)`, version, checksum,
	); err != nil {
		return fmt.Errorf("db: record migration %s: %w", version, err)
	}
	return tx.Commit()
}

func checksum(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}
