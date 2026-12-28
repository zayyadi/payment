package kyc

import (
	"context"
	"database/sql"
	"fmt"
)

// SQLStore is the PostgreSQL implementation of Store.
type SQLStore struct {
	db *sql.DB
}

// NewSQLStore wraps a database handle.
func NewSQLStore(db *sql.DB) *SQLStore { return &SQLStore{db: db} }

// RecordVerification appends one audited document check. It stores only the last
// four digits of the document number.
func (s *SQLStore) RecordVerification(ctx context.Context, v *Verification) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO kyc_verifications
			(id, user_id, id_type, id_last4, provider, provider_ref, status, tier, reason, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		v.ID, v.UserID, string(v.IDType), v.IDLast4, v.Provider,
		v.ProviderRef, v.Status, v.Tier, v.Reason, v.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("kyc: record verification %s: %w", v.ID, err)
	}
	return nil
}
