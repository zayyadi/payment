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

// TermiiConfig configures the Termii SMS sender.
type TermiiConfig struct {
	BaseURL  string // default https://api.ng.termii.com
	APIKey   string
	SenderID string // the "from" sender id
	// Channel is Termii's route: "generic" (default, promotional) or "dnd",
	// which also reaches numbers on the do-not-disturb list and is required
	// for one-time codes.
	Channel    string
	HTTPClient *http.Client
}

// TermiiSender sends SMS through Termii's HTTP API.
type TermiiSender struct {
	baseURL  string
	apiKey   string
	senderID string
	channel  string
	http     *http.Client
}

// NewTermiiSender builds a Termii sender.
func NewTermiiSender(cfg TermiiConfig) *TermiiSender {
	base := cfg.BaseURL
	if base == "" {
		base = "https://api.ng.termii.com"
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	channel := cfg.Channel
	if channel == "" {
		channel = "generic"
	}
	return &TermiiSender{baseURL: strings.TrimRight(base, "/"), apiKey: cfg.APIKey, senderID: cfg.SenderID, channel: channel, http: hc}
}

// Send delivers an SMS.
func (s *TermiiSender) Send(ctx context.Context, m Message) error {
	if m.To == "" {
		return fmt.Errorf("notifications: termii: missing recipient")
	}
	body, err := json.Marshal(map[string]any{
		"to":      m.To,
		"from":    s.senderID,
		"sms":     m.Body,
		"type":    "plain",
		"channel": s.channel,
		"api_key": s.apiKey,
	})
	if err != nil {
		return fmt.Errorf("notifications: termii: marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.baseURL+"/api/sms/send", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("notifications: termii: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.http.Do(req)
	if err != nil {
		return fmt.Errorf("notifications: termii: call: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("notifications: termii: provider returned %d", resp.StatusCode)
	}
	return nil
}
