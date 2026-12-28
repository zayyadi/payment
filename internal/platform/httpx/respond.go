package httpx

import (
	"encoding/json"
	"net/http"
)

// ErrorBody is the standard JSON error envelope returned by the API.
type ErrorBody struct {
	Error string `json:"error"`
	Data  any    `json:"data,omitempty"`
}

// WriteJSON writes body as JSON with the given status code.
func WriteJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// WriteError writes the standard error envelope.
func WriteError(w http.ResponseWriter, status int, code string) {
	WriteJSON(w, status, ErrorBody{Error: code})
}
