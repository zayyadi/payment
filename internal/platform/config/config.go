// Package config loads runtime configuration from environment variables.
package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"payments/internal/secrets"
)

// Config is the fully-resolved runtime configuration.
type Config struct {
	Env            string
	HTTPAddr       string
	DatabaseURL    string
	LogLevel       string
	MigrateOnStart bool

	Paystack      PaystackConfig
	Outbox        OutboxConfig
	Webhook       WebhookConfig
	Workers       WorkersConfig
	Auth          AuthConfig
	KYC           KYCConfig
	Recon         ReconConfig
	Idempotency   IdempotencyConfig
	Observability ObservabilityConfig
	Readiness     ReadinessConfig
	UserRateLimit UserRateLimitConfig
	Notifications NotificationsConfig

	// AdminUserIDs are the user ids allowed to call the /v1/admin routes.
	// Admin access is keyed on the server-assigned user id, never on an email:
	// emails are not verified, so anyone could register an admin's address.
	AdminUserIDs []string

	// legacyAdminEmails holds ADMIN_EMAILS only so validate can reject it.
	legacyAdminEmails []string

	// OpenAPISpecPath is read at startup and served at /openapi.yaml for the
	// built-in Swagger UI at /docs.
	OpenAPISpecPath string

	// TOTPEncryptionKey (32 bytes, base64 or hex) encrypts admin TOTP secrets at
	// rest. Required outside development; a dev key is used in development.
	TOTPEncryptionKey string
	// TOTPEncryptionKeyPrevious are older keys still accepted for decryption
	// during a rotation (comma-separated). Run `make rotate-totp` to re-encrypt
	// existing secrets with the current key, then remove the old key.
	TOTPEncryptionKeyPrevious []string
	// OTPHMACKey (32 bytes, base64 or hex) keys the HMAC under which SMS codes
	// are stored. SignupTokenKey (same format, a different key) signs signup
	// tokens. Both are required outside development (ADR 0015).
	OTPHMACKey     string
	SignupTokenKey string
	// OTPDailyBudget caps SMS codes sent per 24 hours across all users, a
	// circuit breaker against SMS pumping.
	OTPDailyBudget int
	// ApprovalTTL is how long a payment approval challenge lives, and
	// PINOnlyDailyCapKobo caps outgoing money approved with the PIN alone
	// (ADR 0016).
	ApprovalTTL         time.Duration
	PINOnlyDailyCapKobo int64
	// PSPProvider selects the PSP adapter: "paystack" (default) or "memory"
	// (in-memory dev adapter that proves the psp.Client seam).
	PSPProvider string
	// DBMaxOpenConns bounds the Postgres connection pool.
	DBMaxOpenConns int
	// TracingOTLPEndpoint, when set, exports traces via OTLP/HTTP instead of
	// stdout (e.g. http://localhost:4318).
	TracingOTLPEndpoint string
}

// ReconConfig tunes the nightly reconciliation job.
type ReconConfig struct {
	Enabled bool
	// Interval between runs (default 24h).
	Interval time.Duration
	// SettlementFile, when set, is read as a CSV settlement export; otherwise the
	// Paystack settlement API is used.
	SettlementFile string
	// ExceptionRetention is how long RESOLVED recon exceptions are kept before
	// the janitor deletes them (by business date). Non-positive disables purging.
	ExceptionRetention time.Duration
}

// KYCConfig selects and configures the identity-verification provider.
type KYCConfig struct {
	// Provider is "fake" (development) or "smileid" (production).
	Provider         string
	SmileIDBaseURL   string
	SmileIDAPIKey    string
	SmileIDPartnerID string
}

// AuthConfig tunes authentication.
type AuthConfig struct {
	// SessionTTL is how long an issued bearer token stays valid.
	SessionTTL time.Duration
	// RatePerSec / Burst throttle the unauthenticated register/login endpoints
	// per client IP (AGENTS.md §9.9).
	RatePerSec float64
	Burst      int
}

// PaystackConfig holds credentials and endpoints for the Paystack PSP.
type PaystackConfig struct {
	SecretKey string
	BaseURL   string
}

// OutboxConfig tunes the transactional-outbox poller.
type OutboxConfig struct {
	PollInterval time.Duration
	BatchSize    int
	// MaxAttempts is how many delivery failures an event tolerates before it is
	// dead-lettered.
	MaxAttempts int
	// ClaimTimeout is how long a claim is honoured before another poller may
	// re-claim an undelivered event.
	ClaimTimeout time.Duration
	// Retention is how long delivered events are kept before the janitor purges
	// them. Non-positive disables purging.
	Retention time.Duration
}

// ObservabilityConfig enables metrics and tracing.
type ObservabilityConfig struct {
	// MetricsEnabled exposes /metrics and records HTTP/PSP metrics.
	MetricsEnabled bool
	// TracingEnabled installs an OpenTelemetry tracer (stdout exporter).
	TracingEnabled bool
}

// ReadinessConfig tunes GET /readyz.
type ReadinessConfig struct {
	// MaxOutboxLag is the oldest pending-event age above which /readyz reports
	// unhealthy (503). A non-positive value disables the check.
	MaxOutboxLag time.Duration
}

// UserRateLimitConfig throttles authenticated requests per user.
type UserRateLimitConfig struct {
	RatePerSec float64
	Burst      int
}

// NotificationsConfig selects the email and SMS providers. An empty API key uses
// the dev log sender (no real messages sent).
type NotificationsConfig struct {
	// SMSProvider is "simulated" (in-house: messages are kept in memory and
	// shown at /dev/sms; refused in production) or "termii". It defaults to
	// "termii" when TERMII_API_KEY is set and "simulated" otherwise.
	SMSProvider    string
	ResendAPIKey   string
	ResendFrom     string
	ResendBaseURL  string
	TermiiAPIKey   string
	TermiiSenderID string
	TermiiBaseURL  string
	// TermiiChannel is Termii's route: "dnd" (default) reaches numbers on the
	// do-not-disturb list and is required for one-time codes and transactional
	// payment/security alerts; "generic" is cheaper promotional routing.
	TermiiChannel string
}

// IdempotencyConfig tunes the Idempotency-Key store.
type IdempotencyConfig struct {
	// TTL is how long a stored response is replayable.
	TTL time.Duration
	// CleanupInterval is how often expired keys are deleted. Non-positive
	// disables the janitor.
	CleanupInterval time.Duration
}

// WebhookConfig tunes the per-client rate limiter guarding the unauthenticated
// Paystack webhook endpoint (AGENTS.md §9.9) and replay-id retention.
type WebhookConfig struct {
	// RatePerSec is the sustained requests per second allowed per client IP.
	RatePerSec float64
	// Burst is the number of requests a client may make back-to-back.
	Burst int
	// DedupeRetention is how long processed webhook event ids are remembered
	// for replay detection. Non-positive disables purging.
	DedupeRetention time.Duration
}

// WorkersConfig tunes the background workers that resolve in-flight payments
// and continuously check ledger integrity.
type WorkersConfig struct {
	// Inquiry* drive the top-up inquiry worker (AWAITING_CONFIRMATION -> terminal).
	InquiryInterval time.Duration
	InquiryMinAge   time.Duration
	InquiryBatch    int
	// Settlement* drive the withdrawal payout-settlement worker (PENDING/AC -> terminal).
	SettlementInterval time.Duration
	SettlementMinAge   time.Duration
	SettlementBatch    int
	// IntegrityInterval is how often the ledger invariant checker runs
	// (PRD N-6: every 5 minutes).
	IntegrityInterval time.Duration
}

// Load reads configuration from the environment, applying sane defaults.
// It fails fast when a required value is missing.
func Load() (*Config, error) {
	cfg := &Config{
		Env:            env("APP_ENV", "development"),
		HTTPAddr:       env("HTTP_ADDR", ":8080"),
		DatabaseURL:    env("DATABASE_URL", ""),
		LogLevel:       env("LOG_LEVEL", "info"),
		MigrateOnStart: boolEnv("MIGRATE_ON_START", true),
		Paystack: PaystackConfig{
			SecretKey: env("PAYSTACK_SECRET_KEY", ""),
			BaseURL:   env("PAYSTACK_BASE_URL", "https://api.paystack.co"),
		},
		Outbox: OutboxConfig{
			PollInterval: durationEnv("OUTBOX_POLL_INTERVAL", time.Second),
			BatchSize:    intEnv("OUTBOX_BATCH_SIZE", 100),
			MaxAttempts:  intEnv("OUTBOX_MAX_ATTEMPTS", 10),
			ClaimTimeout: durationEnv("OUTBOX_CLAIM_TIMEOUT", 5*time.Minute),
			Retention:    durationEnv("OUTBOX_RETENTION", 7*24*time.Hour),
		},
		Idempotency: IdempotencyConfig{
			TTL:             durationEnv("IDEMPOTENCY_TTL", 24*time.Hour),
			CleanupInterval: durationEnv("IDEMPOTENCY_CLEANUP_INTERVAL", time.Hour),
		},
		Observability: ObservabilityConfig{
			MetricsEnabled: boolEnv("METRICS_ENABLED", true),
			TracingEnabled: boolEnv("TRACING_ENABLED", false),
		},
		Webhook: WebhookConfig{
			RatePerSec:      floatEnv("WEBHOOK_RATE_LIMIT_PER_SEC", 20),
			Burst:           intEnv("WEBHOOK_RATE_LIMIT_BURST", 40),
			DedupeRetention: durationEnv("WEBHOOK_DEDUPE_RETENTION", 7*24*time.Hour),
		},
		Workers: WorkersConfig{
			InquiryInterval:    durationEnv("INQUIRY_POLL_INTERVAL", 30*time.Second),
			InquiryMinAge:      durationEnv("INQUIRY_MIN_AGE", 30*time.Second),
			InquiryBatch:       intEnv("INQUIRY_BATCH_SIZE", 100),
			SettlementInterval: durationEnv("SETTLEMENT_POLL_INTERVAL", 30*time.Second),
			SettlementMinAge:   durationEnv("SETTLEMENT_MIN_AGE", 30*time.Second),
			SettlementBatch:    intEnv("SETTLEMENT_BATCH_SIZE", 100),
			IntegrityInterval:  durationEnv("INTEGRITY_CHECK_INTERVAL", 5*time.Minute),
		},
		Auth: AuthConfig{
			SessionTTL: durationEnv("AUTH_SESSION_TTL", 30*24*time.Hour),
			RatePerSec: floatEnv("AUTH_RATE_LIMIT_PER_SEC", 5),
			Burst:      intEnv("AUTH_RATE_LIMIT_BURST", 10),
		},
		KYC: KYCConfig{
			Provider:         env("KYC_PROVIDER", "fake"),
			SmileIDBaseURL:   env("SMILE_ID_BASE_URL", "https://api.smileidentity.com"),
			SmileIDAPIKey:    env("SMILE_ID_API_KEY", ""),
			SmileIDPartnerID: env("SMILE_ID_PARTNER_ID", ""),
		},
		Recon: ReconConfig{
			Enabled:            boolEnv("RECON_ENABLED", false),
			Interval:           durationEnv("RECON_INTERVAL", 24*time.Hour),
			SettlementFile:     env("RECON_SETTLEMENT_FILE", ""),
			ExceptionRetention: durationEnv("RECON_EXCEPTION_RETENTION", 90*24*time.Hour),
		},
		Readiness: ReadinessConfig{
			MaxOutboxLag: durationEnv("READY_MAX_OUTBOX_LAG", 5*time.Minute),
		},
		UserRateLimit: UserRateLimitConfig{
			RatePerSec: floatEnv("USER_RATE_LIMIT_PER_SEC", 10),
			Burst:      intEnv("USER_RATE_LIMIT_BURST", 20),
		},
		Notifications: NotificationsConfig{
			ResendAPIKey:   env("RESEND_API_KEY", ""),
			ResendFrom:     env("RESEND_FROM", "Payments <no-reply@example.com>"),
			ResendBaseURL:  env("RESEND_BASE_URL", "https://api.resend.com"),
			SMSProvider:    env("SMS_PROVIDER", ""),
			TermiiAPIKey:   env("TERMII_API_KEY", ""),
			TermiiSenderID: env("TERMII_SENDER_ID", "Payments"),
			TermiiBaseURL:  env("TERMII_BASE_URL", "https://api.ng.termii.com"),
			TermiiChannel:  env("TERMII_CHANNEL", "dnd"),
		},
		AdminUserIDs:              idListEnv("ADMIN_USER_IDS"),
		legacyAdminEmails:         listEnv("ADMIN_EMAILS"),
		OpenAPISpecPath:           env("OPENAPI_SPEC_PATH", "api/openapi.yaml"),
		OTPHMACKey:                env("OTP_HMAC_KEY", ""),
		SignupTokenKey:            env("SIGNUP_TOKEN_KEY", ""),
		OTPDailyBudget:            intEnv("OTP_DAILY_BUDGET", 5000),
		ApprovalTTL:               durationEnv("APPROVAL_TTL", 3*time.Minute),
		PINOnlyDailyCapKobo:       int64(intEnv("PIN_ONLY_DAILY_CAP_KOBO", 5_000_000)),
		TOTPEncryptionKey:         env("TOTP_ENCRYPTION_KEY", ""),
		TOTPEncryptionKeyPrevious: idListEnv("TOTP_ENCRYPTION_KEY_PREVIOUS"),
		TracingOTLPEndpoint:       env("OTEL_EXPORTER_OTLP_ENDPOINT", ""),
		PSPProvider:               strings.ToLower(env("PSP_PROVIDER", "paystack")),
		DBMaxOpenConns:            intEnv("DB_MAX_OPEN_CONNS", 25),
	}

	if ch := strings.ToLower(strings.TrimSpace(cfg.Notifications.TermiiChannel)); ch != "" {
		cfg.Notifications.TermiiChannel = ch
	} else {
		cfg.Notifications.TermiiChannel = "dnd"
	}
	if err := validate(cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// validate fails fast on bad configuration so the server never starts in a
// broken state (AGENTS.md §5.5: fail fast at startup).
func validate(cfg *Config) error {
	if strings.TrimSpace(cfg.DatabaseURL) == "" {
		return fmt.Errorf("config: DATABASE_URL is required")
	}
	if strings.TrimSpace(cfg.HTTPAddr) == "" {
		return fmt.Errorf("config: HTTP_ADDR must not be empty")
	}
	if u, err := url.Parse(cfg.Paystack.BaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("config: PAYSTACK_BASE_URL must be an http(s) URL")
	}
	// A real Paystack key is required outside development.
	if cfg.Env != "development" && strings.TrimSpace(cfg.Paystack.SecretKey) == "" {
		return fmt.Errorf("config: PAYSTACK_SECRET_KEY is required when APP_ENV=%q", cfg.Env)
	}
	if cfg.Outbox.PollInterval <= 0 {
		return fmt.Errorf("config: OUTBOX_POLL_INTERVAL must be > 0")
	}
	if cfg.Outbox.BatchSize <= 0 {
		return fmt.Errorf("config: OUTBOX_BATCH_SIZE must be > 0")
	}
	if cfg.Workers.InquiryInterval <= 0 {
		return fmt.Errorf("config: INQUIRY_POLL_INTERVAL must be > 0")
	}
	if cfg.Workers.SettlementInterval <= 0 {
		return fmt.Errorf("config: SETTLEMENT_POLL_INTERVAL must be > 0")
	}
	if cfg.Workers.IntegrityInterval <= 0 {
		return fmt.Errorf("config: INTEGRITY_CHECK_INTERVAL must be > 0")
	}
	if cfg.Auth.SessionTTL <= 0 {
		return fmt.Errorf("config: AUTH_SESSION_TTL must be > 0")
	}
	if cfg.Idempotency.TTL <= 0 {
		return fmt.Errorf("config: IDEMPOTENCY_TTL must be > 0")
	}
	if strings.TrimSpace(cfg.TOTPEncryptionKey) == "" {
		if cfg.Env != "development" {
			return fmt.Errorf("config: TOTP_ENCRYPTION_KEY is required when APP_ENV=%q", cfg.Env)
		}
	} else if _, err := secrets.ParseKey(cfg.TOTPEncryptionKey); err != nil {
		return fmt.Errorf("config: TOTP_ENCRYPTION_KEY: %w", err)
	}
	for i, k := range cfg.TOTPEncryptionKeyPrevious {
		if _, err := secrets.ParseKey(k); err != nil {
			return fmt.Errorf("config: TOTP_ENCRYPTION_KEY_PREVIOUS[%d]: %w", i, err)
		}
	}
	for _, k := range []struct{ name, value string }{
		{"OTP_HMAC_KEY", cfg.OTPHMACKey}, {"SIGNUP_TOKEN_KEY", cfg.SignupTokenKey},
	} {
		if strings.TrimSpace(k.value) == "" {
			if cfg.Env != "development" {
				return fmt.Errorf("config: %s is required when APP_ENV=%q", k.name, cfg.Env)
			}
		} else if _, err := secrets.ParseKey(k.value); err != nil {
			return fmt.Errorf("config: %s: %w", k.name, err)
		}
	}
	if cfg.OTPHMACKey != "" && strings.TrimSpace(cfg.OTPHMACKey) == strings.TrimSpace(cfg.SignupTokenKey) {
		return fmt.Errorf("config: OTP_HMAC_KEY and SIGNUP_TOKEN_KEY must be different keys")
	}
	if cfg.ApprovalTTL <= 0 || cfg.PINOnlyDailyCapKobo <= 0 {
		return fmt.Errorf("config: APPROVAL_TTL and PIN_ONLY_DAILY_CAP_KOBO must be positive")
	}
	if cfg.Notifications.SMSProvider == "" {
		cfg.Notifications.SMSProvider = "simulated"
		if cfg.Notifications.TermiiAPIKey != "" {
			cfg.Notifications.SMSProvider = "termii"
		}
	}
	switch cfg.Notifications.SMSProvider {
	case "simulated":
		if cfg.Env == "production" {
			return fmt.Errorf("config: SMS_PROVIDER=simulated exposes one-time codes at /dev/sms and is refused when APP_ENV=production")
		}
	case "termii":
		if strings.TrimSpace(cfg.Notifications.TermiiAPIKey) == "" {
			return fmt.Errorf("config: SMS_PROVIDER=termii needs TERMII_API_KEY")
		}
		if cfg.Notifications.TermiiChannel != "dnd" && cfg.Notifications.TermiiChannel != "generic" {
			return fmt.Errorf("config: TERMII_CHANNEL must be \"dnd\" or \"generic\" (got %q)", cfg.Notifications.TermiiChannel)
		}
	default:
		return fmt.Errorf("config: SMS_PROVIDER must be \"simulated\" or \"termii\" (got %q)", cfg.Notifications.SMSProvider)
	}
	if cfg.OTPDailyBudget <= 0 {
		return fmt.Errorf("config: OTP_DAILY_BUDGET must be > 0")
	}
	switch cfg.PSPProvider {
	case "", "paystack", "memory":
	default:
		return fmt.Errorf("config: PSP_PROVIDER must be \"paystack\" or \"memory\" (got %q)", cfg.PSPProvider)
	}
	if cfg.DBMaxOpenConns <= 0 {
		return fmt.Errorf("config: DB_MAX_OPEN_CONNS must be > 0")
	}
	// ADMIN_EMAILS granted admin to whoever registered a listed address, and
	// emails are unverified. Refuse to start rather than silently ignore it, so
	// an operator notices and moves to ADMIN_USER_IDS.
	if len(cfg.legacyAdminEmails) > 0 {
		return fmt.Errorf("config: ADMIN_EMAILS is no longer supported (unverified emails allowed admin takeover); set ADMIN_USER_IDS to the admins' user ids instead")
	}
	for _, id := range cfg.AdminUserIDs {
		if !strings.HasPrefix(id, "usr_") {
			return fmt.Errorf("config: ADMIN_USER_IDS entry %q is not a user id (expected usr_...)", id)
		}
	}
	return nil
}

// idListEnv reads a comma-separated list of ids, trimming blanks. Unlike
// listEnv it keeps case, because ids are matched exactly.
func idListEnv(key string) []string {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// listEnv reads a comma-separated list, trimming blanks and lower-casing entries.
func listEnv(key string) []string {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.ToLower(strings.TrimSpace(p)); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func env(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return fallback
}

func intEnv(key string, fallback int) int {
	if v, ok := os.LookupEnv(key); ok {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

// floatEnv reads a floating-point value (used for rates expressed per second).
func floatEnv(key string, fallback float64) float64 {
	if v, ok := os.LookupEnv(key); ok {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return f
		}
	}
	return fallback
}

func boolEnv(key string, fallback bool) bool {
	if v, ok := os.LookupEnv(key); ok {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return fallback
}

func durationEnv(key string, fallback time.Duration) time.Duration {
	if v, ok := os.LookupEnv(key); ok {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return fallback
}
