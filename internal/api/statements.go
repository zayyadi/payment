package api

import (
	"context"
	"encoding/base64"
	"encoding/csv"
	"net/http"
	"strconv"
	"strings"
	"time"

	"payments/internal/ledger"
	"payments/internal/platform/httpx"
)

// StatementReader reads ledger entries for an account over a time window.
type StatementReader interface {
	StatementPage(ctx context.Context, accountID string, from, to time.Time, afterID int64, limit int) ([]ledger.StatementLine, bool, error)
}

type statementLine struct {
	Cursor        string    `json:"cursor"`
	TransactionID string    `json:"transaction_id"`
	Reference     string    `json:"reference"`
	Direction     string    `json:"direction"`
	Amount        int64     `json:"amount"`
	CreatedAt     time.Time `json:"created_at"`
}

type statementResponse struct {
	AccountID  string          `json:"account_id"`
	From       time.Time       `json:"from"`
	To         time.Time       `json:"to"`
	Net        int64           `json:"net"`
	Lines      []statementLine `json:"lines"`
	NextCursor string          `json:"next_cursor,omitempty"`
}

// handleStatement handles GET /v1/statements?from=&to=&limit=&cursor=&format=json|csv.
func (d Deps) handleStatement(w http.ResponseWriter, r *http.Request) {
	userID, ok := userFromRequest(w, r)
	if !ok {
		return
	}
	if d.Statements == nil || d.Accounts == nil {
		httpx.WriteError(w, http.StatusNotImplemented, "statements_unavailable")
		return
	}

	from, to, ok := parseRange(w, r)
	if !ok {
		return
	}
	limit := ledger.StatementDefaultLimit
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			httpx.WriteError(w, http.StatusBadRequest, "invalid_limit")
			return
		}
		limit = n
		if limit > ledger.StatementMaxLimit {
			limit = ledger.StatementMaxLimit
		}
	}
	var afterID int64
	if v := r.URL.Query().Get("cursor"); v != "" {
		id, err := decodeStatementCursor(v)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, "invalid_cursor")
			return
		}
		afterID = id
	}

	accountID, err := d.Accounts.UserWallet(r.Context(), userID)
	if err != nil {
		d.writeServiceError(w, err)
		return
	}
	lines, hasMore, err := d.Statements.StatementPage(r.Context(), accountID, from, to, afterID, limit)
	if err != nil {
		d.writeServiceError(w, err)
		return
	}

	out := make([]statementLine, 0, len(lines))
	var net int64
	for _, l := range lines {
		if l.Direction == ledger.Credit {
			net += l.Amount
		} else {
			net -= l.Amount
		}
		out = append(out, statementLine{
			Cursor:        encodeStatementCursor(l.EntryID),
			TransactionID: l.TransactionID,
			Reference:     l.Reference,
			Direction:     string(l.Direction),
			Amount:        l.Amount,
			CreatedAt:     l.CreatedAt,
		})
	}
	nextCursor := ""
	if hasMore && len(out) > 0 {
		nextCursor = out[len(out)-1].Cursor
	}

	if r.URL.Query().Get("format") == "csv" {
		if nextCursor != "" {
			w.Header().Set("X-Next-Cursor", nextCursor)
		}
		writeStatementCSV(w, out)
		return
	}
	body := statementResponse{
		AccountID: accountID,
		From:      from,
		To:        to,
		Net:       net,
		Lines:     out,
	}
	if nextCursor != "" {
		body.NextCursor = nextCursor
	}
	httpx.WriteJSON(w, http.StatusOK, body)
}

// encodeStatementCursor returns an opaque cursor for an entry id. It is
// base64url so clients treat it as a token and never construct one by hand.
func encodeStatementCursor(entryID int64) string {
	if entryID <= 0 {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(entryID, 10)))
}

func decodeStatementCursor(s string) (int64, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return 0, err
	}
	id, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil || id <= 0 {
		return 0, strconv.ErrSyntax
	}
	return id, nil
}

func parseRange(w http.ResponseWriter, r *http.Request) (time.Time, time.Time, bool) {
	now := time.Now()
	from := now.AddDate(0, 0, -30)
	to := now

	if v := r.URL.Query().Get("from"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, "invalid_from")
			return time.Time{}, time.Time{}, false
		}
		from = t
	}
	if v := r.URL.Query().Get("to"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, "invalid_to")
			return time.Time{}, time.Time{}, false
		}
		to = t
	}
	if to.Before(from) {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_range")
		return time.Time{}, time.Time{}, false
	}
	return from, to, true
}

func writeStatementCSV(w http.ResponseWriter, lines []statementLine) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="statement.csv"`)
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"created_at", "transaction_id", "reference", "direction", "amount"})
	for _, l := range lines {
		_ = cw.Write([]string{
			l.CreatedAt.Format(time.RFC3339),
			l.TransactionID,
			l.Reference,
			l.Direction,
			strconv.FormatInt(l.Amount, 10),
		})
	}
	cw.Flush()
}
