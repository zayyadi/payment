package api

import (
	"bytes"
	"context"
	"errors"
	"html/template"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"payments/internal/approvals"
	"payments/internal/identity"
	"payments/internal/platform/httpx"
)

// DeviceAuth is the device login, refresh and enrollment surface (ADR 0015),
// satisfied by *identity.DeviceAuth.
type DeviceAuth interface {
	NewNonce(ctx context.Context) (string, time.Time, error)
	Login(ctx context.Context, in identity.DeviceLoginInput) (*identity.DeviceLoginResult, error)
	Refresh(ctx context.Context, in identity.RefreshInput) (*identity.TokenPair, error)
	Logout(ctx context.Context, accessToken string) error
	LogoutAll(ctx context.Context, userID string) error
	EnrollmentOTP(ctx context.Context, step identity.EnrollmentStep, code string) (*identity.Enrollment, error)
	EnrollmentStatus(ctx context.Context, id string) (*identity.Enrollment, error)
	CompleteEnrollment(ctx context.Context, step identity.EnrollmentStep) (*identity.User, *identity.TokenPair, error)
	DecideLiveness(ctx context.Context, enrollmentID string, passed bool) (*identity.Enrollment, error)
	OpenLivenessEnrollments(ctx context.Context) ([]*identity.Enrollment, error)
	VerifyRequest(ctx context.Context, sess *identity.Session, p identity.RequestProof) error
	Now() time.Time
}

// BalanceReader returns an account's balance in kobo (ledger.SQLStore).
type BalanceReader interface {
	Balance(ctx context.Context, accountID string) (int64, error)
}

// maxSignedBody bounds the body read for request signing.
const maxSignedBody = 1 << 20

// --- wire types ------------------------------------------------------------------

type nonceResponse struct {
	Nonce     string    `json:"nonce"`
	ExpiresAt time.Time `json:"expires_at"`
}

type refreshRequest struct {
	RefreshToken string `json:"refresh_token"`
	DeviceID     string `json:"device_id"`
	Nonce        string `json:"nonce"`
	Signature    string `json:"signature"`
}

type enrollmentStepRequest struct {
	Nonce     string `json:"nonce"`
	Signature string `json:"signature"`
	Code      string `json:"code,omitempty"`
}

type enrollmentResponse struct {
	EnrollmentID     string   `json:"enrollment_id"`
	Status           string   `json:"status"` // OPEN | COMPLETED | CANCELLED | EXPIRED
	Steps            []string `json:"steps"`
	LivenessFailures int      `json:"liveness_failures"`
	ExpiresAt        string   `json:"expires_at"`
}

type meResponse struct {
	User        userResponse `json:"user"`
	BalanceKobo *int64       `json:"balance_kobo,omitempty"`
	DeviceID    string       `json:"device_id,omitempty"`
	// Approval is present on device sessions (ADR 0016).
	Approval *approvalStatus `json:"approval,omitempty"`
}

func (d Deps) toEnrollment(e *identity.Enrollment) enrollmentResponse {
	status := "OPEN"
	switch {
	case !e.CompletedAt.IsZero():
		status = "COMPLETED"
	case !e.CancelledAt.IsZero():
		status = "CANCELLED"
	case !d.now().Before(e.ExpiresAt):
		status = "EXPIRED"
	}
	return enrollmentResponse{EnrollmentID: e.ID, Status: status, Steps: e.Steps(),
		LivenessFailures: e.LivenessFailures, ExpiresAt: e.ExpiresAt.UTC().Format(time.RFC3339)}
}

func toTokenPair(u *identity.User, p *identity.TokenPair) tokenPairResponse {
	return tokenPairResponse{
		AccessToken: p.AccessToken, AccessExpiresAt: p.AccessExpiresAt.UTC(),
		RefreshToken: p.RefreshToken, RefreshExpiresAt: p.RefreshExpiresAt.UTC(),
		DeviceID: p.DeviceID, User: toUserResponse(u),
	}
}

func (d Deps) now() time.Time {
	if d.DeviceAuth != nil {
		return d.DeviceAuth.Now()
	}
	return time.Now().UTC()
}

// --- handlers ----------------------------------------------------------------------

func (d Deps) deviceAuthOrUnavailable(w http.ResponseWriter) bool {
	if d.DeviceAuth == nil {
		httpx.WriteError(w, http.StatusNotImplemented, "device_auth_unavailable")
		return false
	}
	return true
}

// handleNonce handles GET /v1/auth/nonce.
func (d Deps) handleNonce(w http.ResponseWriter, r *http.Request) {
	if !d.deviceAuthOrUnavailable(w) {
		return
	}
	n, exp, err := d.DeviceAuth.NewNonce(r.Context())
	if err != nil {
		d.writeDeviceAuthError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, nonceResponse{Nonce: n, ExpiresAt: exp.UTC()})
}

// handleDeviceLogin is POST /v1/auth/login with device fields.
func (d Deps) handleDeviceLogin(w http.ResponseWriter, r *http.Request, req loginRequest) {
	in := identity.DeviceLoginInput{Identifier: req.Identifier, Password: req.Password,
		DeviceID: req.DeviceID, Nonce: req.Nonce, Signature: req.Signature}
	if req.Device != nil {
		in.NewDevice = &identity.DeviceInput{PublicKey: req.Device.PublicKey, ApprovalPublicKey: req.Device.ApprovalPublicKey,
			Platform: req.Device.Platform, Model: req.Device.Model}
	}
	res, err := d.DeviceAuth.Login(r.Context(), in)
	if err != nil {
		d.writeDeviceAuthError(w, err)
		return
	}
	if res.Enrollment != nil {
		httpx.WriteJSON(w, http.StatusAccepted, d.toEnrollment(res.Enrollment))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, toTokenPair(res.User, res.Pair))
}

// handleRefresh handles POST /v1/auth/refresh.
func (d Deps) handleRefresh(w http.ResponseWriter, r *http.Request) {
	if !d.deviceAuthOrUnavailable(w) {
		return
	}
	var req refreshRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	pair, err := d.DeviceAuth.Refresh(r.Context(), identity.RefreshInput{RefreshToken: req.RefreshToken,
		DeviceID: req.DeviceID, Nonce: req.Nonce, Signature: req.Signature})
	if err != nil {
		d.writeDeviceAuthError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"access_token": pair.AccessToken, "access_expires_at": pair.AccessExpiresAt.UTC(),
		"refresh_token": pair.RefreshToken, "refresh_expires_at": pair.RefreshExpiresAt.UTC(),
		"device_id": pair.DeviceID,
	})
}

// handleLogoutAll handles POST /v1/auth/logout-all.
func (d Deps) handleLogoutAll(w http.ResponseWriter, r *http.Request) {
	if !d.deviceAuthOrUnavailable(w) {
		return
	}
	userID, ok := userFromRequest(w, r)
	if !ok {
		return
	}
	if err := d.DeviceAuth.LogoutAll(r.Context(), userID); err != nil {
		d.writeDeviceAuthError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (d Deps) enrollmentStep(w http.ResponseWriter, r *http.Request) (identity.EnrollmentStep, string, bool) {
	var req enrollmentStepRequest
	if !d.deviceAuthOrUnavailable(w) || !decodeJSON(w, r, &req) {
		return identity.EnrollmentStep{}, "", false
	}
	return identity.EnrollmentStep{EnrollmentID: chi.URLParam(r, "id"), Nonce: req.Nonce, Signature: req.Signature}, req.Code, true
}

// handleEnrollmentOTP handles POST /v1/devices/enrollments/{id}/otp.
func (d Deps) handleEnrollmentOTP(w http.ResponseWriter, r *http.Request) {
	step, code, ok := d.enrollmentStep(w, r)
	if !ok {
		return
	}
	e, err := d.DeviceAuth.EnrollmentOTP(r.Context(), step, code)
	if err != nil {
		d.writeDeviceAuthError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, d.toEnrollment(e))
}

// handleEnrollmentStatus handles GET /v1/devices/enrollments/{id}.
func (d Deps) handleEnrollmentStatus(w http.ResponseWriter, r *http.Request) {
	if !d.deviceAuthOrUnavailable(w) {
		return
	}
	e, err := d.DeviceAuth.EnrollmentStatus(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		d.writeDeviceAuthError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, d.toEnrollment(e))
}

// handleEnrollmentComplete handles POST /v1/devices/enrollments/{id}/complete.
func (d Deps) handleEnrollmentComplete(w http.ResponseWriter, r *http.Request) {
	step, _, ok := d.enrollmentStep(w, r)
	if !ok {
		return
	}
	u, pair, err := d.DeviceAuth.CompleteEnrollment(r.Context(), step)
	if err != nil {
		d.writeDeviceAuthError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, toTokenPair(u, pair))
}

// handleMe handles GET /v1/me: the caller's profile and wallet balance.
func (d Deps) handleMe(w http.ResponseWriter, r *http.Request) {
	u, ok := UserFrom(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthenticated")
		return
	}
	out := meResponse{User: toUserResponse(u)}
	if sess, ok := SessionFrom(r.Context()); ok {
		out.DeviceID = sess.DeviceID
		if d.Approvals != nil && sess.Kind == identity.SessionKindDevice {
			st, err := d.Approvals.Status(r.Context(), u.ID, sess.DeviceID)
			if err != nil {
				d.writeApprovalError(w, err)
				return
			}
			out.Approval = &approvalStatus{PINSet: st.PINSet, PINLocked: st.PINLocked, PINSetupOpen: st.PINSetupOpen, ApprovalKey: st.ApprovalKey}
		}
	}
	if d.Balances != nil && d.Accounts != nil {
		acct, err := d.Accounts.UserWallet(r.Context(), u.ID)
		if err != nil {
			d.writeServiceError(w, err)
			return
		}
		bal, err := d.Balances.Balance(r.Context(), acct)
		if err != nil {
			d.writeServiceError(w, err)
			return
		}
		out.BalanceKobo = &bal
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, out)
}

// writeDeviceAuthError maps device-auth errors; others fall through to the
// signup and auth mappings.
func (d Deps) writeDeviceAuthError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, identity.ErrInvalidNonce):
		httpx.WriteError(w, http.StatusUnauthorized, "invalid_nonce")
	case errors.Is(err, identity.ErrDeviceProof):
		httpx.WriteError(w, http.StatusUnauthorized, "device_proof_required")
	case errors.Is(err, identity.ErrDeviceNotActive):
		httpx.WriteError(w, http.StatusUnauthorized, "device_not_active")
	case errors.Is(err, identity.ErrInvalidRefresh):
		httpx.WriteError(w, http.StatusUnauthorized, "invalid_refresh_token")
	case errors.Is(err, identity.ErrRefreshReused):
		d.Log.Warn("refresh token reuse; family revoked")
		httpx.WriteError(w, http.StatusUnauthorized, "refresh_token_reused")
	case errors.Is(err, identity.ErrSecurityHold):
		httpx.WriteError(w, http.StatusForbidden, "security_hold")
	case errors.Is(err, identity.ErrEnrollmentInvalid):
		httpx.WriteError(w, http.StatusNotFound, "enrollment_invalid")
	case errors.Is(err, identity.ErrEnrollmentIncomplete):
		httpx.WriteError(w, http.StatusConflict, "enrollment_incomplete")
	default:
		d.writeSignupError(w, err)
	}
}

// --- middleware ----------------------------------------------------------------------

// serverTime stamps X-Server-Time (unix seconds) on every response, so the app
// can correct for a wrong phone clock (ADR 0015 §4).
func (d Deps) serverTime(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Server-Time", strconv.FormatInt(d.now().Unix(), 10))
		next.ServeHTTP(w, r)
	})
}

// requireDeviceProof makes every state-changing request on a device session
// carry a signature from that session's device (ADR 0015 §4). Legacy sessions
// pass until the cut-over migration retires them. It fails closed: a device
// session without a DeviceAuth service is refused.
func (d Deps) requireDeviceProof(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sess, ok := SessionFrom(r.Context())
		if !ok || sess.Kind != identity.SessionKindDevice ||
			r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		if d.DeviceAuth == nil {
			httpx.WriteError(w, http.StatusUnauthorized, "device_proof_required")
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, maxSignedBody+1))
		if err != nil || len(body) > maxSignedBody {
			httpx.WriteError(w, http.StatusRequestEntityTooLarge, "body_too_large")
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		err = d.DeviceAuth.VerifyRequest(r.Context(), sess, identity.RequestProof{
			DeviceID:  r.Header.Get("X-Device-Id"),
			Timestamp: r.Header.Get("X-Device-Ts"),
			Signature: r.Header.Get("X-Device-Signature"),
			Method:    r.Method,
			Path:      r.URL.Path,
			IdemKey:   r.Header.Get("Idempotency-Key"),
			Body:      body,
		})
		switch {
		case err == nil:
			next.ServeHTTP(w, r)
		case errors.Is(err, identity.ErrClockSkew):
			httpx.WriteJSON(w, http.StatusUnauthorized, httpx.ErrorBody{Error: "clock_skew",
				Data: map[string]string{"server_time": strconv.FormatInt(d.now().Unix(), 10)}})
		case errors.Is(err, identity.ErrDeviceProof), errors.Is(err, identity.ErrDeviceNotActive):
			d.writeDeviceAuthError(w, err)
		default:
			d.Log.Error("device proof", "error", err)
			httpx.WriteError(w, http.StatusInternalServerError, "internal_error")
		}
	})
}

// --- /dev/liveness (prototype stand-in for a selfie match) ----------------------------

var devLivenessPage = template.Must(template.New("liveness").Funcs(template.FuncMap{
	"wat": func(t time.Time) string { return t.In(watLocation).Format("15:04:05 WAT") },
}).Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="refresh" content="5">
<title>Simulated liveness</title>
<style>
body{font-family:system-ui,sans-serif;max-width:640px;margin:24px auto;padding:0 16px;color:#111}
.warn{background:#fff4e5;border:1px solid #f5a623;padding:8px 12px;border-radius:6px}
.card{border:1px solid #ddd;border-radius:10px;padding:10px 12px;margin:10px 0}
button{padding:6px 14px;font-size:15px;margin-right:8px}
.muted{color:#666;font-size:13px}
</style></head><body>
<h1>Simulated liveness</h1>
<p class="warn">Prototype only. A new phone signing in, or a PIN being reset,
waits here for a selfie match; pass or fail it by hand. Three failures cancel it
and hold the account for 24 hours.</p>
{{range .}}<div class="card">
<div><b>{{.UserID}}</b> {{.What}}</div>
<div class="muted">started {{wat .CreatedAt}} · failures {{.Failures}}</div>
<form method="post" action="/dev/liveness/{{.ID}}/pass" style="display:inline"><button>Pass</button></form>
<form method="post" action="/dev/liveness/{{.ID}}/fail" style="display:inline"><button>Fail</button></form>
</div>{{else}}<p>Nothing is waiting. This page refreshes every 5 s.</p>{{end}}
</body></html>`))

// livenessCheck is one card on the /dev/liveness page.
type livenessCheck struct {
	ID, UserID, What string
	CreatedAt        time.Time
	Failures         int
}

func (d Deps) livenessChecks(ctx context.Context) ([]livenessCheck, error) {
	var out []livenessCheck
	enrollments, err := d.DeviceAuth.OpenLivenessEnrollments(ctx)
	if err != nil {
		return nil, err
	}
	for _, e := range enrollments {
		out = append(out, livenessCheck{e.ID, e.UserID, "on new device " + e.DeviceID, e.CreatedAt, e.LivenessFailures})
	}
	if d.PINResets == nil {
		return out, nil
	}
	resets, err := d.PINResets.AwaitingLiveness(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range resets {
		out = append(out, livenessCheck{r.ID, r.UserID, "resetting the PIN", r.CreatedAt, r.LivenessFailures})
	}
	return out, nil
}

// handleDevLiveness serves GET /dev/liveness.
func (d Deps) handleDevLiveness(w http.ResponseWriter, r *http.Request) {
	list, err := d.livenessChecks(r.Context())
	if err != nil {
		d.Log.Error("dev liveness list", "error", err)
		httpx.WriteError(w, http.StatusInternalServerError, "internal_error")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := devLivenessPage.Execute(w, list); err != nil {
		d.Log.Error("render dev liveness page", "error", err)
	}
}

// handleDevLivenessDecision handles POST /dev/liveness/{id}/{pass|fail}.
func (d Deps) handleDevLivenessDecision(w http.ResponseWriter, r *http.Request) {
	passed := chi.URLParam(r, "decision") == "pass"
	if !passed && chi.URLParam(r, "decision") != "fail" {
		httpx.WriteError(w, http.StatusNotFound, "not_found")
		return
	}
	id := chi.URLParam(r, "id")
	if d.PINResets != nil && strings.HasPrefix(id, approvals.PINResetIDPrefix) {
		if err := d.PINResets.DecideLiveness(r.Context(), id, passed); err != nil {
			d.writePINResetError(w, err)
			return
		}
		http.Redirect(w, r, "/dev/liveness", http.StatusSeeOther)
		return
	}
	if _, err := d.DeviceAuth.DecideLiveness(r.Context(), id, passed); err != nil {
		d.writeDeviceAuthError(w, err)
		return
	}
	http.Redirect(w, r, "/dev/liveness", http.StatusSeeOther)
}

// --- request-context session -----------------------------------------------------------

const sessionKey ctxKey = userKey + 100

func withSession(ctx context.Context, s *identity.Session) context.Context {
	return context.WithValue(ctx, sessionKey, s)
}

// SessionFrom returns the authenticated session stored in the context.
func SessionFrom(ctx context.Context) (*identity.Session, bool) {
	s, ok := ctx.Value(sessionKey).(*identity.Session)
	return s, ok && s != nil
}
