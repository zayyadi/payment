package recon_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"payments/internal/recon"
)

func TestPaystackSettlementContract(t *testing.T) {
	var gotPath, gotAuth, gotFrom, gotTo string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotFrom = r.URL.Query().Get("from")
		gotTo = r.URL.Query().Get("to")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":true,"message":"ok","data":[
			{"reference":"ref_1","amount":1000,"status":"success","settled_at":"2026-12-25T10:00:00Z"},
			{"reference":"ref_2","amount":500,"status":"failed"}
		]}`))
	}))
	defer srv.Close()

	client := recon.NewPaystackSettlementClient(recon.PaystackSettlementConfig{
		BaseURL: srv.URL, SecretKey: "sk_test",
	})
	date := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	rows, err := client.Fetch(context.Background(), date)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if gotPath != "/settlement" || gotAuth != "Bearer sk_test" {
		t.Errorf("path=%q auth=%q", gotPath, gotAuth)
	}
	if gotFrom == "" || gotTo == "" {
		t.Errorf("from/to query parameters missing: from=%q to=%q", gotFrom, gotTo)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	if rows[0].Reference != "ref_1" || rows[0].Amount != 1000 || rows[0].Status != "success" {
		t.Errorf("row 0 = %+v", rows[0])
	}
	if !rows[0].SettledAt.Equal(time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("row 0 settled_at = %s", rows[0].SettledAt)
	}
	if !rows[1].SettledAt.IsZero() {
		t.Errorf("row 1 settled_at should be zero: %s", rows[1].SettledAt)
	}
}

func TestPaystackSettlementErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	client := recon.NewPaystackSettlementClient(recon.PaystackSettlementConfig{BaseURL: srv.URL, SecretKey: "bad"})
	if _, err := client.Fetch(context.Background(), time.Now()); err == nil {
		t.Error("expected an error for a 401 response")
	}
}
