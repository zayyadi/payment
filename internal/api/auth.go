package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"payments/internal/identity"
	"payments/internal/platform/httpx"
	"payments/internal/totp"
)

// Identity is the authentication surface the API depends on. It is satisfied by
// *identity.Service.
type Identity interface {
	Register(ctx context.Context, in identity.RegisterInput) (*identity.User, string, error)
	Login(ctx context.Context, identifier, password string) (*identity.User, string, error)
	ResolveSession(ctx context.Context, token string) (*identity.User, error)
	ResolveSessionDetail(ctx context.Context, token string) (*identity.User, *identity.Session, error)
	ResolveHandle(ctx context.Context, handle string) (string, error)
	Logout(ctx context.Context, token string) error
}

// handleRegister handles POST /v1/auth/register.
func (d Deps) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req registerRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	u, token, err := d.Identity.Register(r.Context(), identity.RegisterInput{
		Handle:   req.Handle,
		Email:    req.Email,
		Phone:    req.Phone,
		Password: req.Password,
	})
	if err != nil {
		d.writeAuthError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, authResponse{Token: token, User: toUserResponse(u)})
}

// handleLogin handles POST /v1/auth/login.
func (d Deps) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Identifier == "" || req.Password == "" {
		httpx.WriteError(w, http.StatusUnprocessableEntity, "invalid_request")
		return
	}
	// The mobile app logs in with a device (ADR 0015); other clients keep the
	// legacy password-only login until the cut-over.
	if req.DeviceID != "" || req.Device != nil {
		if !d.deviceAuthOrUnavailable(w) {
			return
		}
		d.handleDeviceLogin(w, r, req)
		return
	}
	u, token, err := d.Identity.Login(r.Context(), req.Identifier, req.Password)
	if err != nil {
		d.writeAuthError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, authResponse{Token: token, User: toUserResponse(u)})
}

// handleLogout handles POST /v1/auth/logout. It revokes the caller's session.
func (d Deps) handleLogout(w http.ResponseWriter, r *http.Request) {
	logout := d.Identity.Logout
	if d.DeviceAuth != nil {
		logout = d.DeviceAuth.Logout // revokes the whole family of a device session
	}
	if err := logout(r.Context(), bearerToken(r)); err != nil {
		d.Log.Error("logout failed", "error", err)
		httpx.WriteError(w, http.StatusInternalServerError, "internal_error")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// requireAuth resolves the bearer token to a user and puts the user id in the
// request context. It rejects missing or invalid sessions with 401.
func (d Deps) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := bearerToken(r)
		if token == "" {
			httpx.WriteError(w, http.StatusUnauthorized, "unauthenticated")
			return
		}
		u, sess, err := d.Identity.ResolveSessionDetail(r.Context(), token)
		if err != nil {
			if errors.Is(err, identity.ErrSessionInvalid) {
				httpx.WriteError(w, http.StatusUnauthorized, "unauthenticated")
				return
			}
			d.Log.Error("auth: resolve session", "error", err)
			httpx.WriteError(w, http.StatusInternalServerError, "internal_error")
			return
		}
		next.ServeHTTP(w, r.WithContext(withSession(withUser(r.Context(), u), sess)))
	})
}

// requireAdmin allows only callers whose user id is in the configured admin
// set. It must run after requireAuth. It deliberately ignores the email:
// emails are not verified, so matching on one let anyone who registered an
// admin's address become an admin.
func (d Deps) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, ok := UserFrom(r.Context())
		if !ok {
			httpx.WriteError(w, http.StatusUnauthorized, "unauthenticated")
			return
		}
		if _, isAdmin := d.AdminUserIDs[u.ID]; !isAdmin {
			httpx.WriteError(w, http.StatusForbidden, "forbidden")
			return
		}
		// If this admin has enabled 2-factor, require a valid TOTP code.
		if u.TOTPEnabled && !totp.Verify(u.TOTPSecret, r.Header.Get("X-TOTP-Code"), time.Now()) {
			httpx.WriteError(w, http.StatusUnauthorized, "totp_required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// writeAuthError maps identity errors to status codes in one place.
func (d Deps) writeAuthError(w http.ResponseWriter, err error) {
	var ve identity.ValidationError
	switch {
	case errors.As(err, &ve):
		httpx.WriteJSON(w, http.StatusUnprocessableEntity, httpx.ErrorBody{
			Error: "invalid_" + ve.Field,
			Data:  map[string]string{"message": ve.Reason},
		})
	case errors.Is(err, identity.ErrHandleTaken):
		httpx.WriteError(w, http.StatusConflict, "handle_taken")
	case errors.Is(err, identity.ErrEmailTaken):
		httpx.WriteError(w, http.StatusConflict, "email_taken")
	case errors.Is(err, identity.ErrPhoneTaken):
		httpx.WriteError(w, http.StatusConflict, "phone_taken")
	case errors.Is(err, identity.ErrInvalidCredentials):
		httpx.WriteError(w, http.StatusUnauthorized, "invalid_credentials")
	default:
		d.Log.Error("auth request failed", "error", err)
		httpx.WriteError(w, http.StatusInternalServerError, "internal_error")
	}
}

// bearerToken extracts the token from an "Authorization: Bearer <token>" header.
func bearerToken(r *http.Request) string {
	const prefix = "Bearer "
	h := r.Header.Get("Authorization")
	if len(h) <= len(prefix) || !strings.EqualFold(h[:len(prefix)], prefix) {
		return ""
	}
	return strings.TrimSpace(h[len(prefix):])
}

// --- request-context user ---------------------------------------------------

type ctxKey int

const userKey ctxKey = iota

func withUser(ctx context.Context, u *identity.User) context.Context {
	return context.WithValue(ctx, userKey, u)
}

// UserFrom returns the authenticated user stored in the context.
func UserFrom(ctx context.Context) (*identity.User, bool) {
	u, ok := ctx.Value(userKey).(*identity.User)
	return u, ok && u != nil
}

// UserIDFrom returns the authenticated user id stored in the context.
func UserIDFrom(ctx context.Context) (string, bool) {
	u, ok := UserFrom(ctx)
	if !ok {
		return "", false
	}
	return u.ID, true
}

// authenticatedUserID returns the context user id for the idempotency hash ("" if
// unauthenticated).
func authenticatedUserID(ctx context.Context) string {
	id, _ := UserIDFrom(ctx)
	return id
}
