package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"

	"payments/internal/identity"
	"payments/internal/notifications"
	"payments/internal/otp"
	"payments/internal/platform/config"
	"payments/internal/secrets"
)

// otpSMS adapts a notifications.Sender to otp.SMS.
type otpSMS struct{ sender notifications.Sender }

func (o otpSMS) SendSMS(ctx context.Context, phone, body string) error {
	return o.sender.Send(ctx, notifications.Message{
		Channel: notifications.ChannelSMS, Template: "otp", To: phone, Body: body,
	})
}

// buildSignup wires phone-first signup and device authentication (ADR 0015)
// over the given SMS sender.
func buildSignup(cfg *config.Config, database *sql.DB, users *identity.SQLStore, sms otp.SMS) (*identity.Signup, *identity.DeviceAuth, *otp.Service, *otp.SQLStore, error) {
	otpKey, err := keyOrDev(cfg, cfg.OTPHMACKey, "otp-hmac")
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("OTP_HMAC_KEY: %w", err)
	}
	signupKey, err := keyOrDev(cfg, cfg.SignupTokenKey, "signup-token")
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("SIGNUP_TOKEN_KEY: %w", err)
	}
	otpStore := otp.NewSQLStore(database)
	codes, err := otp.NewService(otpStore, sms, otp.Config{HMACKey: otpKey, DailyBudget: cfg.OTPDailyBudget})
	if err != nil {
		return nil, nil, nil, nil, err
	}
	signup, err := identity.NewSignup(users, users, codes, signupKey)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	// Liveness is required for every new device: the strictest reading of
	// ADR 0015 §6 (the tier-0 exemption is not wired in the prototype).
	return signup, identity.NewDeviceAuth(users, users, codes), codes, otpStore, nil
}

// keyOrDev parses a configured key, or in development derives a distinct dev
// key per purpose (config validation already refuses empty keys elsewhere).
func keyOrDev(cfg *config.Config, value, purpose string) ([]byte, error) {
	if value != "" {
		return secrets.ParseKey(value)
	}
	if cfg.Env != "development" {
		return nil, fmt.Errorf("required when APP_ENV=%q", cfg.Env)
	}
	sum := sha256.Sum256(append(secrets.DevKey(), []byte(purpose)...))
	return sum[:], nil
}
