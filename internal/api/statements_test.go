package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"payments/internal/identity"
	"payments/internal/ledger"
)

// pagedStatements is a fixed statement reader for pagination tests.
type pagedStatements struct {
	lines []ledger.StatementLine
}

func (p pagedStatements) StatementPage(_ context.Context, _ string, _, _ time.Time, afterID int64, limit int) ([]ledger.StatementLine, bool, error) {
	var out []ledger.StatementLine
	for _, l := range p.lines {
		if l.EntryID > afterID {
			out = append(out, l)
			if len(out) == limit {
				break
			}
		}
	}
	hasMore := false
	if len(out) > 0 {
		last := out[len(out)-1].EntryID
		for _, l := range p.lines {
			if l.EntryID > last {
				hasMore = true
				break
			}
		}
	}
	return out, hasMore, nil
}

func TestStatementPaginationCursor(t *testing.T) {
	now := time.Now().UTC()
	lines := make([]ledger.StatementLine, 5)
	for i := range lines {
		lines[i] = ledger.StatementLine{
			EntryID:       int64(i + 1),
			TransactionID: fmt.Sprintf("txn_%d", i+1),
			Reference:     fmt.Sprintf("ref_%d", i+1),
			Direction:     ledger.Credit,
			Amount:        int64((i + 1) * 100),
			CreatedAt:     now,
		}
	}
	h := NewRouter(Deps{
		Log:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		Accounts:   stubAccounts{},
		Statements: pagedStatements{lines: lines},
		Identity:   identity.NewService(identity.NewMemoryStore()),
	})
	// Register a user so the request has a valid bearer token.
	_, token := register(t, h, "ada", "ada@example.com", "+2348010000001", "password1")

	var got []string
	cursor := ""
	for page := 0; page < 3; page++ {
		path := "/v1/statements?limit=2"
		if cursor != "" {
			path += "&cursor=" + cursor
		}
		rec := do(h, http.MethodGet, path, token, "", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("page %d status = %d body %s", page, rec.Code, rec.Body.String())
		}
		var body statementResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		for _, l := range body.Lines {
			got = append(got, l.Reference)
		}
		cursor = body.NextCursor
		if page < 2 && cursor == "" {
			t.Fatalf("page %d missing next_cursor", page)
		}
		if page == 2 && cursor != "" {
			t.Fatalf("last page has next_cursor %q", cursor)
		}
	}
	want := []string{"ref_1", "ref_2", "ref_3", "ref_4", "ref_5"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("paged refs = %v, want %v", got, want)
	}

	bad := do(h, http.MethodGet, "/v1/statements?cursor=!!!", token, "", "")
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("bad cursor = %d, want 400", bad.Code)
	}
}
