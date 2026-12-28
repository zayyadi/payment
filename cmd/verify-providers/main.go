// Command verify-providers makes one real call to a configured provider (Resend,
// Termii, Smile ID, or Paystack settlement) so you can validate live/sandbox
// credentials before production.
//
// Example:
//
//	RESEND_API_KEY=re_... go run ./cmd/verify-providers -provider resend -to you@example.com
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"payments/internal/kyc"
	"payments/internal/notifications"
	"payments/internal/recon"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
}

func run() error {
	provider := flag.String("provider", "", "resend|termii|smileid|paystack-settlement")
	to := flag.String("to", "", "recipient email (resend) or phone (termii)")
	bvn := flag.String("bvn", "", "BVN for smileid (11 digits)")
	nin := flag.String("nin", "", "NIN for smileid (11 digits)")
	dateStr := flag.String("date", "", "settlement date YYYY-MM-DD (default: yesterday WAT)")
	flag.Parse()

	ctx := context.Background()
	switch *provider {
	case "resend":
		key := os.Getenv("RESEND_API_KEY")
		if key == "" {
			return fmt.Errorf("RESEND_API_KEY is not set")
		}
		if *to == "" {
			return fmt.Errorf("-to email is required")
		}
		s := notifications.NewResendSender(notifications.ResendConfig{
			BaseURL: os.Getenv("RESEND_BASE_URL"),
			APIKey:  key,
			From:    envOr("RESEND_FROM", "Payments <no-reply@example.com>"),
		})
		if err := s.Send(ctx, notifications.Message{
			UserID: "verify", Channel: notifications.ChannelEmail, Template: "provider.verify",
			To: *to, Subject: "Payments provider check", Body: "This is a live provider check from Payments.",
		}); err != nil {
			return err
		}
		fmt.Println("resend: OK")

	case "termii":
		key := os.Getenv("TERMII_API_KEY")
		if key == "" {
			return fmt.Errorf("TERMII_API_KEY is not set")
		}
		if *to == "" {
			return fmt.Errorf("-to phone is required")
		}
		s := notifications.NewTermiiSender(notifications.TermiiConfig{
			BaseURL:  os.Getenv("TERMII_BASE_URL"),
			APIKey:   key,
			SenderID: envOr("TERMII_SENDER_ID", "Payments"),
		})
		if err := s.Send(ctx, notifications.Message{
			UserID: "verify", Channel: notifications.ChannelSMS, Template: "provider.verify",
			To: *to, Body: "Payments provider check",
		}); err != nil {
			return err
		}
		fmt.Println("termii: OK")

	case "smileid":
		key := os.Getenv("SMILE_ID_API_KEY")
		partner := os.Getenv("SMILE_ID_PARTNER_ID")
		if key == "" || partner == "" {
			return fmt.Errorf("SMILE_ID_API_KEY and SMILE_ID_PARTNER_ID are required")
		}
		req := kyc.VerifyRequest{UserID: "verify", FirstName: "Test", LastName: "User"}
		switch {
		case *bvn != "":
			req.IDType, req.IDNumber = kyc.IDTypeBVN, *bvn
		case *nin != "":
			req.IDType, req.IDNumber = kyc.IDTypeNIN, *nin
		default:
			return fmt.Errorf("-bvn or -nin is required")
		}
		c := kyc.NewSmileIDClient(kyc.SmileIDConfig{
			BaseURL:   os.Getenv("SMILE_ID_BASE_URL"),
			APIKey:    key,
			PartnerID: partner,
		})
		res, err := c.Verify(ctx, req)
		if err != nil {
			return err
		}
		fmt.Printf("smileid: verified=%v provider_ref=%s reason=%q\n", res.Verified, res.ProviderRef, res.Reason)
		if !res.Verified {
			return fmt.Errorf("document not verified: %s", res.Reason)
		}

	case "paystack-settlement":
		key := os.Getenv("PAYSTACK_SECRET_KEY")
		if key == "" {
			return fmt.Errorf("PAYSTACK_SECRET_KEY is not set")
		}
		date := recon.PreviousBusinessDay(time.Now())
		if *dateStr != "" {
			d, err := recon.ParseBusinessDate(*dateStr)
			if err != nil {
				return err
			}
			date = d
		}
		c := recon.NewPaystackSettlementClient(recon.PaystackSettlementConfig{
			BaseURL:   os.Getenv("PAYSTACK_BASE_URL"),
			SecretKey: key,
		})
		rows, err := c.Fetch(ctx, date)
		if err != nil {
			return err
		}
		fmt.Printf("paystack-settlement: OK (%d rows for %s)\n", len(rows), date.Format("2006-01-02"))

	default:
		return fmt.Errorf("unknown -provider %q (use resend, termii, smileid, or paystack-settlement)", *provider)
	}
	return nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
