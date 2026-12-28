package recon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// PaystackSettlementConfig configures the Paystack settlement source.
type PaystackSettlementConfig struct {
	BaseURL    string
	SecretKey  string
	HTTPClient *http.Client
}

// PaystackSettlementClient fetches settlement rows from Paystack's settlement
// API.
//
// IMPORTANT: the endpoint path and the response shape below must be validated
// against the current Paystack documentation (and a sandbox) before this handles
// real money reconciliation. The file source is the safer default until then.
type PaystackSettlementClient struct {
	baseURL   string
	secretKey string
	http      *http.Client
}

// NewPaystackSettlementClient builds the settlement client.
func NewPaystackSettlementClient(cfg PaystackSettlementConfig) *PaystackSettlementClient {
	base := cfg.BaseURL
	if base == "" {
		base = "https://api.paystack.co"
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}
	return &PaystackSettlementClient{baseURL: strings.TrimRight(base, "/"), secretKey: cfg.SecretKey, http: hc}
}

type paystackSettlementResponse struct {
	Status  bool   `json:"status"`
	Message string `json:"message"`
	Data    []struct {
		Reference string       `json:"reference"`
		Amount    int64        `json:"amount"`
		Status    string       `json:"status"`
		SettledAt FlexibleTime `json:"settled_at"`
	} `json:"data"`
}

// FlexibleTime accepts a RFC 3339 string or null.
type FlexibleTime struct{ time.Time }

// UnmarshalJSON parses an optional RFC 3339 timestamp.
func (f *FlexibleTime) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return err
	}
	f.Time = t
	return nil
}

// Fetch returns settlement rows settled within the 24h window starting at date.
func (c *PaystackSettlementClient) Fetch(ctx context.Context, date time.Time) ([]SettlementRow, error) {
	url := fmt.Sprintf("%s/settlement?from=%s&to=%s",
		c.baseURL, date.Format(time.RFC3339), date.Add(24*time.Hour).Format(time.RFC3339))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("recon: build settlement request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.secretKey)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("recon: settlement call: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("recon: settlement returned %d", resp.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("recon: read settlement response: %w", err)
	}
	var out paystackSettlementResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("recon: decode settlement response: %w", err)
	}

	rows := make([]SettlementRow, 0, len(out.Data))
	for _, d := range out.Data {
		rows = append(rows, SettlementRow{
			Reference: d.Reference,
			Amount:    d.Amount,
			Status:    d.Status,
			SettledAt: d.SettledAt.Time,
		})
	}
	return rows, nil
}
