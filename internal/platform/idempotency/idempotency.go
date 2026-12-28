// Package idempotency implements the Idempotency-Key contract for mutating
// endpoints: a replay within the TTL returns the original response verbatim,
// and reusing a key with a different body is rejected with 409.
package idempotency

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"

	"payments/internal/platform/httpx"
)

const maxBodyBytes = 1 << 20 // 1 MiB

// Record is a stored response for a key.
type Record struct {
	Key          string
	RequestHash  string
	ResponseCode int
	ResponseBody []byte
}

// Store persists idempotency records.
type Store interface {
	Get(ctx context.Context, key string) (Record, bool, error)
	Put(ctx context.Context, r Record) error
}

// Middleware enforces idempotency for mutating requests that carry an
// Idempotency-Key header. Requests without the header pass straight through.
//
// userID returns the authenticated caller's id (or "" when unauthenticated); it
// is folded into the request hash so the same key used by two different users
// cannot replay each other's response. It must run after authentication.
//
// Decision on non-2xx: only 2xx responses are stored and replayed. A failed
// request is transient by nature; freezing it for the TTL would turn a one-off
// error into a 24h outage for that key. The consequence is that a retry with the
// same key after a 4xx/5xx re-executes the handler.
func Middleware(store Store, userID func(context.Context) string) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := r.Header.Get("Idempotency-Key")
			if key == "" || !isMutating(r.Method) {
				next.ServeHTTP(w, r)
				return
			}

			body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
			if err != nil {
				httpx.WriteError(w, http.StatusBadRequest, "invalid_body")
				return
			}
			// Restore the body so the downstream handler can read it.
			r.Body = io.NopCloser(bytes.NewReader(body))
			caller := ""
			if userID != nil {
				caller = userID(r.Context())
			}
			hash := hashRequest(r, body, caller)

			if rec, ok, err := store.Get(r.Context(), key); err == nil && ok {
				if rec.RequestHash != hash {
					httpx.WriteError(w, http.StatusConflict, "idempotency_key_reuse")
					return
				}
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.Header().Set("Idempotency-Replayed", "true")
				w.WriteHeader(rec.ResponseCode)
				_, _ = w.Write(rec.ResponseBody)
				return
			}

			rec := &capture{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(rec, r)

			// Only successful responses are replayable.
			if rec.status >= 200 && rec.status < 300 {
				_ = store.Put(r.Context(), Record{
					Key:          key,
					RequestHash:  hash,
					ResponseCode: rec.status,
					ResponseBody: rec.buf.Bytes(),
				})
			}
		})
	}
}

func isMutating(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func hashRequest(r *http.Request, body []byte, userID string) string {
	h := sha256.New()
	h.Write([]byte(userID))
	h.Write([]byte("\n"))
	h.Write([]byte(r.Method))
	h.Write([]byte("\n"))
	h.Write([]byte(r.URL.RequestURI()))
	h.Write([]byte("\n"))
	h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

// capture buffers the response body and records the status code.
type capture struct {
	http.ResponseWriter
	status      int
	buf         bytes.Buffer
	wroteHeader bool
}

func (c *capture) WriteHeader(code int) {
	if c.wroteHeader {
		return
	}
	c.status = code
	c.wroteHeader = true
	c.ResponseWriter.WriteHeader(code)
}

func (c *capture) Write(b []byte) (int, error) {
	if !c.wroteHeader {
		c.WriteHeader(http.StatusOK)
	}
	c.buf.Write(b)
	return c.ResponseWriter.Write(b)
}
