package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"payments/internal/platform/db"
)

// SQLStore is the PostgreSQL-backed Store. Appends run in a single transaction
// so entries and their parent are always consistent.
type SQLStore struct {
	db *sql.DB
}

// NewSQLStore wraps a database handle.
func NewSQLStore(db *sql.DB) *SQLStore { return &SQLStore{db: db} }

// AppendTransaction inserts the transaction and all of its entries atomically.
func (s *SQLStore) AppendTransaction(ctx context.Context, t *Transaction) error {
	if err := t.Validate(); err != nil {
		return err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("ledger: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := s.AppendTransactionTx(ctx, tx, t); err != nil {
		return err
	}
	return tx.Commit()
}

// AppendTransactionTx inserts the transaction and its entries using an existing
// transaction, so the ledger movement can be committed together with the
// payment row and its outbox event (AGENTS.md golden rule #5).
func (s *SQLStore) AppendTransactionTx(ctx context.Context, q db.Querier, t *Transaction) error {
	if err := t.Validate(); err != nil {
		return err
	}
	return insertTransaction(ctx, q, t)
}

// AppendTransactionGuarded inserts the transaction only when debitAccount can
// cover it. It takes a row lock on the account (SELECT ... FOR NO KEY UPDATE) before
// computing the balance, so concurrent guarded debits on the same account are
// serialised and cannot overdraw it. Only the debit account is locked, which
// keeps two-way transfers free of deadlocks.
func (s *SQLStore) AppendTransactionGuarded(ctx context.Context, t *Transaction, debitAccount string) error {
	if err := t.Validate(); err != nil {
		return err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("ledger: begin guarded: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := s.AppendTransactionGuardedTx(ctx, tx, t, debitAccount); err != nil {
		return err
	}
	return tx.Commit()
}

// AppendTransactionGuardedTx is AppendTransactionGuarded using an existing
// transaction. The row lock is held until the caller commits, so enlist it in
// the same transaction as the payment row to make the reservation atomic.
func (s *SQLStore) AppendTransactionGuardedTx(ctx context.Context, q db.Querier, t *Transaction, debitAccount string) error {
	if err := t.Validate(); err != nil {
		return err
	}

	// Lock the account row so a concurrent guarded debit on the same account
	// waits until this transaction commits or rolls back. NO KEY matters: inserting
	// an entry takes a foreign-key lock on its account row, which a plain FOR
	// UPDATE blocks, so two users paying each other would deadlock.
	var lockedID string
	err := q.QueryRowContext(ctx,
		`SELECT id FROM ledger_accounts WHERE id = $1 FOR NO KEY UPDATE`, debitAccount).Scan(&lockedID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("ledger: lock account %s: %w", debitAccount, err)
	}

	var balance int64
	if err := q.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(CASE WHEN direction = 'credit' THEN amount ELSE -amount END), 0)
		FROM ledger_entries
		WHERE account_id = $1`, debitAccount).Scan(&balance); err != nil {
		return fmt.Errorf("ledger: guarded balance %s: %w", debitAccount, err)
	}

	var debit int64
	for _, e := range t.Entries {
		if e.AccountID == debitAccount && e.Direction == Debit {
			debit += e.Amount
		}
	}
	if balance-debit < 0 {
		return ErrInsufficientFunds
	}

	return insertTransaction(ctx, q, t)
}

// Balance sums credits minus debits for an account.
func (s *SQLStore) Balance(ctx context.Context, accountID string) (int64, error) {
	var balance int64
	err := s.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(CASE WHEN direction = 'credit' THEN amount ELSE -amount END), 0)
		FROM ledger_entries
		WHERE account_id = $1`, accountID).Scan(&balance)
	if err != nil {
		return 0, fmt.Errorf("ledger: balance %s: %w", accountID, err)
	}
	return balance, nil
}

// TransactionByReference loads the most recently posted transaction with the
// given business reference, together with its entries.
func (s *SQLStore) TransactionByReference(ctx context.Context, reference string) (*Transaction, error) {
	return s.TransactionByReferenceTx(ctx, s.db, reference)
}

// TransactionByReferenceTx is TransactionByReference using an existing
// transaction, so a compensating reversal reads its original from the same
// snapshot that will write the reversal.
func (s *SQLStore) TransactionByReferenceTx(ctx context.Context, q db.Querier, reference string) (*Transaction, error) {
	var (
		t        Transaction
		reversal sql.NullString
		desc     sql.NullString
	)
	err := q.QueryRowContext(ctx, `
		SELECT id, reference, reversal_of, description, created_at
		FROM ledger_transactions
		WHERE reference = $1
		ORDER BY created_at DESC, id DESC
		LIMIT 1`, reference).
		Scan(&t.ID, &t.Reference, &reversal, &desc, &t.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", ErrTransactionNotFound, reference)
	}
	if err != nil {
		return nil, fmt.Errorf("ledger: load transaction %s: %w", reference, err)
	}
	t.ReversalOf = reversal.String
	t.Description = desc.String

	rows, err := q.QueryContext(ctx, `
		SELECT account_id, direction, amount
		FROM ledger_entries
		WHERE transaction_id = $1
		ORDER BY id`, t.ID)
	if err != nil {
		return nil, fmt.Errorf("ledger: load entries %s: %w", t.ID, err)
	}
	defer rows.Close()

	for rows.Next() {
		var (
			e         Entry
			direction string
		)
		if err := rows.Scan(&e.AccountID, &direction, &e.Amount); err != nil {
			return nil, fmt.Errorf("ledger: scan entry of %s: %w", t.ID, err)
		}
		e.Direction = Direction(direction)
		t.Entries = append(t.Entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ledger: iterate entries %s: %w", t.ID, err)
	}
	return &t, nil
}

// insertTransaction writes the parent row and every entry using the caller's
// querier (a pool or a transaction) so the two append variants share exactly
// one insert path.
func insertTransaction(ctx context.Context, q db.Querier, t *Transaction) error {
	var reversalOf any
	if t.ReversalOf != "" {
		reversalOf = t.ReversalOf
	}

	if _, err := q.ExecContext(ctx,
		`INSERT INTO ledger_transactions (id, reference, reversal_of, description, created_at)
		 VALUES ($1, $2, $3, $4, $5)`,
		t.ID, t.Reference, reversalOf, t.Description, t.CreatedAt,
	); err != nil {
		return fmt.Errorf("ledger: insert transaction: %w", err)
	}

	stmt, err := q.PrepareContext(ctx,
		`INSERT INTO ledger_entries (transaction_id, account_id, direction, amount, created_at)
		 VALUES ($1, $2, $3, $4, $5)`)
	if err != nil {
		return fmt.Errorf("ledger: prepare entry: %w", err)
	}
	defer stmt.Close()

	for _, e := range t.Entries {
		if _, err := stmt.ExecContext(ctx, t.ID, e.AccountID, string(e.Direction), e.Amount, t.CreatedAt); err != nil {
			return fmt.Errorf("ledger: insert entry for %s: %w", e.AccountID, err)
		}
	}
	return nil
}

// UnbalancedTransactions finds transactions whose debits do not equal their
// credits. The DB CHECK constraints cannot express this, so the checker owns it.
func (s *SQLStore) UnbalancedTransactions(ctx context.Context, limit int) ([]UnbalancedTransaction, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT t.id, t.reference,
		       COALESCE(SUM(CASE WHEN e.direction = 'debit' THEN e.amount ELSE 0 END), 0)
		     - COALESCE(SUM(CASE WHEN e.direction = 'credit' THEN e.amount ELSE 0 END), 0) AS imbalance
		FROM ledger_transactions t
		JOIN ledger_entries e ON e.transaction_id = t.id
		GROUP BY t.id, t.reference
		HAVING COALESCE(SUM(CASE WHEN e.direction = 'debit' THEN e.amount ELSE 0 END), 0)
		    <> COALESCE(SUM(CASE WHEN e.direction = 'credit' THEN e.amount ELSE 0 END), 0)
		LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("ledger: query unbalanced: %w", err)
	}
	defer rows.Close()

	var out []UnbalancedTransaction
	for rows.Next() {
		var u UnbalancedTransaction
		if err := rows.Scan(&u.ID, &u.Reference, &u.Imbalance); err != nil {
			return nil, fmt.Errorf("ledger: scan unbalanced: %w", err)
		}
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ledger: iterate unbalanced: %w", err)
	}
	return out, nil
}

// LedgerTotals returns counts and the signed net position of every entry.
func (s *SQLStore) LedgerTotals(ctx context.Context) (LedgerTotals, error) {
	var totals LedgerTotals
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*),
		       COALESCE(SUM(CASE WHEN direction = 'credit' THEN amount ELSE -amount END), 0)
		FROM ledger_entries`).Scan(&totals.Entries, &totals.NetMinor)
	if err != nil {
		return LedgerTotals{}, fmt.Errorf("ledger: totals: %w", err)
	}
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ledger_transactions`).Scan(&totals.Transactions)
	if err != nil {
		return LedgerTotals{}, fmt.Errorf("ledger: transaction count: %w", err)
	}
	return totals, nil
}
