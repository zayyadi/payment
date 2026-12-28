package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"payments/internal/payments/psp"
	"payments/internal/platform/httpx"
)

// handlePaystackWebhook handles POST /v1/webhooks/paystack.
//
// The webhook is only a signal: we verify the HMAC-SHA512 signature, then ask
// the PSP (via Service.Resolve) for the authoritative status and resolve the
// payment through the normal state machine. Resolve dispatches on the payment
// kind, so a charge webhook drives a top-up and a transfer webhook settles a
// withdrawal. We never credit on the webhook body alone, which defends against
// forgery. A derived event id is claimed in the dedupe store so a captured,
// correctly signed request cannot be replayed; a failed resolve releases the
// claim so Paystack's retry is processed.
func (d Deps) handlePaystackWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body")
		return
	}

	signature := r.Header.Get("x-paystack-signature")
	if !psp.VerifyWebhook(d.WebhookSecret, body, signature) {
		httpx.WriteError(w, http.StatusUnauthorized, "invalid_signature")
		return
	}

	var event struct {
		Event string `json:"event"`
		Data  struct {
			ID        json.RawMessage `json:"id"`
			Reference string          `json:"reference"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &event); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_json")
		return
	}

	eventID := webhookEventID(event.Event, event.Data.ID, event.Data.Reference, body)
	if d.WebhookDeduper != nil {
		first, err := d.WebhookDeduper.Claim(r.Context(), eventID)
		if err == nil && !first {
			httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "duplicate"})
			return
		}
		if err != nil {
			// Never drop a real webhook because the dedupe store failed; Resolve
			// is idempotent, so processing it again is safe.
			d.Log.Warn("webhook dedupe claim failed", "event_id", eventID, "error", err)
		}
	}

	if event.Data.Reference != "" {
		if _, err := d.Payments.Resolve(r.Context(), event.Data.Reference); err != nil {
			if d.WebhookDeduper != nil {
				if ferr := d.WebhookDeduper.Forget(r.Context(), eventID); ferr != nil {
					d.Log.Warn("webhook dedupe release failed", "event_id", eventID, "error", ferr)
				}
			}
			// Ask Paystack to retry; the inquiry worker and reconciliation are
			// the backstop if it does not.
			d.Log.Error("webhook resolve failed",
				"reference", event.Data.Reference, "error", err)
			httpx.WriteError(w, http.StatusServiceUnavailable, "resolve_failed")
			return
		}
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// webhookEventID derives a stable id for replay detection. Paystack gives
// charge/transfer events a data.id; when it is absent we fall back to the event
// type + reference, and finally to a hash of the exact body.
func webhookEventID(eventType string, rawID json.RawMessage, reference string, body []byte) string {
	prefix := strings.TrimSpace(eventType)
	if prefix == "" {
		prefix = "event"
	}
	if id := strings.Trim(strings.TrimSpace(string(rawID)), `"`); id != "" && id != "null" {
		return prefix + ":id:" + id
	}
	if reference != "" {
		return prefix + ":ref:" + reference
	}
	sum := sha256.Sum256(body)
	return prefix + ":sha256:" + hex.EncodeToString(sum[:])
}
