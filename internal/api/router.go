package api

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"payments/internal/payments"
	"payments/internal/platform/httpx"
	"payments/internal/platform/idempotency"
	"payments/internal/platform/metrics"
	"payments/internal/webhooks"
)

// Deps are the collaborators a router needs. Every field is an interface or a
// concrete service so the router can be assembled in main and faked in tests.
type Deps struct {
	Log        *slog.Logger
	Payments   *payments.Service
	Accounts   payments.AccountResolver
	Statements StatementReader
	// Identity authenticates callers and resolves @handles. When non-nil, the
	// /v1 payment routes require a bearer token.
	Identity Identity
	// Signup runs phone-first signup (ADR 0015 §6). Nil disables the
	// /v1/auth/signup routes (501).
	Signup Signup
	// DeviceAuth runs device login, refresh and enrollment and verifies request
	// signatures (ADR 0015). Nil disables those routes (501).
	DeviceAuth DeviceAuth
	// Approvals checks signed payment approvals and the PIN (ADR 0016). When nil,
	// device sessions cannot move money (501).
	Approvals Approvals
	// PINResets replaces a locked or forgotten PIN (ADR 0016 §5). Nil disables
	// those routes (501).
	PINResets PINResets
	// Balances, when non-nil, adds the wallet balance to GET /v1/me.
	Balances BalanceReader
	// DevLiveness serves /dev/liveness, the prototype's hand-operated selfie
	// check. Never enable it in production.
	DevLiveness bool
	// SMSInbox, when non-nil, serves the simulated SMS inbox at /dev/sms
	// (prototype only; never set in production).
	SMSInbox SMSInbox
	// KYC verifies identity documents and raises the caller's tier. Nil disables
	// the endpoint (501).
	KYC KYC
	// Admin exposes privileged operations. Nil disables the /admin routes.
	Admin Admin
	// Triggers manages user schedules/alert rules. Nil disables /v1/triggers.
	Triggers Triggers
	// AdminUserIDs is the set of user ids allowed to use /admin. It is keyed
	// on the server-assigned id, never the (unverified) email.
	AdminUserIDs map[string]struct{}
	// OpenAPISpec, when non-nil, is served at /openapi.yaml for the built-in
	// Swagger UI at /docs.
	OpenAPISpec []byte
	// Metrics, when non-nil, enables /metrics and the request metrics middleware.
	Metrics *metrics.Registry
	// Readiness, when non-nil, powers GET /readyz (DB ping + outbox lag). A
	// non-nil error makes /readyz return 503.
	Readiness ReadinessCheck
	// UserLimiter, when non-nil, throttles authenticated requests per user id.
	UserLimiter *httpx.RateLimiter
	// Idempotency may be nil to disable idempotent replay.
	Idempotency idempotency.Store
	// WebhookSecret is the Paystack secret used to verify webhook signatures.
	WebhookSecret string
	// WebhookLimiter, when non-nil, rate-limits the unauthenticated PSP webhook
	// endpoint (AGENTS.md §9.9). A nil limiter disables limiting, which is how
	// tests and local runs operate.
	WebhookLimiter *httpx.RateLimiter
	// WebhookDeduper, when non-nil, rejects replays of an already-processed
	// webhook event id. Nil disables dedupe (unit tests only).
	WebhookDeduper webhooks.Deduper
	// AuthLimiter, when non-nil, rate-limits the unauthenticated register/login
	// endpoints per client IP (AGENTS.md §9.9).
	AuthLimiter *httpx.RateLimiter
}

// NewRouter builds the HTTP handler: routes plus the middleware chain.
//
// Routing uses chi (AGENTS.md §8, an approved dependency). Middleware order
// (outermost first): RequestID -> Recover -> Logging -> Idempotency. Logging
// sits outside Idempotency so replayed responses are still logged; Idempotency
// sits closest to the handlers so it can capture the response body.
//
// The webhook route carries one extra, route-scoped middleware: the rate
// limiter. chi's r.With makes that scoping explicit without touching the global
// chain.
func NewRouter(d Deps) http.Handler {
	r := chi.NewRouter()

	r.Use(hidePIN) // outermost: nothing after it can log or trace the PIN
	r.Use(httpx.RequestID)
	r.Use(d.serverTime)
	r.Use(httpx.Recover(d.Log))
	r.Use(httpx.Logging(d.Log))
	// Correlate the current request id with the OpenTelemetry span (no-op when
	// tracing is not configured).
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if id := httpx.RequestIDFrom(req.Context()); id != "" {
				trace.SpanFromContext(req.Context()).SetAttributes(attribute.String("request_id", id))
			}
			next.ServeHTTP(w, req)
		})
	})
	if d.Metrics != nil {
		r.Use(d.Metrics.Middleware)
	}

	r.Get("/healthz", d.handleHealthz)
	r.Get("/readyz", d.handleReadyz)
	// Same-origin API docs, so Swagger UI "Try it out" is not blocked by CORS.
	r.Get("/docs", d.handleDocs)
	r.Get("/openapi.yaml", d.handleOpenAPISpec)
	r.Get("/admin", d.handleAdminUI)
	if d.SMSInbox != nil {
		r.Get("/dev/sms", d.handleDevSMS)
	}
	if d.DevLiveness && d.DeviceAuth != nil {
		r.Get("/dev/liveness", d.handleDevLiveness)
		r.Post("/dev/liveness/{id}/{decision}", d.handleDevLivenessDecision)
	}
	if d.Metrics != nil {
		r.Handle("/metrics", d.Metrics.Handler())
	}

	r.Route("/v1", func(r chi.Router) {
		// Unauthenticated: registration and login, throttled per client IP when a
		// limiter is configured (AGENTS.md §9.9).
		r.Group(func(r chi.Router) {
			if d.AuthLimiter != nil {
				r.Use(d.AuthLimiter.Middleware())
			}
			r.Post("/auth/register", d.handleRegister)
			r.Post("/auth/login", d.handleLogin)
			r.Post("/auth/signup/start", d.handleSignupStart)
			r.Post("/auth/signup/verify", d.handleSignupVerify)
			r.Post("/auth/signup/complete", d.handleSignupComplete)
			r.Get("/auth/nonce", d.handleNonce)
			r.Post("/auth/refresh", d.handleRefresh)
			// New-device enrollment: unauthenticated, but every step is signed
			// by the new device's key.
			r.Get("/devices/enrollments/{id}", d.handleEnrollmentStatus)
			r.Post("/devices/enrollments/{id}/otp", d.handleEnrollmentOTP)
			r.Post("/devices/enrollments/{id}/complete", d.handleEnrollmentComplete)
		})

		// Unauthenticated PSP callback: always wrap it in the rate limiter when
		// one is configured. The signature is verified inside the handler.
		if d.WebhookLimiter != nil {
			r.With(d.WebhookLimiter.Middleware()).Post("/webhooks/paystack", d.handlePaystackWebhook)
		} else {
			r.Post("/webhooks/paystack", d.handlePaystackWebhook)
		}

		// Authenticated routes (default for everything else).
		r.Group(func(r chi.Router) {
			if d.Identity != nil {
				r.Use(d.requireAuth)
			}
			// Device proof runs before idempotency, so a replayed response is
			// only served to the device that signed the request.
			r.Use(d.requireDeviceProof)
			// Idempotency runs after auth so the request hash is scoped to the
			// authenticated user.
			if d.Idempotency != nil {
				r.Use(idempotency.Middleware(d.Idempotency, authenticatedUserID))
			}
			if d.UserLimiter != nil {
				r.Use(d.userRateLimit)
			}
			r.Get("/me", d.handleMe)
			r.Post("/auth/logout", d.handleLogout)
			r.Post("/auth/logout-all", d.handleLogoutAll)
			r.Post("/topups", d.handleTopUp)
			r.Post("/transfers", d.handleTransfer)
			r.Post("/withdrawals", d.handleWithdrawal)
			r.Get("/payments/{id}", d.handleGetPayment)
			r.Get("/statements", d.handleStatement)
			r.Put("/triggers/credit-alert", d.handleSetCreditAlert)
			r.Get("/triggers", d.handleListTriggers)
		})

		// Approvals, the PIN (and its reset, which carries the password) and identity checks: authenticated and device-signed,
		// but never through the idempotency store. It keeps a plain SHA-256 of each
		// request, from which a 6-digit PIN or an 11-digit BVN or NIN could be
		// recovered by trying all of them. These routes are safe to repeat without
		// it: a repeated identity check never lowers the tier.
		r.Group(func(r chi.Router) {
			if d.Identity != nil {
				r.Use(d.requireAuth)
			}
			r.Use(d.requireDeviceProof)
			if d.UserLimiter != nil {
				r.Use(d.userRateLimit)
			}
			r.Post("/kyc", d.handleKYC)
			r.Post("/approvals", d.handleCreateApproval)
			r.Post("/me/pin", d.handleSetPIN)
			r.Put("/me/pin", d.handleChangePIN)
			r.Post("/me/pin/reset", d.handleStartPINReset)
			r.Get("/me/pin/reset/{id}", d.handleGetPINReset)
			r.Post("/me/pin/reset/{id}/otp", d.handlePINResetOTP)
			r.Post("/me/pin/reset/{id}/complete", d.handleCompletePINReset)
			r.Put("/devices/{id}/approval-key", d.handleReplaceApprovalKey)
		})

		// Admin routes: authenticated AND the caller's user id is in ADMIN_USER_IDS.
		r.Group(func(r chi.Router) {
			if d.Identity != nil {
				r.Use(d.requireAuth)
			}
			r.Use(d.requireAdmin)
			r.Use(d.requireDeviceProof)
			if d.Idempotency != nil {
				r.Use(idempotency.Middleware(d.Idempotency, authenticatedUserID))
			}
			r.Post("/admin/wallets/{userID}/freeze", d.handleFreezeWallet)
			r.Post("/admin/wallets/{userID}/unfreeze", d.handleUnfreezeWallet)
			r.Post("/admin/payments/{id}/reverse", d.handleReversePayment)
			r.Get("/admin/audit", d.handleListAudit)
			r.Post("/admin/audit/verify", d.handleVerifyAudit)
			r.Get("/admin/recon/exceptions", d.handleListReconExceptions)
			r.Post("/admin/recon/exceptions/{id}/resolve", d.handleResolveReconException)
			r.Post("/admin/recon/run", d.handleReconRun)
			r.Post("/admin/users/{userID}/kyc", d.handleGrantTier)
			r.Post("/admin/totp/enroll", d.handleTOTPEnroll)
			r.Post("/admin/totp/confirm", d.handleTOTPConfirm)
		})
	})

	return r
}

func (d Deps) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ReadinessCheck returns health details; a non-nil error makes /readyz report
// 503. It is supplied by main (DB ping + outbox lag).
type ReadinessCheck func(ctx context.Context) (map[string]any, error)

func (d Deps) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if d.Readiness == nil {
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ready"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	details, err := d.Readiness(ctx)
	body := map[string]any{"status": "ready", "details": details}
	if err != nil {
		body["status"] = "unavailable"
		body["error"] = err.Error()
		httpx.WriteJSON(w, http.StatusServiceUnavailable, body)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, body)
}

// userRateLimit throttles authenticated requests per user id (AGENTS.md §9.9).
func (d Deps) userRateLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if uid, _ := UserIDFrom(r.Context()); uid != "" && !d.UserLimiter.Allow(uid) {
			httpx.WriteError(w, http.StatusTooManyRequests, "rate_limited")
			return
		}
		next.ServeHTTP(w, r)
	})
}
