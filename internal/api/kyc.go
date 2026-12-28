package api

import (
	"context"
	"errors"
	"net/http"

	"payments/internal/identity"
	"payments/internal/kyc"
	"payments/internal/platform/httpx"
)

// KYC is the identity-verification surface the API depends on. Satisfied by
// *kyc.Service.
type KYC interface {
	Submit(ctx context.Context, in kyc.SubmitInput) (*identity.User, error)
}

// handleKYC handles POST /v1/kyc. The caller submits a BVN and/or NIN; on
// success their KYC tier is raised and the updated user is returned.
func (d Deps) handleKYC(w http.ResponseWriter, r *http.Request) {
	userID, ok := userFromRequest(w, r)
	if !ok {
		return
	}
	if d.KYC == nil {
		httpx.WriteError(w, http.StatusNotImplemented, "kyc_unavailable")
		return
	}
	var req kycRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	u, err := d.KYC.Submit(r.Context(), kyc.SubmitInput{
		UserID:    userID,
		BVN:       req.BVN,
		NIN:       req.NIN,
		FirstName: req.FirstName,
		LastName:  req.LastName,
		DOB:       req.DOB,
	})
	if err != nil {
		d.writeKYCError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, toUserResponse(u))
}

// writeKYCError maps KYC errors to status codes.
func (d Deps) writeKYCError(w http.ResponseWriter, err error) {
	var ve kyc.ValidationError
	switch {
	case errors.As(err, &ve):
		httpx.WriteJSON(w, http.StatusUnprocessableEntity, httpx.ErrorBody{
			Error: "invalid_" + ve.Field,
			Data:  map[string]string{"message": ve.Reason},
		})
	case errors.Is(err, kyc.ErrNoDocuments):
		httpx.WriteError(w, http.StatusUnprocessableEntity, "no_documents")
	case errors.Is(err, kyc.ErrNotVerified):
		httpx.WriteJSON(w, http.StatusUnprocessableEntity, httpx.ErrorBody{
			Error: "verification_failed",
			Data:  map[string]string{"message": err.Error()},
		})
	default:
		d.Log.Error("kyc request failed", "error", err)
		httpx.WriteError(w, http.StatusInternalServerError, "internal_error")
	}
}
