package config

import (
	"testing"
)

func setBaseEnv(t *testing.T) {
	t.Helper()
	t.Setenv("DATABASE_URL", "postgres://payments:payments@localhost:5432/payments?sslmode=disable")
	t.Setenv("APP_ENV", "development")
	t.Setenv("PAYSTACK_SECRET_KEY", "")
	t.Setenv("PAYSTACK_BASE_URL", "https://api.paystack.co")
	t.Setenv("HTTP_ADDR", ":8080")
	t.Setenv("OUTBOX_POLL_INTERVAL", "1s")
	t.Setenv("OUTBOX_BATCH_SIZE", "100")
	t.Setenv("INQUIRY_POLL_INTERVAL", "30s")
	t.Setenv("SETTLEMENT_POLL_INTERVAL", "30s")
	t.Setenv("INTEGRITY_CHECK_INTERVAL", "5m")
	t.Setenv("AUTH_SESSION_TTL", "720h")
	t.Setenv("IDEMPOTENCY_TTL", "24h")
	t.Setenv("ADMIN_EMAILS", "")
	t.Setenv("ADMIN_USER_IDS", "")
	t.Setenv("TOTP_ENCRYPTION_KEY", "")
}

func TestLoadValidDevelopmentConfig(t *testing.T) {
	setBaseEnv(t)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Outbox.BatchSize != 100 {
		t.Errorf("batch size = %d, want 100", cfg.Outbox.BatchSize)
	}
	if cfg.UserRateLimit.Burst != 20 {
		t.Errorf("user rate burst = %d, want default 20", cfg.UserRateLimit.Burst)
	}
}

func TestLoadRejectsInvalidConfig(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
	}{
		{"missing database", map[string]string{"DATABASE_URL": ""}},
		{"empty http addr", map[string]string{"HTTP_ADDR": ""}},
		{"bad paystack url", map[string]string{"PAYSTACK_BASE_URL": "api.paystack.co"}},
		{"bad paystack scheme", map[string]string{"PAYSTACK_BASE_URL": "ftp://api.paystack.co"}},
		{"non-positive batch", map[string]string{"OUTBOX_BATCH_SIZE": "0"}},
		{"non-positive poll interval", map[string]string{"OUTBOX_POLL_INTERVAL": "0s"}},
		{"non-positive inquiry", map[string]string{"INQUIRY_POLL_INTERVAL": "0s"}},
		{"non-positive settlement", map[string]string{"SETTLEMENT_POLL_INTERVAL": "0s"}},
		{"non-positive integrity", map[string]string{"INTEGRITY_CHECK_INTERVAL": "0s"}},
		{"non-positive auth ttl", map[string]string{"AUTH_SESSION_TTL": "0s"}},
		{"non-positive idempotency ttl", map[string]string{"IDEMPOTENCY_TTL": "0s"}},
		{"prod missing paystack key", map[string]string{"APP_ENV": "production"}},
		{"legacy admin emails", map[string]string{"ADMIN_EMAILS": "boss@example.com"}},
		{"admin id not a user id", map[string]string{"ADMIN_USER_IDS": "boss@example.com"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setBaseEnv(t)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			if _, err := Load(); err == nil {
				t.Fatalf("expected an error for %s", tc.name)
			}
		})
	}
}

func TestLoadAllowsProductionWithPaystackKey(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("APP_ENV", "production")
	t.Setenv("PAYSTACK_SECRET_KEY", "sk_live_example")
	t.Setenv("TOTP_ENCRYPTION_KEY", "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
	setOTPKeys(t)
	if _, err := Load(); err != nil {
		t.Fatalf("production config with a key should load: %v", err)
	}
}

const (
	testOTPKey    = "202122232425262728292a2b2c2d2e2f303132333435363738393a3b3c3d3e3f"
	testSignupKey = "404142434445464748494a4b4c4d4e4f505152535455565758595a5b5c5d5e5f"
)

func setOTPKeys(t *testing.T) {
	t.Helper()
	t.Setenv("OTP_HMAC_KEY", testOTPKey)
	t.Setenv("SIGNUP_TOKEN_KEY", testSignupKey)
	t.Setenv("TERMII_API_KEY", "tk_test") // production refuses the simulated SMS provider
}

// TestLoadSMSProvider covers SMS_PROVIDER: simulated by default (in-house
// prototype), termii when a key is set, and never simulated in production.
func TestLoadSMSProvider(t *testing.T) {
	t.Run("defaults to simulated without a Termii key", func(t *testing.T) {
		setBaseEnv(t)
		t.Setenv("TERMII_API_KEY", "")
		t.Setenv("SMS_PROVIDER", "")
		cfg, err := Load()
		if err != nil || cfg.Notifications.SMSProvider != "simulated" {
			t.Fatalf("provider = %v, err = %v; want simulated", cfg, err)
		}
	})
	t.Run("defaults to termii with a key", func(t *testing.T) {
		setBaseEnv(t)
		t.Setenv("TERMII_API_KEY", "tk_test")
		t.Setenv("SMS_PROVIDER", "")
		cfg, err := Load()
		if err != nil || cfg.Notifications.SMSProvider != "termii" {
			t.Fatalf("err = %v; want termii", err)
		}
	})
	t.Run("termii channel defaults to transactional dnd", func(t *testing.T) {
		setBaseEnv(t)
		t.Setenv("TERMII_API_KEY", "tk_test")
		t.Setenv("TERMII_CHANNEL", "")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if cfg.Notifications.TermiiChannel != "dnd" {
			t.Errorf("TermiiChannel = %q, want dnd", cfg.Notifications.TermiiChannel)
		}
	})
	bad := map[string]map[string]string{
		"termii without a key": {"SMS_PROVIDER": "termii", "TERMII_API_KEY": ""},
		"unknown provider":     {"SMS_PROVIDER": "carrier-pigeon"},
		"bad termii channel":   {"TERMII_API_KEY": "tk_test", "TERMII_CHANNEL": "cheap"},
	}
	for name, env := range bad {
		t.Run(name, func(t *testing.T) {
			setBaseEnv(t)
			for k, v := range env {
				t.Setenv(k, v)
			}
			if _, err := Load(); err == nil {
				t.Fatalf("expected an error for %s", name)
			}
		})
	}
	t.Run("simulated refused in production", func(t *testing.T) {
		setBaseEnv(t)
		t.Setenv("APP_ENV", "production")
		t.Setenv("PAYSTACK_SECRET_KEY", "sk_live_example")
		t.Setenv("TOTP_ENCRYPTION_KEY", "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
		setOTPKeys(t)
		t.Setenv("SMS_PROVIDER", "simulated")
		if _, err := Load(); err == nil {
			t.Fatal("simulated SMS must be refused in production")
		}
	})
}

// TestLoadOTPKeys covers OTP_HMAC_KEY and SIGNUP_TOKEN_KEY (ADR 0015).
func TestLoadOTPKeys(t *testing.T) {
	prod := func(t *testing.T) {
		setBaseEnv(t)
		t.Setenv("APP_ENV", "production")
		t.Setenv("PAYSTACK_SECRET_KEY", "sk_live_example")
		t.Setenv("TOTP_ENCRYPTION_KEY", "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
		setOTPKeys(t)
	}
	bad := map[string]map[string]string{
		"missing OTP key in production":    {"OTP_HMAC_KEY": ""},
		"missing signup key in production": {"SIGNUP_TOKEN_KEY": ""},
		"short OTP key":                    {"OTP_HMAC_KEY": "too-short"},
		"same key twice":                   {"SIGNUP_TOKEN_KEY": testOTPKey},
		"zero budget":                      {"OTP_DAILY_BUDGET": "0"},
	}
	for name, env := range bad {
		t.Run(name, func(t *testing.T) {
			prod(t)
			for k, v := range env {
				t.Setenv(k, v)
			}
			if _, err := Load(); err == nil {
				t.Fatalf("expected an error for %s", name)
			}
		})
	}
	t.Run("development may omit both", func(t *testing.T) {
		setBaseEnv(t)
		t.Setenv("OTP_HMAC_KEY", "")
		t.Setenv("SIGNUP_TOKEN_KEY", "")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("development without keys: %v", err)
		}
		if cfg.OTPDailyBudget != 5000 {
			t.Errorf("OTPDailyBudget = %d, want default 5000", cfg.OTPDailyBudget)
		}
	})
}

func TestLoadRejectsProductionWithoutTOTPKey(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("APP_ENV", "production")
	t.Setenv("PAYSTACK_SECRET_KEY", "sk_live_example")
	if _, err := Load(); err == nil {
		t.Fatal("expected an error when TOTP_ENCRYPTION_KEY is missing in production")
	}
}

func TestLoadRejectsBadTOTPKey(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("TOTP_ENCRYPTION_KEY", "not-a-32-byte-key")
	if _, err := Load(); err == nil {
		t.Fatal("expected an error for an invalid TOTP_ENCRYPTION_KEY")
	}
}

func TestLoadAdminUserIDsKeepsCase(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("ADMIN_USER_IDS", " usr_ABC123 , usr_def456 ,")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	want := []string{"usr_ABC123", "usr_def456"}
	if len(cfg.AdminUserIDs) != len(want) {
		t.Fatalf("admin ids = %v, want %v", cfg.AdminUserIDs, want)
	}
	for i := range want {
		if cfg.AdminUserIDs[i] != want[i] {
			t.Errorf("admin id %d = %q, want %q", i, cfg.AdminUserIDs[i], want[i])
		}
	}
}
