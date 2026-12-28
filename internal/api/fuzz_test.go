package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// FuzzDecodeJSON proves the request decoder never panics on arbitrary bodies.
func FuzzDecodeJSON(f *testing.F) {
	f.Add(`{"amount":100,"channel":"card"}`)
	f.Add(`{}`)
	f.Add(`not json`)
	f.Add(``)
	f.Add(`{"amount":999999999999999999999999}`)
	f.Fuzz(func(t *testing.T, body string) {
		req := httptest.NewRequest(http.MethodPost, "/v1/topups", strings.NewReader(body))
		rec := httptest.NewRecorder()
		_ = decodeJSON(rec, req, &topUpRequest{})
	})
}
