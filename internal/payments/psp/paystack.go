package psp

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// PaystackClient is the Paystack implementation of Client.
type PaystackClient struct {
	secretKey string
	baseURL   string
	http      *http.Client
	observer  Observer
}

// Option customises the Paystack client.
type Option func(*PaystackClient)

// WithObserver records per-operation outcomes and latency (metrics).
func WithObserver(o Observer) Option { return func(c *PaystackClient) { c.observer = o } }

// NewPaystackClient builds a Paystack client. The timeout bounds how long a
// charge may block before being treated as indeterminate.
func NewPaystackClient(secretKey, baseURL string, opts ...Option) *PaystackClient {
	c := &PaystackClient{
		secretKey: secretKey,
		baseURL:   baseURL,
		http:      &http.Client{Timeout: 10 * time.Second},
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// Charge initiates a charge.
func (c *PaystackClient) Charge(ctx context.Context, req ChargeRequest) (ChargeResult, error) {
	body := map[string]any{
		"reference": req.Reference,
		"email":     req.Email,
		"amount":    req.Amount,
		"currency":  req.Currency,
		"channel":   string(req.Channel),
	}
	var out paystackResponse[struct {
		Reference string `json:"reference"`
		Status    string `json:"status"`
		ID        int64  `json:"id"`
	}]
	if err := c.do(ctx, "charge", http.MethodPost, "/charge", body, &out); err != nil {
		return ChargeResult{Status: StatusUnknown, Reference: req.Reference}, err
	}
	return ChargeResult{
		Status:      normalize(out.Data.Status),
		Reference:   out.Data.Reference,
		ProviderRef: fmt.Sprint(out.Data.ID),
		Message:     out.Message,
	}, nil
}

// Verify confirms the current status of a charge.
func (c *PaystackClient) Verify(ctx context.Context, reference string) (ChargeResult, error) {
	var out paystackResponse[struct {
		Reference string `json:"reference"`
		Status    string `json:"status"`
	}]
	if err := c.do(ctx, "verify", http.MethodGet, "/transaction/verify/"+reference, nil, &out); err != nil {
		return ChargeResult{Status: StatusUnknown, Reference: reference}, err
	}
	return ChargeResult{
		Status:    normalize(out.Data.Status),
		Reference: out.Data.Reference,
		Message:   out.Message,
	}, nil
}

// Transfer pays out to a bank account.
func (c *PaystackClient) Transfer(ctx context.Context, req TransferRequest) (TransferResult, error) {
	body := map[string]any{
		"source":    "balance",
		"reason":    req.Narration,
		"amount":    req.Amount,
		"currency":  req.Currency,
		"reference": req.Reference,
		"recipient": map[string]any{
			"type":           "nuban",
			"name":           req.AccountName,
			"account_number": req.AccountNumber,
			"bank_code":      req.BankCode,
		},
	}
	var out paystackResponse[struct {
		Reference string `json:"reference"`
		Status    string `json:"status"`
	}]
	if err := c.do(ctx, "transfer", http.MethodPost, "/transfer", body, &out); err != nil {
		return TransferResult{Status: StatusUnknown, Reference: req.Reference}, err
	}
	return TransferResult{
		Status:    normalize(out.Data.Status),
		Reference: out.Data.Reference,
		Message:   out.Message,
	}, nil
}

// VerifyTransfer confirms the current status of a payout.
func (c *PaystackClient) VerifyTransfer(ctx context.Context, reference string) (TransferResult, error) {
	var out paystackResponse[struct {
		Reference string `json:"reference"`
		Status    string `json:"status"`
	}]
	if err := c.do(ctx, "verify_transfer", http.MethodGet, "/transfer/verify/"+reference, nil, &out); err != nil {
		return TransferResult{Status: StatusUnknown, Reference: reference}, err
	}
	return TransferResult{
		Status:    normalize(out.Data.Status),
		Reference: out.Data.Reference,
		Message:   out.Message,
	}, nil
}

type paystackResponse[T any] struct {
	Status  bool   `json:"status"`
	Message string `json:"message"`
	Data    T      `json:"data"`
}

func (c *PaystackClient) do(ctx context.Context, operation, method, path string, in, out any) (err error) {
	if c.observer != nil {
		start := time.Now()
		defer func() { c.observer.Observe(operation, outcomeOf(err), time.Since(start)) }()
	}

	var reader io.Reader
	if in != nil {
		buf, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("psp: marshal: %w", err)
		}
		reader = bytes.NewReader(buf)
	}

	httpReq, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return fmt.Errorf("psp: build request: %w", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.secretKey)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(httpReq)
	if err != nil {
		// Network failure / timeout: the outcome is genuinely unknown.
		return fmt.Errorf("%w: %v", ErrIndeterminate, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 500 {
		return fmt.Errorf("%w: upstream %d", ErrIndeterminate, resp.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("%w: read body: %v", ErrIndeterminate, err)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("psp: decode response: %w", err)
	}
	if resp.StatusCode >= 400 {
		// A 404 on a verify means the PSP never saw this reference, which is a
		// distinct, actionable outcome (the operation was never submitted) rather
		// than a generic rejection.
		if resp.StatusCode == http.StatusNotFound {
			return fmt.Errorf("%w: %s", ErrNotFound, path)
		}
		return fmt.Errorf("psp: rejected with %d", resp.StatusCode)
	}
	return nil
}

// VerifyWebhook validates the x-paystack-signature header (HMAC-SHA512 of the
// raw body keyed by the secret key). Webhooks are never trusted for crediting
// on their own — they only trigger a Verify call.
func VerifyWebhook(secretKey string, body []byte, signature string) bool {
	if signature == "" {
		return false
	}
	mac := hmac.New(sha512.New, []byte(secretKey))
	mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(signature))
}

func normalize(status string) Status {
	switch status {
	case "success", "successful":
		return StatusSucceeded
	case "failed", "reversed":
		return StatusFailed
	case "pending", "ongoing", "processing", "queued":
		return StatusPending
	case "":
		return StatusUnknown
	default:
		return StatusUnknown
	}
}

// outcomeOf classifies a do() error for the metrics observer.
func outcomeOf(err error) string {
	switch {
	case err == nil:
		return OutcomeSuccess
	case errors.Is(err, ErrIndeterminate):
		return OutcomeIndeterminate
	case errors.Is(err, ErrNotFound):
		return OutcomeNotFound
	default:
		return OutcomeError
	}
}

// ErrNotImplemented is returned by stub providers.
var ErrNotImplemented = errors.New("psp: not implemented")
