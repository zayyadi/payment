package api

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"

	"payments/internal/platform/httpx"
)

// The PIN must never reach anything that logs or traces headers, yet handlers
// must still be able to check it (ADR 0016 §4).
func TestPINIsHiddenFromEverythingButTheProof(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	h := hidePIN(httpx.Logging(log)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.Info("a careless handler", "headers", r.Header)
		assert.Empty(t, r.Header.Get(pinHeader))
		assert.Equal(t, "194726", proofFrom(r).PIN)
	})))
	req := httptest.NewRequest(http.MethodPost, "/v1/transfers", http.NoBody)
	req.Header.Set(pinHeader, "194726")
	h.ServeHTTP(httptest.NewRecorder(), req)
	assert.Contains(t, logs.String(), "careless")
	assert.NotContains(t, logs.String(), "194726")
}
