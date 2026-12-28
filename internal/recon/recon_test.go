package recon

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type stubSettlement struct{ rows []SettlementRow }

func (s stubSettlement) Fetch(context.Context, time.Time) ([]SettlementRow, error) {
	return s.rows, nil
}

type stubLedger struct{ rows []LedgerRow }

func (s stubLedger) Fetch(context.Context, time.Time) ([]LedgerRow, error) { return s.rows, nil }

type captureExceptions struct{ saved []Exception }

func (c *captureExceptions) Save(_ context.Context, e []Exception) error {
	c.saved = append(c.saved, e...)
	return nil
}

func TestRunMatchesAndFlagsDiscrepancies(t *testing.T) {
	settlement := stubSettlement{rows: []SettlementRow{
		{Reference: "match-1", Amount: 1000},
		{Reference: "amount-diff", Amount: 500},
		{Reference: "only-settlement", Amount: 250},
	}}
	books := stubLedger{rows: []LedgerRow{
		{Reference: "match-1", Amount: 1000},
		{Reference: "amount-diff", Amount: 400},
		{Reference: "only-ledger", Amount: 300},
	}}
	exceptions := &captureExceptions{}
	r := New(settlement, books, exceptions)

	report, err := r.Run(context.Background(), time.Now())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if report.Matched != 1 {
		t.Errorf("matched = %d, want 1", report.Matched)
	}
	kinds := map[string]int{}
	for _, e := range report.Exceptions {
		kinds[e.Kind]++
	}
	if kinds[KindAmountMismatch] != 1 {
		t.Errorf("amount mismatches = %d, want 1", kinds[KindAmountMismatch])
	}
	if kinds[KindMissingInLedger] != 1 {
		t.Errorf("missing-in-ledger = %d, want 1", kinds[KindMissingInLedger])
	}
	if kinds[KindMissingInSettlement] != 1 {
		t.Errorf("missing-in-settlement = %d, want 1", kinds[KindMissingInSettlement])
	}
	if len(exceptions.saved) != 3 {
		t.Errorf("saved exceptions = %d, want 3", len(exceptions.saved))
	}
}

type stubResolver struct {
	called []string
	err    error
}

func (r *stubResolver) Resolve(_ context.Context, reference string) error {
	r.called = append(r.called, reference)
	return r.err
}

func TestStatusMismatchAutoResolvedWithResolver(t *testing.T) {
	settlement := stubSettlement{rows: []SettlementRow{{Reference: "r1", Amount: 1000, Status: "success"}}}
	books := stubLedger{rows: []LedgerRow{{Reference: "r1", Amount: 1000, State: "AWAITING_CONFIRMATION"}}}
	res := &stubResolver{}
	ex := &captureExceptions{}

	report, err := New(settlement, books, ex, WithResolver(res)).Run(context.Background(), time.Now())
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if report.AutoResolved != 1 || len(report.Exceptions) != 0 {
		t.Errorf("autoResolved=%d exceptions=%d, want 1/0", report.AutoResolved, len(report.Exceptions))
	}
	if len(res.called) != 1 || res.called[0] != "r1" {
		t.Errorf("resolver calls = %v, want [r1]", res.called)
	}
	if len(ex.saved) != 0 {
		t.Errorf("saved %d exceptions, want 0 (auto-resolved)", len(ex.saved))
	}
}

func TestStatusMismatchFlaggedWithoutResolver(t *testing.T) {
	settlement := stubSettlement{rows: []SettlementRow{{Reference: "r1", Amount: 1000, Status: "success"}}}
	books := stubLedger{rows: []LedgerRow{{Reference: "r1", Amount: 1000, State: "AWAITING_CONFIRMATION"}}}
	ex := &captureExceptions{}

	report, err := New(settlement, books, ex).Run(context.Background(), time.Now())
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(report.Exceptions) != 1 || report.Exceptions[0].Kind != KindStatusMismatch {
		t.Errorf("exceptions = %+v, want one STATUS_MISMATCH", report.Exceptions)
	}
	if len(ex.saved) != 1 {
		t.Errorf("saved = %d, want 1", len(ex.saved))
	}
}

func TestStatusMismatchFlaggedWhenResolverFails(t *testing.T) {
	settlement := stubSettlement{rows: []SettlementRow{{Reference: "r1", Amount: 1000, Status: "success"}}}
	books := stubLedger{rows: []LedgerRow{{Reference: "r1", Amount: 1000, State: "PENDING"}}}
	res := &stubResolver{err: errors.New("psp down")}

	report, err := New(settlement, books, &captureExceptions{}, WithResolver(res)).Run(context.Background(), time.Now())
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(report.Exceptions) != 1 || report.Exceptions[0].Kind != KindStatusMismatch {
		t.Errorf("exceptions = %+v, want one STATUS_MISMATCH when resolve fails", report.Exceptions)
	}
}

func TestCanonicalStatus(t *testing.T) {
	cases := map[string]string{
		"success":               "SUCCEEDED",
		"SUCCEEDED":             "SUCCEEDED",
		"completed":             "SUCCEEDED",
		"failed":                "FAILED",
		"pending":               "PENDING",
		"AWAITING_CONFIRMATION": "PENDING",
		"":                      "",
		"weird":                 "WEIRD",
	}
	for in, want := range cases {
		if got := canonicalStatus(in); got != want {
			t.Errorf("canonicalStatus(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseSettlementCSV(t *testing.T) {
	in := "reference,amount,status,settled_at\n" +
		"r1,1000,success,2026-12-11T10:00:00Z\n" +
		"r2,500,failed,\n"
	rows, err := ParseSettlementCSV(strings.NewReader(in))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	if rows[0].Reference != "r1" || rows[0].Amount != 1000 || rows[0].Status != "success" {
		t.Errorf("row 0 = %+v", rows[0])
	}
	if !rows[0].SettledAt.Equal(time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("row 0 settled_at = %s", rows[0].SettledAt)
	}
	if rows[1].SettledAt.IsZero() == false {
		t.Errorf("row 1 settled_at should be zero, got %s", rows[1].SettledAt)
	}
}

type captureDateSettlement struct{ date time.Time }

func (s *captureDateSettlement) Fetch(_ context.Context, date time.Time) ([]SettlementRow, error) {
	s.date = date
	return nil, nil
}

type captureDateLedger struct{ date time.Time }

func (s *captureDateLedger) Fetch(_ context.Context, date time.Time) ([]LedgerRow, error) {
	s.date = date
	return nil, nil
}

func TestJobRunOnceReconcilesPreviousWATDay(t *testing.T) {
	settlement := &captureDateSettlement{}
	books := &captureDateLedger{}
	job := NewJob(New(settlement, books, nil), time.Hour, nil)
	// 2026-12-12 01:00 UTC is 02:00 WAT; the previous WAT day starts at
	// 2026-12-11 00:00 WAT = 2026-12-10 23:00 UTC.
	job.now = func() time.Time { return time.Date(2026, 12, 12, 1, 0, 0, 0, time.UTC) }

	if _, err := job.RunOnce(context.Background()); err != nil {
		t.Fatalf("run once: %v", err)
	}
	want := time.Date(2026, 12, 10, 23, 0, 0, 0, time.UTC)
	if !settlement.date.Equal(want) {
		t.Errorf("settlement date = %s, want %s", settlement.date, want)
	}
	if !books.date.Equal(want) {
		t.Errorf("ledger date = %s, want %s", books.date, want)
	}
}
