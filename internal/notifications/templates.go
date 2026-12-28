package notifications

import "fmt"

// Data is the information used to render a message.
type Data struct {
	AmountKobo  int64
	BalanceKobo int64
	Reference   string
	Kind        string
	Handle      string
}

// Render builds the subject and body for a template. Unknown templates fall back
// to a generic message.
func Render(template string, d Data) (subject, body string) {
	switch template {
	case "payment.succeeded":
		subject = "Payment successful"
		body = fmt.Sprintf("Your %s of %s succeeded. Reference: %s.", label(d.Kind), formatNaira(d.AmountKobo), d.Reference)
	case "payment.failed":
		subject = "Payment failed"
		body = fmt.Sprintf("Your %s of %s failed. Reference: %s.", label(d.Kind), formatNaira(d.AmountKobo), d.Reference)
	case "payment.reversed":
		subject = "Payment reversed"
		body = fmt.Sprintf("A %s of %s was reversed. Reference: %s.", label(d.Kind), formatNaira(d.AmountKobo), d.Reference)
	case "withdrawal.settled":
		subject = "Withdrawal settled"
		body = fmt.Sprintf("Your withdrawal of %s has settled. Reference: %s.", formatNaira(d.AmountKobo), d.Reference)
	case "credit.alert":
		subject = "Credit alert"
		body = fmt.Sprintf("A credit of %s was added to your wallet. Reference: %s.", formatNaira(d.AmountKobo), d.Reference)
	case "statement.daily":
		subject = "Your daily statement"
		body = fmt.Sprintf("Hi %s, your wallet balance is %s.", d.Handle, formatNaira(d.BalanceKobo))
	case "security.pin_locked":
		subject = "Your PIN is locked"
		body = "Your PIN was locked after 5 wrong tries. You can reset it in the app. If this wasn't you, contact support now."
	case "security.pin_changed":
		subject = "Your PIN was changed"
		body = "Your transaction PIN was changed. If this wasn't you, contact support now."
	case "security.pin_reset":
		subject = "Your PIN was reset"
		body = "Your transaction PIN was reset on your phone. If this wasn't you, contact support now."
	case "security.approval_key_replaced":
		subject = "Fingerprint approval was reset"
		body = "Fingerprint approval was set up again on your phone. Lower limits apply for 24 hours. If this wasn't you, contact support now."
	default:
		subject = "Notification"
		body = "You have a new notification."
	}
	return subject, body
}

func label(kind string) string {
	switch kind {
	case "TOPUP":
		return "top-up"
	case "TRANSFER":
		return "transfer"
	case "WITHDRAWAL":
		return "withdrawal"
	default:
		return "payment"
	}
}

// formatNaira formats integer kobo as naira with two decimals (no floats).
func formatNaira(kobo int64) string {
	neg := kobo < 0
	if neg {
		kobo = -kobo
	}
	s := fmt.Sprintf("₦%d.%02d", kobo/100, kobo%100)
	if neg {
		return "-" + s
	}
	return s
}
