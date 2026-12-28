package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"payments/internal/approvals"
	"payments/internal/identity"
	"payments/internal/otp"
	"payments/internal/platform/httpx"
)

// PINResets replaces a locked or forgotten PIN (ADR 0016 §5), satisfied by
// *approvals.PINResets.
type PINResets interface {
	Start(ctx context.Context, userID, deviceID, password string) (*approvals.PINReset, error)
	Get(ctx context.Context, userID, deviceID, id string) (*approvals.PINReset, error)
	VerifyCode(ctx context.Context, userID, deviceID, id, code string) (*approvals.PINReset, error)
	Complete(ctx context.Context, userID, deviceID, id, newPIN string) error
	DecideLiveness(ctx context.Context, id string, passed bool) error
	AwaitingLiveness(ctx context.Context) ([]*approvals.PINReset, error)
}

type pinResetResponse struct {
	ResetID          string   `json:"reset_id"`
	Status           string   `json:"status"` // OPEN | COMPLETED | CANCELLED | EXPIRED
	Steps            []string `json:"steps"`
	LivenessFailures int      `json:"liveness_failures"`
	ExpiresAt        string   `json:"expires_at"`
}

func (d Deps) writePINReset(w http.ResponseWriter, r *approvals.PINReset) {
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, pinResetResponse{ResetID: r.ID, Status: r.Status(d.now()), Steps: r.Steps(),
		LivenessFailures: r.LivenessFailures, ExpiresAt: r.ExpiresAt.UTC().Format(time.RFC3339)})
}

func (d Deps) pinResetSession(w http.ResponseWriter, r *http.Request) (*identity.Session, bool) {
	if d.PINResets == nil {
		httpx.WriteError(w, http.StatusNotImplemented, "pin_reset_unavailable")
		return nil, false
	}
	return d.approvalSession(w, r)
}

// handleStartPINReset handles POST /v1/me/pin/reset.
func (d Deps) handleStartPINReset(w http.ResponseWriter, r *http.Request) {
	sess, ok := d.pinResetSession(w, r)
	if !ok {
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	reset, err := d.PINResets.Start(r.Context(), sess.UserID, sess.DeviceID, body.Password)
	if err != nil {
		d.writePINResetError(w, err)
		return
	}
	d.writePINReset(w, reset)
}

// handleGetPINReset handles GET /v1/me/pin/reset/{id}.
func (d Deps) handleGetPINReset(w http.ResponseWriter, r *http.Request) {
	sess, ok := d.pinResetSession(w, r)
	if !ok {
		return
	}
	reset, err := d.PINResets.Get(r.Context(), sess.UserID, sess.DeviceID, chi.URLParam(r, "id"))
	if err != nil {
		d.writePINResetError(w, err)
		return
	}
	d.writePINReset(w, reset)
}

// handlePINResetOTP handles POST /v1/me/pin/reset/{id}/otp.
func (d Deps) handlePINResetOTP(w http.ResponseWriter, r *http.Request) {
	sess, ok := d.pinResetSession(w, r)
	if !ok {
		return
	}
	var body struct {
		Code string `json:"code"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	reset, err := d.PINResets.VerifyCode(r.Context(), sess.UserID, sess.DeviceID, chi.URLParam(r, "id"), body.Code)
	if err != nil {
		d.writePINResetError(w, err)
		return
	}
	d.writePINReset(w, reset)
}

// handleCompletePINReset handles POST /v1/me/pin/reset/{id}/complete.
func (d Deps) handleCompletePINReset(w http.ResponseWriter, r *http.Request) {
	sess, ok := d.pinResetSession(w, r)
	if !ok {
		return
	}
	var body struct {
		NewPIN string `json:"new_pin"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if err := d.PINResets.Complete(r.Context(), sess.UserID, sess.DeviceID, chi.URLParam(r, "id"), body.NewPIN); err != nil {
		d.writePINResetError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// writePINResetError maps reset and SMS-code errors; others fall through to the
// approval mapping.
func (d Deps) writePINResetError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, approvals.ErrWrongPassword):
		httpx.WriteError(w, http.StatusForbidden, "wrong_password")
	case errors.Is(err, approvals.ErrPINResetInvalid):
		httpx.WriteError(w, http.StatusNotFound, "pin_reset_invalid")
	case errors.Is(err, approvals.ErrPINResetIncomplete):
		httpx.WriteError(w, http.StatusConflict, "pin_reset_incomplete")
	case errors.Is(err, otp.ErrInvalidCode), errors.Is(err, otp.ErrNotFound), errors.Is(err, otp.ErrExpired),
		errors.Is(err, otp.ErrLocked), errors.Is(err, otp.ErrRateLimited), errors.Is(err, otp.ErrBudgetExhausted):
		d.writeSignupError(w, err)
	default:
		d.writeApprovalError(w, err)
	}
}
