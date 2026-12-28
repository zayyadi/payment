# Validating live providers (simple version)

The Resend, Termii, Smile ID and Paystack settlement adapters are written against
their public HTTP APIs and covered by contract tests with a fake server. Before
using them in production, run one **real** call with your real/sandbox keys.

## 1. Contract tests (no keys, run in CI)

```bash
go test ./internal/notifications/ ./internal/payments/psp/ ./internal/kyc/ ./internal/recon/
```

These check the request shape, auth header, and response handling for each
provider.

## 2. One live call per provider

Use `cmd/verify-providers`. It reads the same environment variables the server
uses and makes a single call, printing OK or the error.

### Resend (email)

```bash
RESEND_API_KEY=re_... RESEND_FROM='Payments <no-reply@yourdomain.com>' \
  go run ./cmd/verify-providers -provider resend -to you@yourdomain.com
```

### Termii (SMS)

```bash
TERMII_API_KEY=... TERMII_SENDER_ID=Payments \
  go run ./cmd/verify-providers -provider termii -to +2348012345678
```

### Smile ID (KYC)

Use a sandbox test BVN or NIN:

```bash
SMILE_ID_API_KEY=... SMILE_ID_PARTNER_ID=... SMILE_ID_BASE_URL=https://sandbox.smileidentity.com \
  go run ./cmd/verify-providers -provider smileid -bvn 12345678901
```

### Paystack settlement

```bash
PAYSTACK_SECRET_KEY=sk_test_... \
  go run ./cmd/verify-providers -provider paystack-settlement -date 2026-12-25
```

If the Paystack settlement endpoint path or JSON shape differs from the adapter,
update `internal/recon/source_paystack.go` and its contract test.

## 3. Things to check with the provider's docs/sandbox

- **Resend:** `/emails` with `Authorization: Bearer` and `{from,to,subject,html}`.
- **Termii:** `/api/sms/send` with `{to,from,sms,type,channel,api_key}`. Note
  Termii says use the `dnd` (transactional) route for OTP/alerts; the adapter
  currently sends `channel: "generic"` — switch it if your account requires the
  transactional route/sender ID.
- **Smile ID:** request path `/v1/id_verification`, the HMAC signature headers,
  and the `ResultCode` success prefix (`08...`). Adjust `internal/kyc/smileid.go`
  and its test if your contract differs.
- **Paystack settlement:** endpoint `/settlement?from=&to=` and the `data[]`
  fields (`reference`, `amount`, `status`, `settled_at`).
