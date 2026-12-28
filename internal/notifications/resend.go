package notifications

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ResendConfig configures the Resend email sender.
type ResendConfig struct {
	BaseURL    string // default https://api.resend.com
	APIKey     string
	From       string // e.g. "Payments <no-reply@example.com>"
	HTTPClient *http.Client
}

// ResendSender sends email through Resend's HTTP API.
type ResendSender struct {
	baseURL string
	apiKey  string
	from    string
	http    *http.Client
}

// NewResendSender builds a Resend sender.
func NewResendSender(cfg ResendConfig) *ResendSender {
	base := cfg.BaseURL
	if base == "" {
		base = "https://api.resend.com"
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	return &ResendSender{baseURL: strings.TrimRight(base, "/"), apiKey: cfg.APIKey, from: cfg.From, http: hc}
}

// Send delivers an email.
func (s *ResendSender) Send(ctx context.Context, m Message) error {
	if m.To == "" {
		return fmt.Errorf("notifications: resend: missing recipient")
	}
	body, err := json.Marshal(map[string]any{
		"from":    s.from,
		"to":      []string{m.To},
		"subject": m.Subject,
		"html":    m.Body,
	})
	if err != nil {
		return fmt.Errorf("notifications: resend: marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.baseURL+"/emails", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("notifications: resend: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+s.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.http.Do(req)
	if err != nil {
		return fmt.Errorf("notifications: resend: call: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("notifications: resend: provider returned %d", resp.StatusCode)
	}
	return nil
}
