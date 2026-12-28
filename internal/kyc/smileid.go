package kyc

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// SmileIDConfig configures the Smile ID provider.
type SmileIDConfig struct {
	BaseURL    string
	APIKey     string
	PartnerID  string
	HTTPClient *http.Client
}

// SmileIDClient is the production Provider. It calls Smile ID's Enhanced KYC
// endpoint and maps the result to VerifyResult.
//
// IMPORTANT: Smile ID's request/response contract changes over time. The shape
// below (endpoint path, signature scheme, `ResultCode` success prefix) must be
// validated against the current Smile ID documentation and sandbox before this
// adapter handles real documents. Until then the fake provider is the default in
// development.
type SmileIDClient struct {
	baseURL   string
	apiKey    string
	partnerID string
	http      *http.Client
}

// NewSmileIDClient builds a Smile ID adapter.
func NewSmileIDClient(cfg SmileIDConfig) *SmileIDClient {
	base := cfg.BaseURL
	if base == "" {
		base = "https://api.smileidentity.com"
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	return &SmileIDClient{baseURL: strings.TrimRight(base, "/"), apiKey: cfg.APIKey, partnerID: cfg.PartnerID, http: hc}
}

// Name identifies the provider in the audit trail.
func (c *SmileIDClient) Name() string { return "smileid" }

type smileIDRequest struct {
	PartnerID string `json:"partner_id"`
	IDType    string `json:"id_type"`
	IDNumber  string `json:"id_number"`
	Country   string `json:"country"`
	FirstName string `json:"first_name,omitempty"`
	LastName  string `json:"last_name,omitempty"`
	DOB       string `json:"dob,omitempty"`
}

type smileIDResponse struct {
	ResultCode    string `json:"ResultCode"`
	ResultText    string `json:"ResultText"`
	SmileJobID    string `json:"SmileJobID"`
	PartnerParams struct {
		JobID string `json:"job_id"`
	} `json:"PartnerParams"`
}

// Verify calls Smile ID. A 2xx with a `ResultCode` beginning "08" is treated as
// verified; anything else is a rejection carrying the provider's message.
func (c *SmileIDClient) Verify(ctx context.Context, req VerifyRequest) (VerifyResult, error) {
	body, err := json.Marshal(smileIDRequest{
		PartnerID: c.partnerID,
		IDType:    string(req.IDType),
		IDNumber:  req.IDNumber,
		Country:   "NG",
		FirstName: req.FirstName,
		LastName:  req.LastName,
		DOB:       req.DOB,
	})
	if err != nil {
		return VerifyResult{}, fmt.Errorf("kyc: marshal smileid request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/id_verification", bytes.NewReader(body))
	if err != nil {
		return VerifyResult{}, fmt.Errorf("kyc: build smileid request: %w", err)
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-Smile-Partner-ID", c.partnerID)
	httpReq.Header.Set("X-Smile-Request-Timestamp", ts)
	httpReq.Header.Set("X-Smile-Signature", c.signature(ts))

	resp, err := c.http.Do(httpReq)
	if err != nil {
		return VerifyResult{}, fmt.Errorf("kyc: smileid call: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return VerifyResult{}, fmt.Errorf("kyc: read smileid response: %w", err)
	}
	if resp.StatusCode >= 500 {
		return VerifyResult{}, fmt.Errorf("kyc: smileid upstream %d", resp.StatusCode)
	}
	if resp.StatusCode >= 400 {
		return VerifyResult{Verified: false, Reason: fmt.Sprintf("smileid rejected (%d)", resp.StatusCode)}, nil
	}

	var out smileIDResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return VerifyResult{}, fmt.Errorf("kyc: decode smileid response: %w", err)
	}
	ref := out.SmileJobID
	if ref == "" {
		ref = out.PartnerParams.JobID
	}
	return VerifyResult{
		Verified:    strings.HasPrefix(out.ResultCode, "08"),
		ProviderRef: ref,
		Reason:      out.ResultText,
	}, nil
}

// signature computes HMAC-SHA256(apiKey, timestamp+partnerID+"sid_request"),
// base64-encoded, as Smile ID expects.
func (c *SmileIDClient) signature(timestamp string) string {
	mac := hmac.New(sha256.New, []byte(c.apiKey))
	mac.Write([]byte(timestamp + c.partnerID + "sid_request"))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}
