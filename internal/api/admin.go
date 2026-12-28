package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"payments/internal/admin"
	"payments/internal/audit"
	"payments/internal/identity"
	"payments/internal/payments"
	"payments/internal/platform/httpx"
	"payments/internal/recon"
)

// Admin is the privileged-operations surface the API depends on. Satisfied by
// *admin.Service.
type Admin interface {
	FreezeWallet(ctx context.Context, actor, userID, reason string) error
	UnfreezeWallet(ctx context.Context, actor, userID, reason string) error
	ReversePayment(ctx context.Context, actor, paymentID, reason string) (*payments.Payment, error)
	ListAudit(ctx context.Context, limit int) ([]audit.Entry, error)
	VerifyAudit(ctx context.Context) error
	ListReconExceptions(ctx context.Context, limit int) ([]recon.StoredException, error)
	ResolveReconException(ctx context.Context, actor, id, reason string) error
	GrantTier(ctx context.Context, actor, userID string, tier int, reason string) error
	EnrollTOTP(ctx context.Context, actor string) (secret, uri string, err error)
	ConfirmTOTP(ctx context.Context, actor, code string) error
	RunRecon(ctx context.Context, actor string, from, to time.Time) ([]recon.Report, error)
}

// adminAction decodes an optional {"reason": "..."} body and returns the actor.
func (d Deps) adminAction(w http.ResponseWriter, r *http.Request) (actor, reason string, ok bool) {
	actor, ok = userFromRequest(w, r)
	if !ok {
		return "", "", false
	}
	if d.Admin == nil {
		httpx.WriteError(w, http.StatusNotImplemented, "admin_unavailable")
		return "", "", false
	}
	// The body is optional for actions without a reason; a malformed body is a
	// client error.
	var req adminActionRequest
	if r.ContentLength != 0 {
		if !decodeJSON(w, r, &req) {
			return "", "", false
		}
	}
	return actor, req.Reason, true
}

// handleFreezeWallet handles POST /v1/admin/wallets/{userID}/freeze.
func (d Deps) handleFreezeWallet(w http.ResponseWriter, r *http.Request) {
	actor, reason, ok := d.adminAction(w, r)
	if !ok {
		return
	}
	userID := chi.URLParam(r, "userID")
	if err := d.Admin.FreezeWallet(r.Context(), actor, userID, reason); err != nil {
		d.writeAdminError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "FROZEN", "user_id": userID})
}

// handleUnfreezeWallet handles POST /v1/admin/wallets/{userID}/unfreeze.
func (d Deps) handleUnfreezeWallet(w http.ResponseWriter, r *http.Request) {
	actor, reason, ok := d.adminAction(w, r)
	if !ok {
		return
	}
	userID := chi.URLParam(r, "userID")
	if err := d.Admin.UnfreezeWallet(r.Context(), actor, userID, reason); err != nil {
		d.writeAdminError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ACTIVE", "user_id": userID})
}

// handleReversePayment handles POST /v1/admin/payments/{id}/reverse.
func (d Deps) handleReversePayment(w http.ResponseWriter, r *http.Request) {
	actor, reason, ok := d.adminAction(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "id")
	p, err := d.Admin.ReversePayment(r.Context(), actor, id, reason)
	if err != nil {
		d.writeAdminError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, toPaymentResponse(p))
}

// handleListAudit handles GET /v1/admin/audit?limit=N.
func (d Deps) handleListAudit(w http.ResponseWriter, r *http.Request) {
	if d.Admin == nil {
		httpx.WriteError(w, http.StatusNotImplemented, "admin_unavailable")
		return
	}
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			httpx.WriteError(w, http.StatusBadRequest, "invalid_limit")
			return
		}
		limit = n
	}
	entries, err := d.Admin.ListAudit(r.Context(), limit)
	if err != nil {
		d.writeAdminError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

// handleVerifyAudit handles POST /v1/admin/audit/verify.
func (d Deps) handleVerifyAudit(w http.ResponseWriter, r *http.Request) {
	if d.Admin == nil {
		httpx.WriteError(w, http.StatusNotImplemented, "admin_unavailable")
		return
	}
	if err := d.Admin.VerifyAudit(r.Context()); err != nil {
		d.writeAdminError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleListReconExceptions handles GET /v1/admin/recon/exceptions?limit=N.
func (d Deps) handleListReconExceptions(w http.ResponseWriter, r *http.Request) {
	if d.Admin == nil {
		httpx.WriteError(w, http.StatusNotImplemented, "admin_unavailable")
		return
	}
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			httpx.WriteError(w, http.StatusBadRequest, "invalid_limit")
			return
		}
		limit = n
	}
	exceptions, err := d.Admin.ListReconExceptions(r.Context(), limit)
	if err != nil {
		d.writeAdminError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"exceptions": exceptions})
}

// handleGrantTier handles POST /v1/admin/users/{userID}/kyc. It sets a user's KYC
// tier administratively (e.g. Tier 3) and audits the change.
func (d Deps) handleGrantTier(w http.ResponseWriter, r *http.Request) {
	actor, ok := userFromRequest(w, r)
	if !ok {
		return
	}
	if d.Admin == nil {
		httpx.WriteError(w, http.StatusNotImplemented, "admin_unavailable")
		return
	}
	var req grantTierRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Tier < 1 || req.Tier > 3 {
		httpx.WriteError(w, http.StatusUnprocessableEntity, "invalid_tier")
		return
	}
	userID := chi.URLParam(r, "userID")
	if err := d.Admin.GrantTier(r.Context(), actor, userID, req.Tier, req.Reason); err != nil {
		d.writeAdminError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"status": "ok", "user_id": userID, "kyc_tier": req.Tier,
	})
}

// handleResolveReconException handles POST /v1/admin/recon/exceptions/{id}/resolve.
func (d Deps) handleResolveReconException(w http.ResponseWriter, r *http.Request) {
	actor, reason, ok := d.adminAction(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "id")
	if err := d.Admin.ResolveReconException(r.Context(), actor, id, reason); err != nil {
		d.writeAdminError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "RESOLVED", "id": id})
}

// handleTOTPEnroll handles POST /v1/admin/totp/enroll.
func (d Deps) handleTOTPEnroll(w http.ResponseWriter, r *http.Request) {
	actor, ok := userFromRequest(w, r)
	if !ok {
		return
	}
	if d.Admin == nil {
		httpx.WriteError(w, http.StatusNotImplemented, "admin_unavailable")
		return
	}
	secret, uri, err := d.Admin.EnrollTOTP(r.Context(), actor)
	if err != nil {
		d.writeAdminError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"secret": secret, "otpauth_uri": uri})
}

// handleTOTPConfirm handles POST /v1/admin/totp/confirm.
func (d Deps) handleTOTPConfirm(w http.ResponseWriter, r *http.Request) {
	actor, ok := userFromRequest(w, r)
	if !ok {
		return
	}
	if d.Admin == nil {
		httpx.WriteError(w, http.StatusNotImplemented, "admin_unavailable")
		return
	}
	var req totpConfirmRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := d.Admin.ConfirmTOTP(r.Context(), actor, req.Code); err != nil {
		d.writeAdminError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "enabled"})
}

// handleReconRun handles POST /v1/admin/recon/run. It re-runs reconciliation for
// a date (default: yesterday WAT) or a from/to range (max 31 days).
func (d Deps) handleReconRun(w http.ResponseWriter, r *http.Request) {
	actor, ok := userFromRequest(w, r)
	if !ok {
		return
	}
	if d.Admin == nil {
		httpx.WriteError(w, http.StatusNotImplemented, "admin_unavailable")
		return
	}
	var req reconRunRequest
	if r.ContentLength != 0 {
		if !decodeJSON(w, r, &req) {
			return
		}
	}

	var from, to time.Time
	var err error
	switch {
	case req.Date != "":
		if from, err = recon.ParseBusinessDate(req.Date); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, "invalid_date")
			return
		}
		to = from
	case req.From != "":
		if from, err = recon.ParseBusinessDate(req.From); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, "invalid_date")
			return
		}
		to = from
		if req.To != "" {
			if to, err = recon.ParseBusinessDate(req.To); err != nil {
				httpx.WriteError(w, http.StatusBadRequest, "invalid_date")
				return
			}
		}
	default:
		from = recon.PreviousBusinessDay(time.Now())
		to = from
	}

	reports, err := d.Admin.RunRecon(r.Context(), actor, from, to)
	if err != nil {
		d.writeAdminError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"reports": reports})
}

// writeAdminError maps admin errors to status codes.
func (d Deps) writeAdminError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, admin.ErrInvalidTOTP):
		httpx.WriteError(w, http.StatusUnauthorized, "invalid_totp")
	case errors.Is(err, admin.ErrNotReversible):
		httpx.WriteError(w, http.StatusUnprocessableEntity, "not_reversible")
	case errors.Is(err, audit.ErrChainBroken):
		httpx.WriteError(w, http.StatusConflict, "audit_chain_broken")
	case errors.Is(err, identity.ErrNotFound), errors.Is(err, payments.ErrNotFound), errors.Is(err, admin.ErrNotFound):
		httpx.WriteError(w, http.StatusNotFound, "not_found")
	default:
		d.Log.Error("admin request failed", "error", err)
		httpx.WriteError(w, http.StatusInternalServerError, "internal_error")
	}
}
