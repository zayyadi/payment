// Package logging provides the shared structured logger.
package logging

import (
	"log/slog"
	"os"
	"strings"
)

// New returns a JSON structured logger. In development the level defaults to
// debug; otherwise info. The level string accepts slog level names.
func New(level, env string) *slog.Logger {
	if strings.TrimSpace(level) == "" {
		if env == "development" {
			level = "debug"
		} else {
			level = "info"
		}
	}

	opts := &slog.HandlerOptions{Level: parseLevel(level)}
	handler := slog.NewJSONHandler(os.Stdout, opts)
	return slog.New(handler).With("env", env)
}

func parseLevel(level string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
