package api

import (
	"context"
	"net/http"

	"payments/internal/platform/httpx"
	"payments/internal/triggers"
)

// Triggers is the trigger-management surface the API depends on. Satisfied by
// *triggers.SQLStore.
type Triggers interface {
	SetCreditAlert(ctx context.Context, userID string, thresholdKobo int64) error
	ListForUser(ctx context.Context, userID string) ([]triggers.Trigger, error)
}

// handleSetCreditAlert handles PUT /v1/triggers/credit-alert.
func (d Deps) handleSetCreditAlert(w http.ResponseWriter, r *http.Request) {
	userID, ok := userFromRequest(w, r)
	if !ok {
		return
	}
	if d.Triggers == nil {
		httpx.WriteError(w, http.StatusNotImplemented, "triggers_unavailable")
		return
	}
	var req creditAlertRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.ThresholdKobo <= 0 {
		httpx.WriteError(w, http.StatusUnprocessableEntity, "invalid_threshold")
		return
	}
	if err := d.Triggers.SetCreditAlert(r.Context(), userID, req.ThresholdKobo); err != nil {
		d.Log.Error("set credit alert failed", "error", err)
		httpx.WriteError(w, http.StatusInternalServerError, "internal_error")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"status": "ok", "threshold_kobo": req.ThresholdKobo})
}

// handleListTriggers handles GET /v1/triggers.
func (d Deps) handleListTriggers(w http.ResponseWriter, r *http.Request) {
	userID, ok := userFromRequest(w, r)
	if !ok {
		return
	}
	if d.Triggers == nil {
		httpx.WriteError(w, http.StatusNotImplemented, "triggers_unavailable")
		return
	}
	ts, err := d.Triggers.ListForUser(r.Context(), userID)
	if err != nil {
		d.Log.Error("list triggers failed", "error", err)
		httpx.WriteError(w, http.StatusInternalServerError, "internal_error")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"triggers": ts})
}
