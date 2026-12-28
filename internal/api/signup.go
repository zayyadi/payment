package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"payments/internal/identity"
	"payments/internal/otp"
	"payments/internal/platform/httpx"
)

// Signup is the phone-first signup surface (ADR 0015 §6), satisfied by
// *identity.Signup.
type Signup interface {
	Start(ctx context.Context, phone string) (string, error)
	Verify(ctx context.Context, otpID, code string) (string, error)
	Complete(ctx context.Context, in identity.CompleteSignupInput) (*identity.User, *identity.TokenPair, error)
}

// otpLifetimeSeconds is reported to the app so it can show a countdown; it
// matches otp.DefaultTTL.
const otpLifetimeSeconds = int(otp.DefaultTTL / time.Second)

type signupStartRequest struct {
	Phone string `json:"phone"`
}

type signupStartResponse struct {
	OTPID     string `json:"otp_id"`
	ExpiresIn int    `json:"expires_in"` // seconds
}

type signupVerifyRequest struct {
	OTPID string `json:"otp_id"`
	Code  string `json:"code"`
}

type signupVerifyResponse struct {
	SignupToken string `json:"signup_token"`
}

type deviceRequest struct {
	PublicKey         string `json:"public_key"`
	ApprovalPublicKey string `json:"approval_public_key"`
	Platform          string `json:"platform"`
	Model             string `json:"model"`
}

type signupCompleteRequest struct {
	SignupToken string        `json:"signup_token"`
	Handle      string        `json:"handle"`
	Password    string        `json:"password"`
	Device      deviceRequest `json:"device"`
}

// tokenPairResponse is returned by every device login (signup, login, refresh).
type tokenPairResponse struct {
	AccessToken      string       `json:"access_token"`
	AccessExpiresAt  time.Time    `json:"access_expires_at"`
	RefreshToken     string       `json:"refresh_token"`
	RefreshExpiresAt time.Time    `json:"refresh_expires_at"`
	DeviceID         string       `json:"device_id"`
	User             userResponse `json:"user"`
}

// handleSignupStart handles POST /v1/auth/signup/start. It answers 202 the same
// way whether or not the number already has an account.
func (d Deps) handleSignupStart(w http.ResponseWriter, r *http.Request) {
	if d.Signup == nil {
		httpx.WriteError(w, http.StatusNotImplemented, "signup_unavailable")
		return
	}
	var req signupStartRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	id, err := d.Signup.Start(r.Context(), req.Phone)
	if err != nil {
		d.writeSignupError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, signupStartResponse{OTPID: id, ExpiresIn: otpLifetimeSeconds})
}

// handleSignupVerify handles POST /v1/auth/signup/verify.
func (d Deps) handleSignupVerify(w http.ResponseWriter, r *http.Request) {
	if d.Signup == nil {
		httpx.WriteError(w, http.StatusNotImplemented, "signup_unavailable")
		return
	}
	var req signupVerifyRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	token, err := d.Signup.Verify(r.Context(), req.OTPID, req.Code)
	if err != nil {
		d.writeSignupError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, signupVerifyResponse{SignupToken: token})
}

// handleSignupComplete handles POST /v1/auth/signup/complete.
func (d Deps) handleSignupComplete(w http.ResponseWriter, r *http.Request) {
	if d.Signup == nil {
		httpx.WriteError(w, http.StatusNotImplemented, "signup_unavailable")
		return
	}
	var req signupCompleteRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	u, pair, err := d.Signup.Complete(r.Context(), identity.CompleteSignupInput{
		SignupToken: req.SignupToken,
		Handle:      req.Handle,
		Password:    req.Password,
		Device: identity.DeviceInput{
			PublicKey:         req.Device.PublicKey,
			ApprovalPublicKey: req.Device.ApprovalPublicKey,
			Platform:          req.Device.Platform,
			Model:             req.Device.Model,
		},
	})
	if err != nil {
		d.writeSignupError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, tokenPairResponse{
		AccessToken: pair.AccessToken, AccessExpiresAt: pair.AccessExpiresAt.UTC(),
		RefreshToken: pair.RefreshToken, RefreshExpiresAt: pair.RefreshExpiresAt.UTC(),
		DeviceID: pair.DeviceID, User: toUserResponse(u),
	})
}

// writeSignupError maps signup and one-time-code errors. Unknown, wrong, used
// and expired codes all read invalid_code so a caller learns nothing about
// which challenges exist.
func (d Deps) writeSignupError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, otp.ErrInvalidCode), errors.Is(err, otp.ErrNotFound), errors.Is(err, otp.ErrExpired):
		httpx.WriteError(w, http.StatusUnprocessableEntity, "invalid_code")
	case errors.Is(err, otp.ErrLocked):
		httpx.WriteError(w, http.StatusTooManyRequests, "too_many_attempts")
	case errors.Is(err, otp.ErrRateLimited):
		httpx.WriteError(w, http.StatusTooManyRequests, "rate_limited")
	case errors.Is(err, otp.ErrBudgetExhausted):
		d.Log.Error("otp daily SMS budget exhausted")
		httpx.WriteError(w, http.StatusServiceUnavailable, "sms_unavailable")
	case errors.Is(err, identity.ErrInvalidSignupToken):
		httpx.WriteError(w, http.StatusUnauthorized, "invalid_signup_token")
	default:
		d.writeAuthError(w, err)
	}
}
