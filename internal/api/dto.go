// Package api exposes the HTTP surface: routing, request/response DTOs and
// handlers. It is the only package that knows about HTTP status codes; the
// domain packages speak in terms of errors and states.
package api

import (
	"time"

	"payments/internal/identity"
	"payments/internal/payments"
)

// registerRequest is the body of POST /v1/auth/register.
type registerRequest struct {
	Handle   string `json:"handle"`
	Email    string `json:"email"`
	Phone    string `json:"phone"`
	Password string `json:"password"`
}

// loginRequest is the body of POST /v1/auth/login.
type loginRequest struct {
	Identifier string `json:"identifier"` // email, phone or @handle
	Password   string `json:"password"`
	// Device login (ADR 0015): device_id for the active device, or device for a
	// new one, plus a nonce from GET /v1/auth/nonce and the device signature.
	DeviceID  string         `json:"device_id,omitempty"`
	Device    *deviceRequest `json:"device,omitempty"`
	Nonce     string         `json:"nonce,omitempty"`
	Signature string         `json:"signature,omitempty"`
}

// authResponse is returned by register and login.
type authResponse struct {
	Token string       `json:"token"`
	User  userResponse `json:"user"`
}

// userResponse is the public representation of a user (never the password hash).
type userResponse struct {
	ID        string `json:"id"`
	Handle    string `json:"handle"`
	Email     string `json:"email,omitempty"` // absent until the user adds one
	Phone     string `json:"phone"`
	KYCTier   int    `json:"kyc_tier"`
	KYCStatus string `json:"kyc_status"`
}

// toUserResponse maps a domain user to its wire form.
func toUserResponse(u *identity.User) userResponse {
	return userResponse{
		ID:        u.ID,
		Handle:    u.Handle,
		Email:     u.Email,
		Phone:     u.Phone,
		KYCTier:   u.KYCTier,
		KYCStatus: u.KYCStatus,
	}
}

// topUpRequest is the body of POST /v1/topups.
type topUpRequest struct {
	Amount  int64  `json:"amount"`
	Channel string `json:"channel"`
	Email   string `json:"email,omitempty"`
}

// transferRequest is the body of POST /v1/transfers.
type transferRequest struct {
	RecipientHandle string `json:"recipient_handle"`
	Amount          int64  `json:"amount"`
}

// withdrawalRequest is the body of POST /v1/withdrawals.
type withdrawalRequest struct {
	Amount        int64  `json:"amount"`
	AccountName   string `json:"account_name"`
	AccountNumber string `json:"account_number"`
	BankCode      string `json:"bank_code"`
}

// adminActionRequest is the body of admin actions.
type adminActionRequest struct {
	Reason string `json:"reason"`
}

// grantTierRequest is the body of POST /v1/admin/users/{userID}/kyc.
type grantTierRequest struct {
	Tier   int    `json:"tier"`
	Reason string `json:"reason"`
}

// totpConfirmRequest is the body of POST /v1/admin/totp/confirm.
type totpConfirmRequest struct {
	Code string `json:"code"`
}

// reconRunRequest is the body of POST /v1/admin/recon/run.
type reconRunRequest struct {
	Date string `json:"date"`
	From string `json:"from"`
	To   string `json:"to"`
}

// creditAlertRequest is the body of PUT /v1/triggers/credit-alert.
type creditAlertRequest struct {
	ThresholdKobo int64 `json:"threshold_kobo"`
}

// kycRequest is the body of POST /v1/kyc. At least one of bvn/nin is required.
type kycRequest struct {
	BVN       string `json:"bvn"`
	NIN       string `json:"nin"`
	FirstName string `json:"first_name,omitempty"`
	LastName  string `json:"last_name,omitempty"`
	DOB       string `json:"dob,omitempty"`
}

// paymentResponse is the JSON representation of a payment.
type paymentResponse struct {
	ID            string    `json:"id"`
	Kind          string    `json:"kind"`
	State         string    `json:"state"`
	Amount        int64     `json:"amount"`
	Currency      string    `json:"currency"`
	Reference     string    `json:"reference"`
	ProviderRef   string    `json:"provider_ref,omitempty"`
	FailureReason string    `json:"failure_reason,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// toPaymentResponse maps a domain payment to its wire form.
func toPaymentResponse(p *payments.Payment) paymentResponse {
	return paymentResponse{
		ID:            p.ID,
		Kind:          string(p.Kind),
		State:         string(p.State),
		Amount:        p.Amount,
		Currency:      p.Currency,
		Reference:     p.Reference,
		ProviderRef:   p.ProviderRef,
		FailureReason: p.FailureReason,
		CreatedAt:     p.CreatedAt,
		UpdatedAt:     p.UpdatedAt,
	}
}
