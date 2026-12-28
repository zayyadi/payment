package payments

import (
	"context"
	"database/sql"
	"fmt"
)

// Ledger account codes used by the SQL account resolver.
const (
	CodeUserWallet    = "USER_WALLET"
	CodePSPSettlement = "PSP_SETTLEMENT"
	SystemOwnerID     = "system"
)

// SQLAccountResolver maps users and system roles to ledger accounts, creating
// the account on first use. Account creation is idempotent via a unique index.
type SQLAccountResolver struct {
	db *sql.DB
}

// NewSQLAccountResolver wraps a database handle.
func NewSQLAccountResolver(db *sql.DB) *SQLAccountResolver {
	return &SQLAccountResolver{db: db}
}

// UserWallet returns the ledger account id for a user's NGN wallet.
func (r *SQLAccountResolver) UserWallet(ctx context.Context, userID string) (string, error) {
	return r.ensure(ctx, "user", userID, CodeUserWallet)
}

// PSPSettlement returns the shared system account that fronts PSP movements.
func (r *SQLAccountResolver) PSPSettlement(ctx context.Context) (string, error) {
	return r.ensure(ctx, "system", SystemOwnerID, CodePSPSettlement)
}

// ensure inserts the account if absent and returns its id. The CTE form makes
// the operation safe under concurrency: DO NOTHING + a fallback SELECT.
func (r *SQLAccountResolver) ensure(ctx context.Context, ownerType, ownerID, code string) (string, error) {
	newID := "acct_" + randomHex()
	var id string
	err := r.db.QueryRowContext(ctx, `
		WITH ins AS (
			INSERT INTO ledger_accounts (id, owner_type, owner_id, code, currency)
			VALUES ($1, $2, $3, $4, 'NGN')
			ON CONFLICT (owner_type, owner_id, code) DO NOTHING
			RETURNING id
		)
		SELECT id FROM ins
		UNION ALL
		SELECT id FROM ledger_accounts
		WHERE owner_type = $2 AND owner_id = $3 AND code = $4
		LIMIT 1`,
		newID, ownerType, ownerID, code,
	).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("payments: resolve account %s/%s/%s: %w", ownerType, ownerID, code, err)
	}
	return id, nil
}
