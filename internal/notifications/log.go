package notifications

import (
	"context"
	"log/slog"
)

// LogSender is a development Sender: it logs that a message would be sent and
// never calls a provider. It never logs the recipient (no PII).
type LogSender struct {
	log *slog.Logger
}

// NewLogSender builds a dev sender. A nil logger uses slog.Default().
func NewLogSender(log *slog.Logger) *LogSender {
	if log == nil {
		log = slog.Default()
	}
	return &LogSender{log: log}
}

// Send logs the intent and returns nil.
func (s *LogSender) Send(_ context.Context, m Message) error {
	s.log.Info("notification (dev log sender)",
		"channel", string(m.Channel),
		"template", m.Template,
		"user_id", m.UserID)
	return nil
}
