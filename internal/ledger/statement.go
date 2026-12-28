package ledger

import (
	"context"
	"fmt"
	"time"
)

// Statement pagination bounds (AGENTS.md §4.7: default 50, max 200).
const (
	StatementDefaultLimit = 50
	StatementMaxLimit     = 200
)

// StatementLine is one posted entry belonging to an account, joined with its
// parent transaction so a reader can render a statement. EntryID is the
// stable, monotonically increasing cursor for pagination.
type StatementLine struct {
	EntryID       int64
	TransactionID string
	Reference     string
	Direction     Direction
	Amount        int64
	CreatedAt     time.Time
}

// Statement returns every entry for an account within [from, to), ordered by
// insertion. The sum of signed amounts equals the change in balance over the
// window; summing all windows yields the current balance.
func (s *SQLStore) Statement(ctx context.Context, accountID string, from, to time.Time) ([]StatementLine, error) {
	return s.statement(ctx, accountID, from, to, 0, 0)
}

// StatementPage returns up to limit entries after afterID within [from, to),
// ordered by insertion. It returns hasMore=true when another page exists; call
// again with the last returned line's EntryID as afterID. A limit <= 0 uses
// StatementDefaultLimit and values above StatementMaxLimit are clamped.
func (s *SQLStore) StatementPage(ctx context.Context, accountID string, from, to time.Time, afterID int64, limit int) ([]StatementLine, bool, error) {
	if limit <= 0 {
		limit = StatementDefaultLimit
	}
	if limit > StatementMaxLimit {
		limit = StatementMaxLimit
	}
	lines, err := s.statement(ctx, accountID, from, to, afterID, limit+1)
	if err != nil {
		return nil, false, err
	}
	if len(lines) > limit {
		return lines[:limit], true, nil
	}
	return lines, false, nil
}

func (s *SQLStore) statement(ctx context.Context, accountID string, from, to time.Time, afterID int64, limit int) ([]StatementLine, error) {
	query := `
		SELECT e.id, e.transaction_id, t.reference, e.direction, e.amount, e.created_at
		FROM ledger_entries e
		JOIN ledger_transactions t ON t.id = e.transaction_id
		WHERE e.account_id = $1 AND e.created_at >= $2 AND e.created_at < $3`
	args := []any{accountID, from, to}
	if afterID > 0 {
		query += ` AND e.id > $4`
		args = append(args, afterID)
	}
	query += ` ORDER BY e.id`
	if limit > 0 {
		query += fmt.Sprintf(` LIMIT $%d`, len(args)+1)
		args = append(args, limit)
	}

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("ledger: statement %s: %w", accountID, err)
	}
	defer rows.Close()

	var lines []StatementLine
	for rows.Next() {
		var (
			line      StatementLine
			direction string
		)
		if err := rows.Scan(&line.EntryID, &line.TransactionID, &line.Reference, &direction, &line.Amount, &line.CreatedAt); err != nil {
			return nil, fmt.Errorf("ledger: scan statement line: %w", err)
		}
		line.Direction = Direction(direction)
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ledger: iterate statement: %w", err)
	}
	return lines, nil
}
