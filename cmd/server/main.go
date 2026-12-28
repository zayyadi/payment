// Command server is the entrypoint for the NGN wallet & P2P payments platform.
//
// It wires the platform layer (config, logging, database, HTTP) together with
// the domain services (ledger, payments, events) and runs the HTTP API plus the
// background workers.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"golang.org/x/time/rate"

	"payments/internal/admin"
	"payments/internal/api"
	"payments/internal/approvals"
	"payments/internal/audit"
	"payments/internal/events"
	"payments/internal/identity"
	"payments/internal/kyc"
	"payments/internal/ledger"
	"payments/internal/notifications"
	"payments/internal/otp"
	"payments/internal/payments"
	"payments/internal/payments/psp"
	"payments/internal/platform/config"
	"payments/internal/platform/db"
	"payments/internal/platform/httpx"
	"payments/internal/platform/idempotency"
	"payments/internal/platform/logging"
	"payments/internal/platform/metrics"
	"payments/internal/platform/tracing"
	"payments/internal/recon"
	"payments/internal/secrets"
	"payments/internal/simsms"
	"payments/internal/triggers"
	"payments/internal/webhooks"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	log := logging.New(cfg.LogLevel, cfg.Env)
	log.Info("starting payments server", "addr", cfg.HTTPAddr)

	// Load the OpenAPI document for the built-in Swagger UI at /docs.
	var openapiSpec []byte
	if b, err := os.ReadFile(cfg.OpenAPISpecPath); err == nil {
		openapiSpec = b
	} else {
		log.Warn("openapi spec not found; /docs will not load", "path", cfg.OpenAPISpecPath, "error", err)
	}

	// Signal-aware root context: cancels workers on SIGINT/SIGTERM.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// --- Observability ----------------------------------------------------
	var metricsReg *metrics.Registry
	if cfg.Observability.MetricsEnabled {
		metricsReg = metrics.New()
	}
	tracingOn := false
	if cfg.Observability.TracingEnabled {
		if shutdown, terr := tracing.Setup(ctx, "payments", cfg.Env, cfg.TracingOTLPEndpoint); terr != nil {
			log.Warn("tracing disabled; setup failed", "error", terr)
		} else {
			tracingOn = true
			defer func() { _ = shutdown(context.Background()) }()
		}
	}

	database, err := db.Open(ctx, cfg.DatabaseURL, db.WithMaxOpenConns(cfg.DBMaxOpenConns))
	if err != nil {
		return err
	}
	defer database.Close()

	if cfg.MigrateOnStart {
		if err := db.Migrate(ctx, database); err != nil {
			return err
		}
		log.Info("migrations applied")
	}

	// --- Domain collaborators ---------------------------------------------
	ledgerStore := ledger.NewSQLStore(database) // durable double-entry store
	books := ledger.New(ledgerStore)            // the double-entry engine
	outbox := events.NewSQLOutbox(database,
		events.WithMaxAttempts(cfg.Outbox.MaxAttempts),
		events.WithClaimTimeout(cfg.Outbox.ClaimTimeout),
	) // transactional outbox writer
	accounts := payments.NewSQLAccountResolver(database)
	payStore := payments.NewSQLStore(database)
	var pspOpts []psp.Option
	if metricsReg != nil {
		pspOpts = append(pspOpts, psp.WithObserver(metricsReg))
	}
	var pspClient psp.Client
	if cfg.PSPProvider == "memory" {
		pspClient = psp.NewMemoryClient()
		log.Info("using in-memory PSP adapter", "provider", "memory")
	} else {
		pspClient = psp.NewPaystackClient(cfg.Paystack.SecretKey, cfg.Paystack.BaseURL, pspOpts...)
	}
	idemStore := idempotency.NewSQLStore(database, cfg.Idempotency.TTL)

	if metricsReg != nil {
		if err := metricsReg.RegisterOutbox(func(c context.Context) (metrics.OutboxSnapshot, error) {
			st, serr := outbox.Stats(c)
			if serr != nil {
				return metrics.OutboxSnapshot{}, serr
			}
			return metrics.OutboxSnapshot{
				Pending:       st.Pending,
				OldestPending: st.OldestPending,
				DeadLettered:  st.DeadLettered,
				TotalAttempts: st.TotalAttempts,
			}, nil
		}); err != nil {
			log.Warn("outbox metrics disabled", "error", err)
		}
		if err := metricsReg.RegisterDB(database); err != nil {
			log.Warn("db metrics disabled", "error", err)
		}
	}

	// Encrypt admin TOTP secrets at rest (a dev key is used in development).
	// Previous keys are still accepted for decryption during a key rotation.
	primaryKey := secrets.DevKey()
	if cfg.TOTPEncryptionKey != "" {
		var kerr error
		if primaryKey, kerr = secrets.ParseKey(cfg.TOTPEncryptionKey); kerr != nil {
			return fmt.Errorf("config: TOTP_ENCRYPTION_KEY: %w", kerr)
		}
	} else {
		log.Warn("TOTP_ENCRYPTION_KEY is empty; using the development key (do not use in production)")
	}
	var prevKeys [][]byte
	for _, s := range cfg.TOTPEncryptionKeyPrevious {
		k, kerr := secrets.ParseKey(s)
		if kerr != nil {
			return fmt.Errorf("config: TOTP_ENCRYPTION_KEY_PREVIOUS: %w", kerr)
		}
		prevKeys = append(prevKeys, k)
	}
	totpBox, err := secrets.NewBoxRing(primaryKey, prevKeys...)
	if err != nil {
		return err
	}

	// Authentication: registration, password login and server-side sessions.
	identityStore := identity.NewSQLStore(database, totpBox)
	identityService := identity.NewService(identityStore, identity.WithSessionTTL(cfg.Auth.SessionTTL))
	// SMS: the in-house simulated inbox (prototype; read at /dev/sms) or Termii.
	var (
		inboxDep  api.SMSInbox // stays a nil interface unless simulated
		smsSender notifications.Sender
		otpSender otp.SMS
	)
	if cfg.Notifications.SMSProvider == "simulated" {
		inbox := simsms.New(simsms.DefaultCapacity)
		inboxDep, smsSender, otpSender = inbox, inbox, inbox
		log.Warn("SMS_PROVIDER=simulated: no SMS is sent; messages appear at /dev/sms")
	} else {
		termiiCfg := notifications.TermiiConfig{
			BaseURL:  cfg.Notifications.TermiiBaseURL,
			APIKey:   cfg.Notifications.TermiiAPIKey,
			SenderID: cfg.Notifications.TermiiSenderID,
			// Transactional payment/security SMS and one-time codes must reach
			// numbers on the do-not-disturb list (TERMII_CHANNEL, default dnd).
			Channel: cfg.Notifications.TermiiChannel,
		}
		smsSender = notifications.NewTermiiSender(termiiCfg)
		otpSender = otpSMS{notifications.NewTermiiSender(termiiCfg)}
	}
	signupService, deviceAuth, otpCodes, otpStore, err := buildSignup(cfg, database, identityStore, otpSender)
	if err != nil {
		return fmt.Errorf("signup: %w", err)
	}

	// Notifications: Resend (email), or a dev log sender when no API key is
	// configured. SMS uses smsSender (above).
	var emailSender notifications.Sender
	if cfg.Notifications.ResendAPIKey != "" {
		emailSender = notifications.NewResendSender(notifications.ResendConfig{
			BaseURL: cfg.Notifications.ResendBaseURL,
			APIKey:  cfg.Notifications.ResendAPIKey,
			From:    cfg.Notifications.ResendFrom,
		})
	} else {
		emailSender = notifications.NewLogSender(log)
	}
	// Triggers: daily statement email (08:00 WAT) + user credit-alert rules.
	triggerStore := triggers.NewSQLStore(database)
	if err := triggerStore.EnsureDailyStatement(ctx); err != nil {
		log.Warn("could not seed daily statement trigger", "error", err)
	}
	notifStore := notifications.NewSQLStore(database)
	notifDispatcher := notifications.NewDispatcher(notifStore, emailSender, smsSender)
	notifService := notifications.NewService(notifDispatcher,
		recipientLookup{users: identityStore},
		creditRules{store: triggerStore},
	)
	go triggers.NewRunner(triggerStore, triggerStore,
		dailyStatementAction{users: identityStore, accounts: accounts, books: books, notifier: notifService, log: log},
		time.Minute).Run(ctx)

	// KYC: identity verification + the policy gate that enforces tier limits and
	// wallet freeze before money moves.
	kycStore := kyc.NewSQLStore(database)
	var kycProvider kyc.Provider
	if cfg.KYC.Provider == "smileid" {
		kycProvider = kyc.NewSmileIDClient(kyc.SmileIDConfig{
			BaseURL:   cfg.KYC.SmileIDBaseURL,
			APIKey:    cfg.KYC.SmileIDAPIKey,
			PartnerID: cfg.KYC.SmileIDPartnerID,
		})
	} else {
		kycProvider = kyc.FakeProvider{}
	}
	kycService := kyc.NewService(identityStore, kycStore, kycProvider)
	kycGate := kyc.NewGate(identityStore, payStore)

	// Admin: freeze/reverse and the append-only, hash-chained audit log.
	auditStore := audit.NewSQLStore(database)
	reconStore := recon.NewSQLStore(database)
	adminService := admin.NewService(
		payStore, books, db.SQLDB{Pool: database}, outbox, auditStore, identityStore,
	).WithReconStore(reconStore)

	// The service writes the payment row, its ledger movement and its outbox
	// event in one transaction (roadmap §2.2), so a crash can never leave a
	// state change without its event, or a debit without its payment row.
	paymentsService := payments.NewService(
		payStore, books, pspClient, outbox, accounts,
		payments.WithUnitOfWork(db.SQLDB{Pool: database}),
		payments.WithGate(kycGate),
	)

	// --- Nightly reconciliation -------------------------------------------
	if cfg.Recon.Enabled {
		var source recon.SettlementSource
		switch {
		case cfg.Recon.SettlementFile != "":
			source = recon.FileSettlementSource{Path: cfg.Recon.SettlementFile}
		case cfg.Paystack.SecretKey != "":
			source = recon.NewPaystackSettlementClient(recon.PaystackSettlementConfig{
				BaseURL:   cfg.Paystack.BaseURL,
				SecretKey: cfg.Paystack.SecretKey,
			})
		default:
			log.Warn("recon enabled but no settlement source configured; reconciliation disabled")
		}
		if source != nil {
			reconciler := recon.New(source, reconStore, reconStore,
				recon.WithResolver(reconResolver{svc: paymentsService}))
			adminService.WithReconRunner(reconciler)
			go recon.NewJob(reconciler, cfg.Recon.Interval, log).Run(ctx)
			log.Info("reconciliation job started", "interval", cfg.Recon.Interval)
		}
	}

	// --- Event backbone: drain the outbox ---------------------------------
	poller := events.NewPoller(
		outbox,
		events.HandlerFunc(func(ctx context.Context, e events.Event) error {
			log.Info("event consumed",
				"topic", e.Topic,
				"aggregate", e.AggregateType+"/"+e.AggregateID,
			)
			// Notifications consumer (deduped per event+channel). Returning an
			// error retries the event and dead-letters it after the attempt cap.
			return notifService.HandleEvent(ctx, e)
		}),
		cfg.Outbox.PollInterval,
		cfg.Outbox.BatchSize,
		log,
	)
	go poller.Run(ctx)

	// --- Payment lifecycle workers ---------------------------------------
	// These resolve payments the request path left in flight: top-ups stuck in
	// AWAITING_CONFIRMATION, and withdrawals awaiting payout settlement. Both
	// ask the PSP for the authoritative status (never guessing the outcome).
	inquiry := payments.NewInquiryWorker(
		paymentsService,
		cfg.Workers.InquiryInterval,
		cfg.Workers.InquiryMinAge,
		cfg.Workers.InquiryBatch,
		log,
	)
	go inquiry.Run(ctx)

	settlement := payments.NewSettlementWorker(
		paymentsService,
		cfg.Workers.SettlementInterval,
		cfg.Workers.SettlementMinAge,
		cfg.Workers.SettlementBatch,
		log,
	)
	go settlement.Run(ctx)

	// --- Continuous ledger invariant checker (PRD N-6) --------------------
	checker := ledger.NewChecker(ledgerStore, cfg.Workers.IntegrityInterval, log)
	go checker.Run(ctx)

	// --- Janitors: expire idempotency keys, purge delivered events ---------
	if cfg.Idempotency.CleanupInterval > 0 {
		go janitor(ctx, log, "idempotency cleanup", cfg.Idempotency.CleanupInterval, idemStore.DeleteExpired)
	}
	{
		// Codes live 5 minutes; rows are kept a day for send-limit counting.
		go janitor(ctx, log, "otp cleanup", time.Hour, func(ctx context.Context) (int64, error) {
			return otpStore.DeleteExpired(ctx, time.Now().UTC().Add(-24*time.Hour))
		})
		go janitor(ctx, log, "nonce cleanup", 10*time.Minute, func(ctx context.Context) (int64, error) {
			return identityStore.DeleteExpiredNonces(ctx, time.Now().UTC())
		})
	}
	if cfg.Outbox.Retention > 0 {
		retention := cfg.Outbox.Retention
		go janitor(ctx, log, "outbox purge", 24*time.Hour, func(ctx context.Context) (int64, error) {
			return outbox.PurgeDelivered(ctx, time.Now().Add(-retention))
		})
	}
	webhookStore := webhooks.NewSQLStore(database)
	if cfg.Webhook.DedupeRetention > 0 {
		retention := cfg.Webhook.DedupeRetention
		go janitor(ctx, log, "webhook dedupe purge", 24*time.Hour, func(ctx context.Context) (int64, error) {
			return webhookStore.Purge(ctx, time.Now().Add(-retention))
		})
	}
	if cfg.Recon.ExceptionRetention > 0 {
		retention := cfg.Recon.ExceptionRetention
		go janitor(ctx, log, "recon exception purge", 24*time.Hour, func(ctx context.Context) (int64, error) {
			return reconStore.PurgeResolved(ctx, time.Now().Add(-retention))
		})
	}

	// --- HTTP API ---------------------------------------------------------
	// Rate-limit the unauthenticated webhook. The limiter is per-process; see
	// internal/platform/httpx/ratelimit.go for the scaling note.
	webhookLimiter := httpx.NewRateLimiter(httpx.LimiterConfig{
		Rate:  rate.Limit(cfg.Webhook.RatePerSec),
		Burst: cfg.Webhook.Burst,
		TTL:   10 * time.Minute,
	})
	// Throttle the unauthenticated register/login endpoints per client IP.
	authLimiter := httpx.NewRateLimiter(httpx.LimiterConfig{
		Rate:  rate.Limit(cfg.Auth.RatePerSec),
		Burst: cfg.Auth.Burst,
		TTL:   10 * time.Minute,
	})
	// Throttle authenticated money/read endpoints per user id.
	userLimiter := httpx.NewRateLimiter(httpx.LimiterConfig{
		Rate:  rate.Limit(cfg.UserRateLimit.RatePerSec),
		Burst: cfg.UserRateLimit.Burst,
		TTL:   10 * time.Minute,
	})

	// Readiness: database reachable + outbox lag within the configured bound.
	readiness := func(ctx context.Context) (map[string]any, error) {
		if err := database.PingContext(ctx); err != nil {
			return map[string]any{"db": "down"}, fmt.Errorf("db ping: %w", err)
		}
		st, err := outbox.Stats(ctx)
		if err != nil {
			return map[string]any{"db": "ok"}, fmt.Errorf("outbox stats: %w", err)
		}
		details := map[string]any{
			"db":                            "ok",
			"outbox_pending":                st.Pending,
			"outbox_oldest_pending_seconds": st.OldestPending.Seconds(),
			"outbox_dead_lettered":          st.DeadLettered,
		}
		if maxLag := cfg.Readiness.MaxOutboxLag; maxLag > 0 && st.OldestPending > maxLag {
			return details, fmt.Errorf("outbox lag %s exceeds %s", st.OldestPending.Round(time.Second), maxLag)
		}
		return details, nil
	}

	// Payment approval and the PIN (ADR 0016), throttled per user. The TTLs outlast
	// the refill time, so an idle user's budget is not reset early.
	approvalStore := approvals.NewSQLStore(database)
	approvalService := approvals.NewService(approvalStore, approvals.Config{
		TTL:             cfg.ApprovalTTL,
		PINOnlyDailyCap: cfg.PINOnlyDailyCapKobo,
		ChallengeLimiter: httpx.NewRateLimiter(httpx.LimiterConfig{
			Rate: rate.Every(time.Hour / 30), Burst: 30, TTL: 2 * time.Hour,
		}),
		PINLimiter: httpx.NewRateLimiter(httpx.LimiterConfig{
			Rate: rate.Every(time.Hour / 10), Burst: 10, TTL: 2 * time.Hour,
		}),
	})
	pinResets := approvals.NewPINResets(approvalStore, otpCodes, httpx.NewRateLimiter(httpx.LimiterConfig{
		Rate: rate.Every(time.Hour / 5), Burst: 5, TTL: 2 * time.Hour,
	}))
	go janitor(ctx, log, "approval cleanup", time.Hour, approvalService.DeleteStale)

	adminUserIDs := make(map[string]struct{}, len(cfg.AdminUserIDs))
	for _, id := range cfg.AdminUserIDs {
		adminUserIDs[id] = struct{}{}
	}
	if len(adminUserIDs) == 0 {
		log.Warn("ADMIN_USER_IDS is empty; the /v1/admin routes are unreachable")
	}

	handler := api.NewRouter(api.Deps{
		Log:            log,
		Payments:       paymentsService,
		Accounts:       accounts,
		Statements:     ledgerStore,
		Identity:       identityService,
		Signup:         signupService,
		DeviceAuth:     deviceAuth,
		Approvals:      approvalService,
		PINResets:      pinResets,
		Balances:       ledgerStore,
		DevLiveness:    cfg.Notifications.SMSProvider == "simulated",
		SMSInbox:       inboxDep,
		KYC:            kycService,
		Admin:          adminService,
		AdminUserIDs:   adminUserIDs,
		OpenAPISpec:    openapiSpec,
		Metrics:        metricsReg,
		Readiness:      readiness,
		UserLimiter:    userLimiter,
		Triggers:       triggerStore,
		Idempotency:    idemStore,
		WebhookSecret:  cfg.Paystack.SecretKey,
		WebhookLimiter: webhookLimiter,
		WebhookDeduper: webhookStore,
		AuthLimiter:    authLimiter,
	})

	var httpHandler http.Handler = handler
	if tracingOn {
		httpHandler = otelhttp.NewHandler(handler, "payments-api")
	}

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           httpHandler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	serverErr := make(chan error, 1)
	go func() {
		log.Info("http listening", "addr", cfg.HTTPAddr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
	}()

	select {
	case err := <-serverErr:
		return err
	case <-ctx.Done():
		log.Info("shutdown signal received")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("http shutdown: %w", err)
	}
	log.Info("shutdown complete")
	return nil
}

// reconResolver adapts the payment service to recon.Resolver so a STATUS_MISMATCH
// can be converged to the PSP's true state during reconciliation.
type reconResolver struct{ svc *payments.Service }

func (r reconResolver) Resolve(ctx context.Context, reference string) error {
	_, err := r.svc.Resolve(ctx, reference)
	return err
}

// recipientLookup adapts the identity store for notifications.
type recipientLookup struct{ users *identity.SQLStore }

func (r recipientLookup) Recipient(ctx context.Context, userID string) (notifications.Recipient, error) {
	u, err := r.users.UserByID(ctx, userID)
	if err != nil {
		return notifications.Recipient{}, err
	}
	return notifications.Recipient{Email: u.Email, Phone: u.Phone}, nil
}

// creditRules adapts trigger rows to the notifications credit-alert shape.
type creditRules struct{ store *triggers.SQLStore }

func (c creditRules) CreditRules(ctx context.Context, userID string) ([]notifications.CreditRule, error) {
	ts, err := c.store.EventTriggers(ctx, userID)
	if err != nil {
		return nil, err
	}
	var out []notifications.CreditRule
	for _, t := range ts {
		var cfg struct {
			ThresholdKobo int64 `json:"threshold_kobo"`
		}
		if json.Unmarshal(t.Config, &cfg) == nil && cfg.ThresholdKobo > 0 {
			out = append(out, notifications.CreditRule{ID: t.ID, ThresholdKobo: cfg.ThresholdKobo})
		}
	}
	return out, nil
}

var watTZ = time.FixedZone("WAT", 60*60)

// dailyStatementAction sends a statement notification to every user when the
// daily-statement trigger fires.
type dailyStatementAction struct {
	users    *identity.SQLStore
	accounts payments.AccountResolver
	books    *ledger.Ledger
	notifier *notifications.Service
	log      *slog.Logger
}

func (a dailyStatementAction) Execute(ctx context.Context, t triggers.Trigger) error {
	if t.Name != "daily-statement" {
		return nil
	}
	users, err := a.users.ListUsers(ctx)
	if err != nil {
		return err
	}
	day := time.Now().In(watTZ).Format("2006-01-02")
	for _, u := range users {
		acct, err := a.accounts.UserWallet(ctx, u.ID)
		if err != nil {
			a.log.Warn("statement: wallet lookup failed", "user_id", u.ID, "error", err)
			continue
		}
		bal, err := a.books.Balance(ctx, acct)
		if err != nil {
			a.log.Warn("statement: balance failed", "user_id", u.ID, "error", err)
			continue
		}
		if err := a.notifier.SendStatement(ctx, u.ID, u.Handle,
			notifications.Recipient{Email: u.Email, Phone: u.Phone}, bal, day); err != nil {
			a.log.Warn("statement: send failed", "user_id", u.ID, "error", err)
		}
	}
	return nil
}

// janitor runs fn on an interval until ctx is cancelled, logging the number of
// rows removed. It backs the idempotency-key and outbox-retention cleanups.
func janitor(ctx context.Context, log *slog.Logger, name string, interval time.Duration, fn func(context.Context) (int64, error)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			n, err := fn(ctx)
			if err != nil {
				log.Error("janitor failed", "job", name, "error", err)
				continue
			}
			if n > 0 {
				log.Info("janitor ran", "job", name, "removed", n)
			}
		}
	}
}
