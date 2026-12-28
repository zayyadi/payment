package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"payments/internal/payments"
	"payments/internal/payments/psp"
	"payments/internal/platform/httpx"
)

// handleTopUp handles POST /v1/topups. A synchronous PSP success returns 201;
// an indeterminate PSP outcome returns 202 with the payment in
// AWAITING_CONFIRMATION (never a guessed FAILED).
func (d Deps) handleTopUp(w http.ResponseWriter, r *http.Request) {
	userID, ok := userFromRequest(w, r)
	if !ok {
		return
	}
	var req topUpRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Amount <= 0 {
		httpx.WriteError(w, http.StatusUnprocessableEntity, "invalid_amount")
		return
	}
	email := req.Email
	if email == "" {
		email = userID + "@wallet.local"
	}

	p, err := d.Payments.TopUp(r.Context(), payments.TopUpInput{
		UserID:         userID,
		Email:          email,
		Amount:         req.Amount,
		Channel:        psp.Channel(req.Channel),
		IdempotencyKey: r.Header.Get("Idempotency-Key"),
	})
	if err != nil {
		d.writeServiceError(w, err)
		return
	}

	status := http.StatusCreated
	if p.State == payments.StateAwaitingConfirmation {
		status = http.StatusAccepted
	}
	httpx.WriteJSON(w, status, toPaymentResponse(p))
}

// handleTransfer handles POST /v1/transfers. P2P settles synchronously and
// returns 201.
func (d Deps) handleTransfer(w http.ResponseWriter, r *http.Request) {
	userID, ok := userFromRequest(w, r)
	if !ok {
		return
	}
	var req transferRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Amount <= 0 || req.RecipientHandle == "" {
		httpx.WriteError(w, http.StatusUnprocessableEntity, "invalid_request")
		return
	}

	recipientID, err := d.Identity.ResolveHandle(r.Context(), req.RecipientHandle)
	if err != nil {
		// Unknown recipient is a client error, not a server fault.
		httpx.WriteError(w, http.StatusUnprocessableEntity, "unknown_recipient")
		return
	}

	in := payments.TransferInput{
		SenderUserID:    userID,
		RecipientUserID: recipientID,
		Amount:          req.Amount,
		IdempotencyKey:  r.Header.Get("Idempotency-Key"),
	}
	needsApproval, ok := d.moneySession(w, r)
	if !ok {
		return
	}
	if needsApproval {
		d.approvedTransfer(w, r, in, req.RecipientHandle)
		return
	}
	p, err := d.Payments.Transfer(r.Context(), in)
	if err != nil {
		d.writeServiceError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, toPaymentResponse(p))
}

// handleWithdrawal handles POST /v1/withdrawals. Payouts are asynchronous and
// return 202.
func (d Deps) handleWithdrawal(w http.ResponseWriter, r *http.Request) {
	userID, ok := userFromRequest(w, r)
	if !ok {
		return
	}
	var req withdrawalRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Amount <= 0 || req.AccountNumber == "" || req.BankCode == "" {
		httpx.WriteError(w, http.StatusUnprocessableEntity, "invalid_request")
		return
	}

	needsApproval, ok := d.moneySession(w, r)
	if !ok {
		return
	}
	if needsApproval {
		// Approving a withdrawal needs the account name looked up by the server
		// (ADR 0016 §3), which is not built yet. Refuse rather than pay out
		// without an approval.
		httpx.WriteError(w, http.StatusNotImplemented, "withdrawals_unavailable")
		return
	}

	p, err := d.Payments.Withdraw(r.Context(), payments.WithdrawalInput{
		UserID:         userID,
		Amount:         req.Amount,
		AccountName:    req.AccountName,
		AccountNumber:  req.AccountNumber,
		BankCode:       req.BankCode,
		IdempotencyKey: r.Header.Get("Idempotency-Key"),
	})
	if err != nil {
		d.writeServiceError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, toPaymentResponse(p))
}

// handleGetPayment handles GET /v1/payments/{id}. A payment is only visible to
// the user who owns it; a payment belonging to someone else is reported as
// not-found so its existence is not leaked.
func (d Deps) handleGetPayment(w http.ResponseWriter, r *http.Request) {
	userID, ok := userFromRequest(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "id")
	p, err := d.Payments.Get(r.Context(), id)
	if err != nil {
		d.writeServiceError(w, err)
		return
	}
	if p.UserID != userID {
		httpx.WriteError(w, http.StatusNotFound, "not_found")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, toPaymentResponse(p))
}

// decodeJSON decodes the request body into dst, replying 400 on failure.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := dec.Decode(dst); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_json")
		return false
	}
	return true
}

// userFromRequest returns the authenticated user id, which requireAuth places
// in the request context after resolving the bearer token.
func userFromRequest(w http.ResponseWriter, r *http.Request) (string, bool) {
	userID, ok := UserIDFrom(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthenticated")
		return "", false
	}
	return userID, true
}

// writeServiceError maps domain errors to HTTP status codes.
func (d Deps) writeServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, payments.ErrInsufficientFunds):
		httpx.WriteError(w, http.StatusUnprocessableEntity, "insufficient_funds")
	case errors.Is(err, payments.ErrKYCRequired):
		httpx.WriteError(w, http.StatusUnprocessableEntity, "kyc_required")
	case errors.Is(err, payments.ErrLimitExceeded):
		httpx.WriteError(w, http.StatusUnprocessableEntity, "limit_exceeded")
	case errors.Is(err, payments.ErrWalletFrozen):
		httpx.WriteError(w, http.StatusUnprocessableEntity, "wallet_frozen")
	case errors.Is(err, payments.ErrNotFound):
		httpx.WriteError(w, http.StatusNotFound, "not_found")
	default:
		d.Log.Error("request failed", "error", err)
		httpx.WriteError(w, http.StatusInternalServerError, "internal_error")
	}
}
