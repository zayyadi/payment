package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"payments/internal/approvals"
	"payments/internal/identity"
	"payments/internal/payments"
	"payments/internal/platform/httpx"
)

// Approvals is the payment-approval and PIN surface (ADR 0016), satisfied by
// *approvals.Service.
type Approvals interface {
	Create(ctx context.Context, r approvals.Request) (*approvals.Challenge, error)
	Authorize(ctx context.Context, r approvals.Request, p approvals.Proof) (*approvals.Authorization, error)
	HasActiveDevice(ctx context.Context, userID string) (bool, error)
	Status(ctx context.Context, userID, deviceID string) (approvals.Status, error)
	SetPIN(ctx context.Context, userID, deviceID, pin string) error
	ChangePIN(ctx context.Context, userID, deviceID, idemKey, newPIN string, p approvals.Proof) error
	NewKeyFingerprint(ctx context.Context, userID, deviceID, publicKey string) (string, error)
	ReplaceApprovalKey(ctx context.Context, userID, deviceID, idemKey, publicKey string, p approvals.Proof) error
}

// --- wire types ------------------------------------------------------------------

type approvalRequest struct {
	Action         string `json:"action"`
	IdempotencyKey string `json:"idempotency_key"`
	Details        struct {
		RecipientHandle string `json:"recipient_handle"`
		Amount          int64  `json:"amount"`
		PublicKey       string `json:"public_key"`
	} `json:"details"`
}

type approvalResponse struct {
	ChallengeID string           `json:"challenge_id"`
	Action      string           `json:"action"`
	Message     string           `json:"message"`
	Methods     []string         `json:"methods"`
	Display     *approvalDisplay `json:"display,omitempty"`
	ExpiresAt   string           `json:"expires_at"`
}

// approvalDisplay is what the review screen shows for a payment.
type approvalDisplay struct {
	Amount          int64  `json:"amount"` // kobo
	Fee             int64  `json:"fee"`
	TotalDebit      int64  `json:"total_debit"`
	Currency        string `json:"currency"`
	RecipientHandle string `json:"recipient_handle"`
}

type approvalStatus struct {
	PINSet       bool `json:"pin_set"`
	PINLocked    bool `json:"pin_locked"`
	PINSetupOpen bool `json:"pin_setup_open"`
	ApprovalKey  bool `json:"approval_key"`
}

// --- PIN redaction -----------------------------------------------------------------

const pinHeader = "X-Approval-Pin"

const pinKey ctxKey = userKey + 200

// hidePIN moves the PIN out of the request headers before anything can log or
// trace them (ADR 0016 §4). Only proofFrom reads it back.
func hidePIN(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if pin := r.Header.Get(pinHeader); pin != "" {
			r = r.WithContext(context.WithValue(r.Context(), pinKey, pin))
			r.Header = r.Header.Clone()
			r.Header.Del(pinHeader)
		}
		next.ServeHTTP(w, r)
	})
}

func proofFrom(r *http.Request) approvals.Proof {
	pin, _ := r.Context().Value(pinKey).(string)
	return approvals.Proof{ChallengeID: r.Header.Get("X-Approval-Id"), Signature: r.Header.Get("X-Approval-Signature"), PIN: pin}
}

// --- money sessions ------------------------------------------------------------------

// moneySession decides whether the caller's session may move money and whether
// it needs an approval. ok is false when a response has been written.
//
// A session on the account's phone always needs one. A password-only session has
// no phone to approve with, so it is refused once the account has a phone:
// otherwise a stolen password would bypass approval altogether.
func (d Deps) moneySession(w http.ResponseWriter, r *http.Request) (needsApproval, ok bool) {
	sess, found := SessionFrom(r.Context())
	if found && sess.Kind == identity.SessionKindDevice {
		return true, d.approvalsOrUnavailable(w)
	}
	if d.Approvals == nil {
		return false, true
	}
	userID, _ := UserIDFrom(r.Context())
	bound, err := d.Approvals.HasActiveDevice(r.Context(), userID)
	if err != nil {
		d.writeApprovalError(w, err)
		return false, false
	}
	if bound {
		httpx.WriteError(w, http.StatusForbidden, "device_session_required")
		return false, false
	}
	return false, true
}

// approvedTransfer runs a transfer that needs an approval, in the order of
// ADR 0016 §4 (the device proof has already run).
func (d Deps) approvedTransfer(w http.ResponseWriter, r *http.Request, in payments.TransferInput, handle string) {
	sess, _ := SessionFrom(r.Context())
	req := approvals.Request{UserID: in.SenderUserID, DeviceID: sess.DeviceID, Action: approvals.ActionTransfer,
		IdempotencyKey: in.IdempotencyKey, Amount: in.Amount, RecipientUserID: in.RecipientUserID, RecipientHandle: handle}

	// A retry of a payment that already exists returns it without asking again.
	if d.replayPayment(w, r, req) {
		return
	}
	auth, err := d.Approvals.Authorize(r.Context(), req, proofFrom(r))
	var p *payments.Payment
	if err == nil {
		in.Approval = &payments.Approval{ID: auth.ID, Method: auth.Method, RequestHash: auth.RequestHash, Consume: auth.Consume}
		p, err = d.Payments.Transfer(r.Context(), in)
	}
	switch {
	case err == nil:
		httpx.WriteJSON(w, http.StatusCreated, toPaymentResponse(p))
	case errors.Is(err, approvals.ErrApprovalUsed):
		// Another copy of this request got there first. Its payment commits with
		// the approval, so it is normally visible now; if not, the app retries
		// with the same key.
		if !d.replayPayment(w, r, req) {
			w.Header().Set("Retry-After", "2")
			httpx.WriteError(w, http.StatusConflict, "payment_in_progress")
		}
	default:
		d.writeApprovalError(w, err)
	}
}

// replayPayment answers a request whose idempotency key already has a payment:
// with that payment when the request is the same, otherwise with 422. It reports
// whether it wrote a response.
func (d Deps) replayPayment(w http.ResponseWriter, r *http.Request, req approvals.Request) bool {
	existing, found, err := d.Payments.ByIdempotencyKey(r.Context(), req.UserID, payments.KindTransfer, req.IdempotencyKey)
	switch {
	case err != nil:
		d.writeServiceError(w, err)
	case !found:
		return false
	case existing.RequestHash != req.Hash():
		httpx.WriteError(w, http.StatusUnprocessableEntity, "idempotency_key_reused")
	default:
		httpx.WriteJSON(w, http.StatusCreated, toPaymentResponse(existing))
	}
	return true
}

// --- handlers ----------------------------------------------------------------------

func (d Deps) approvalsOrUnavailable(w http.ResponseWriter) bool {
	if d.Approvals == nil {
		httpx.WriteError(w, http.StatusNotImplemented, "approvals_unavailable")
		return false
	}
	return true
}

// approvalSession returns the caller's device session, or writes an error.
func (d Deps) approvalSession(w http.ResponseWriter, r *http.Request) (*identity.Session, bool) {
	if !d.approvalsOrUnavailable(w) {
		return nil, false
	}
	sess, ok := SessionFrom(r.Context())
	if !ok || sess.Kind != identity.SessionKindDevice {
		httpx.WriteError(w, http.StatusForbidden, "device_session_required")
		return nil, false
	}
	return sess, true
}

// handleCreateApproval handles POST /v1/approvals.
func (d Deps) handleCreateApproval(w http.ResponseWriter, r *http.Request) {
	sess, ok := d.approvalSession(w, r)
	if !ok {
		return
	}
	var body approvalRequest
	if !decodeJSON(w, r, &body) {
		return
	}
	req := approvals.Request{UserID: sess.UserID, DeviceID: sess.DeviceID, Action: approvals.Action(body.Action), IdempotencyKey: body.IdempotencyKey}
	var display *approvalDisplay
	switch req.Action {
	case approvals.ActionTransfer:
		if body.Details.Amount <= 0 {
			httpx.WriteError(w, http.StatusUnprocessableEntity, "invalid_amount")
			return
		}
		id, err := d.Identity.ResolveHandle(r.Context(), body.Details.RecipientHandle)
		if err != nil {
			if !errors.Is(err, identity.ErrNotFound) {
				d.writeApprovalError(w, err)
				return
			}
			httpx.WriteError(w, http.StatusUnprocessableEntity, "unknown_recipient")
			return
		}
		if id == sess.UserID {
			httpx.WriteError(w, http.StatusUnprocessableEntity, "cannot_send_to_self")
			return
		}
		req.Amount, req.RecipientUserID, req.RecipientHandle = body.Details.Amount, id,
			strings.TrimPrefix(strings.ToLower(strings.TrimSpace(body.Details.RecipientHandle)), "@")
		display = &approvalDisplay{Amount: req.Amount, TotalDebit: req.Amount, Currency: "NGN", RecipientHandle: req.RecipientHandle}
	case approvals.ActionApprovalKey:
		fp, err := d.Approvals.NewKeyFingerprint(r.Context(), sess.UserID, sess.DeviceID, body.Details.PublicKey)
		if err != nil {
			d.writeApprovalError(w, err)
			return
		}
		req.KeyFingerprint = fp
	}
	c, err := d.Approvals.Create(r.Context(), req)
	if err != nil {
		d.writeApprovalError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, approvalResponse{ChallengeID: c.ID, Action: string(c.Action), Message: c.Message,
		Methods: c.Methods, Display: display, ExpiresAt: c.ExpiresAt.UTC().Format(time.RFC3339)})
}

// handleSetPIN handles POST /v1/me/pin: the first PIN, soon after signup.
func (d Deps) handleSetPIN(w http.ResponseWriter, r *http.Request) {
	sess, ok := d.approvalSession(w, r)
	if !ok {
		return
	}
	var body struct {
		PIN string `json:"pin"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if err := d.Approvals.SetPIN(r.Context(), sess.UserID, sess.DeviceID, body.PIN); err != nil {
		d.writeApprovalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleChangePIN handles PUT /v1/me/pin with a PIN_CHANGE approval.
func (d Deps) handleChangePIN(w http.ResponseWriter, r *http.Request) {
	sess, ok := d.approvalSession(w, r)
	if !ok {
		return
	}
	var body struct {
		NewPIN string `json:"new_pin"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if err := d.Approvals.ChangePIN(r.Context(), sess.UserID, sess.DeviceID, r.Header.Get("Idempotency-Key"), body.NewPIN, proofFrom(r)); err != nil {
		d.writeApprovalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleReplaceApprovalKey handles PUT /v1/devices/{id}/approval-key.
func (d Deps) handleReplaceApprovalKey(w http.ResponseWriter, r *http.Request) {
	sess, ok := d.approvalSession(w, r)
	if !ok {
		return
	}
	if chi.URLParam(r, "id") != sess.DeviceID {
		httpx.WriteError(w, http.StatusNotFound, "not_found")
		return
	}
	var body struct {
		PublicKey string `json:"public_key"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if err := d.Approvals.ReplaceApprovalKey(r.Context(), sess.UserID, sess.DeviceID, r.Header.Get("Idempotency-Key"), body.PublicKey, proofFrom(r)); err != nil {
		d.writeApprovalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// writeApprovalError maps approval errors; others fall through to the payment
// mapping. None use 401, which the app reads as "log in again".
func (d Deps) writeApprovalError(w http.ResponseWriter, err error) {
	var wrong approvals.WrongPINError
	if errors.As(err, &wrong) {
		httpx.WriteJSON(w, http.StatusForbidden, httpx.ErrorBody{Error: "wrong_pin", Data: map[string]int{"attempts_left": wrong.AttemptsLeft}})
		return
	}
	for _, m := range []struct {
		err    error
		status int
		code   string
	}{
		{approvals.ErrInvalidRequest, http.StatusUnprocessableEntity, "invalid_request"},
		{approvals.ErrApprovalRequired, http.StatusForbidden, "approval_required"},
		{approvals.ErrApprovalInvalid, http.StatusForbidden, "approval_invalid"},
		{approvals.ErrApprovalExpired, http.StatusForbidden, "approval_expired"},
		{approvals.ErrApprovalUsed, http.StatusConflict, "approval_used"},
		{approvals.ErrMethodNotAllowed, http.StatusForbidden, "approval_method_not_allowed"},
		{approvals.ErrKeyReused, http.StatusUnprocessableEntity, "idempotency_key_reused"},
		{approvals.ErrPINOnlyLimit, http.StatusUnprocessableEntity, "pin_only_limit_exceeded"},
		{approvals.ErrSecurityHold, http.StatusForbidden, "security_hold"},
		{approvals.ErrWeakPIN, http.StatusUnprocessableEntity, "weak_pin"},
		{approvals.ErrPINLocked, http.StatusForbidden, "pin_locked"},
		{approvals.ErrPINAlreadySet, http.StatusConflict, "pin_already_set"},
		{approvals.ErrPINSetupClosed, http.StatusForbidden, "pin_setup_closed"},
	} {
		if errors.Is(err, m.err) {
			httpx.WriteError(w, m.status, m.code)
			return
		}
	}
	if errors.Is(err, approvals.ErrRateLimited) {
		w.Header().Set("Retry-After", "360")
		httpx.WriteError(w, http.StatusTooManyRequests, "too_many_approvals")
		return
	}
	d.writeServiceError(w, err)
}
