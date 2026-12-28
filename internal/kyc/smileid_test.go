package kyc

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSmileIDClientVerifies(t *testing.T) {
	var sawSignature bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawSignature = r.Header.Get("X-Smile-Signature") != ""
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["id_number"] == "" {
			t.Error("request did not include id_number")
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ResultCode": "0810", "ResultText": "verified", "SmileJobID": "job_1",
		})
	}))
	defer srv.Close()

	c := NewSmileIDClient(SmileIDConfig{BaseURL: srv.URL, APIKey: "k", PartnerID: "p"})
	res, err := c.Verify(context.Background(), VerifyRequest{IDType: IDTypeBVN, IDNumber: "12345678901"})
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if !res.Verified || res.ProviderRef != "job_1" {
		t.Errorf("result = %+v, want verified with job_1", res)
	}
	if !sawSignature {
		t.Error("request was not signed")
	}
	if c.Name() != "smileid" {
		t.Errorf("name = %q, want smileid", c.Name())
	}
}

func TestSmileIDClientRejectsUnknownCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ResultCode": "1234", "ResultText": "not found"})
	}))
	defer srv.Close()

	c := NewSmileIDClient(SmileIDConfig{BaseURL: srv.URL, APIKey: "k", PartnerID: "p"})
	res, err := c.Verify(context.Background(), VerifyRequest{IDType: IDTypeNIN, IDNumber: "10987654321"})
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if res.Verified {
		t.Error("a non-08 result code must not be treated as verified")
	}
	if res.Reason != "not found" {
		t.Errorf("reason = %q, want the provider message", res.Reason)
	}
}

func TestSmileIDClientUpstreamError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()

	c := NewSmileIDClient(SmileIDConfig{BaseURL: srv.URL, APIKey: "k", PartnerID: "p"})
	if _, err := c.Verify(context.Background(), VerifyRequest{IDType: IDTypeBVN, IDNumber: "12345678901"}); err == nil {
		t.Error("expected an error for a 5xx response")
	}
}
