# Mobile App Plan (v1)

Status: **agreed 2026-12-26** in a structured design interview with the product
owner. This is the source of truth for the mobile app; each milestone's ADR
refines it. The research behind every decision lives in
[`docs/research/`](../research/):
[security](../research/mobile-security.md) ·
[UX](../research/mobile-ux.md) ·
[visual design](../research/mobile-visual-design.md) ·
[stack](../research/mobile-stack.md) ·
[vendors](../research/mobile-vendors.md).

> **Prototype mode (decided 2026-12-26): no external services.** This is a
> prototype, so everything runs in-house and no vendor account is needed. Every
> vendor named below sits behind an interface whose default implementation is
> simulated; the real adapter is only switched on if the project goes live.
> See [§0](#0-prototype-mode-in-house-stand-ins).

Several regulatory facts below come from secondary sources (law-firm summaries,
press). They are marked **(confirm with counsel)** and are config values, not
code constants, so they can change without a release.

---

## 0. Prototype mode: in-house stand-ins

| Planned vendor | In-house stand-in | Status |
|---|---|---|
| SMS: Termii, Africa's Talking | `internal/simsms`: messages kept in memory and shown at `/dev/sms?phone=…` (`SMS_PROVIDER=simulated`, the default; refused in production). Covers signup codes and payment-alert SMS. | Built |
| Payments: Paystack | `PSP_PROVIDER=memory`. Card top-up becomes a simulated checkout page with Pay / Decline / Time out buttons, so the `AWAITING_CONFIRMATION` path is testable (ADR 0018). | Memory PSP built; checkout page in M3 |
| BVN/NIN KYC | `kyc.FakeProvider` | Built |
| Liveness: Smile ID SmartSelfie | The liveness step of new-device enrollment and PIN reset is passed or failed by hand from a dev page (`/dev/liveness`). | Built |
| Email: Resend | Existing log sender (no recipient logged). | Built |
| Push: Firebase Cloud Messaging | No push. The app refreshes on open and on pull, and polls a pending payment while its screen is open (ADR 0019). | M4 |
| Crash reports: Crashlytics | None in the prototype; the app shows errors on screen in debug builds. | — |
| Device attestation: Play Integrity, App Attest | Skipped; devices stay `UNVERIFIED`. The hardware-backed device key and biometric approval key still work: they need no service. | — |
| Real-phone testing: Firebase Test Lab | The team's own low-end phones. | — |

The §9 tasks that only matter for a launch (store enrolment as an organisation,
SMS sender IDs, Smile ID's position, legal review) are deferred until the
project decides to go live.

---

## 1. Product

| Decision | Choice |
|---|---|
| Platforms | Android + iOS from one codebase; QA first on low-end Android (~83–88% of Nigerian phones). No web client in v1. |
| Users | Consumers only. No merchant or agent flows. |
| Language | English; every string externalised from day one; Nigerian Pidgin is the first addition. |
| Fees | None in v1. Fees need new ledger posting rules and are a separate project. |

**v1 features:** phone + SMS-code signup · BVN/NIN KYC with liveness selfie ·
balance · paginated history · card top-up (Paystack hosted checkout) · P2P to an
`@handle` showing the recipient's verified full name · withdrawal to a bank
(server-side account-name lookup, last 5 accounts saved) · shareable, verifiable
receipts · push + SMS alerts · help, tickets and per-payment disputes · in-app
account closure.

**Not in v1:** dedicated virtual account (bank-transfer funding), bills/airtime,
cards, saved cards, QR, request-money, fees, live chat, web app, merchant flows.

---

## 2. Regulatory stance

The licence route is not settled, so the app is designed for the strictest
likely CBN reading:

- **Device binding** (CBN circular of 12 March 2026, effective 1 July 2026 —
  confirm with counsel): one active device per account; device change requires
  re-activation with password, SMS code and BVN/NIN liveness; outgoing money
  capped at **₦20,000 for 24 h** on a new device; fraud monitoring covers inflows.
- **KYC tiers:** daily limits **and wallet balance caps** are config-driven,
  defaulting to the commonly cited CBN figures until counsel confirms them. Our
  current Tier 2 (₦500k/day, no balance cap) is above those figures.
- **Tier 0 (unverified) accounts cannot receive money.**
- **BVN access:** a CBN addendum effective 1 May 2026 reportedly limits BVN
  database access to CBN-licensed institutions. Get Smile ID's written position
  before building on BVN checks.
- **Consumer protection:** complaints channel with tracking (disputes, §5.8);
  NDPA consent at signup; financial and KYC records kept for the legal period
  (commonly cited 5 years — confirm with counsel) after account closure.

---

## 3. Security (target: OWASP MASVS-L2 plus selected MAS-R controls)

### 3.1 Identity and devices
- **Device identity** is a key pair generated in the phone's security hardware
  (Secure Enclave / StrongBox or TEE). Never IMEI.
- **One active device.** Logging in on a new device signs out the old one.
- **New device enrollment:** password → SMS code → Smile ID SmartSelfie matched
  against the onboarding selfie → 24 h of reduced limits; alerts go to the old
  device, SMS and email.

### 3.2 Payment approval
- Transfers, withdrawals and security changes are **signed on the phone** with a
  key that unlocks only with strong biometrics. The signature covers amount,
  payee and the payee name the user saw; the server verifies it.
- **6-digit transaction PIN**, set at onboarding, checked server-side, lockout
  after 5 wrong tries. New biometric enrollment invalidates the biometric key
  until the PIN is re-entered.

### 3.3 Sessions
- ~15-minute access tokens; refresh tokens rotate on every use, are bound to the
  device, and reuse revokes the family.
- App locks after 5 minutes in the background (biometric or PIN to unlock).
- "Log out all devices"; password change revokes every session.
- Replaces part of ADR 0008 (ADR 0015).

### 3.4 Device integrity
- Play Integrity (Android) and App Attest (iOS), verified server-side,
  **report-only for the first 4 weeks** after launch to measure false positives.
- Rooted / jailbroken / failed check: balance and history work; outgoing money
  capped at a small daily amount, with a plain explanation.
- Phones without Google Play (e.g. Huawei): fully supported, polling + SMS
  instead of push, longer new-device limits.

### 3.5 Screen and data protection
- Screenshots and screen recording blocked on sensitive screens (login, PIN,
  send flow, hidden balance); allowed on receipts.
- Android: hide overlays on sensitive screens; resist accessibility-service abuse.
- Push notifications carry generic text only ("Your payment was updated").
- No PII in client logs or crash reports; CI check enforces it.

### 3.6 Fraud and scam controls
- Always show the payee's KYC-verified full name before confirming.
- Full-screen warning before the first payment to a new payee.
- New payee: ₦50,000 total cap in their first 24 h (config).
- Velocity: ≤10 outgoing payments/hour, ≤3 new payees/day (config).
- All are checks in the payment `Gate` (ADR 0009) with a `payees` table.
- SIM-swap data is an optional signal only; nothing depends on it.

### 3.7 Admin and support
- Admins need TOTP; admin status comes from a role table (replacing the interim
  `ADMIN_USER_IDS` allowlist).
- **One person alone:** freeze; view users and payments with masked PII.
- **Two people:** unfreeze, reversal, tier change, device/PIN reset, any
  money-moving recon resolution.
- Every admin action goes in the hash-chained audit log.

### 3.8 Release
- Server-enforced minimum app version (`426 Upgrade Required`).
- Play App Signing, code obfuscation, SBOM, SDK review policy. No OTA code push.
- External MASVS-L2 penetration test before public launch.

---

## 4. User experience

- **Three outcomes only:** Successful, Failed, Processing. Processing never looks
  like success.
- **Pending timeline:** 0–2 min live Processing screen; after 2 min the user can
  leave ("We're confirming with the bank. Your money is safe."); at 30 min ops is
  alerted and a case opens, the user sees "Taking longer than usual, resolves
  within 24 hours" + Get help.
- **Money safety:** withdrawals stay held while pending (never released twice);
  top-ups are never credited before confirmation. No optimistic balance updates;
  no queuing payments for later when offline.
- **Send flow:** one review screen → biometric/PIN; confirm disables on first
  tap; retries reuse the same `Idempotency-Key`; sending the same payment again
  is blocked while one is unresolved.
- **Receipts:** only for `SUCCEEDED` and `REVERSED`. Share as image/PDF with
  reference + QR to a public verify page (reference, amount, status, date,
  masked names; needs a privacy review).
- **Amounts:** `₦1,250,000.00`, custom keypad, stored as kobo; times in WAT.
- **Performance budget:** download < 25 MB; cold start < 2 s on a 2 GB phone.
- **Accessibility:** WCAG 2.2 AA; 48 dp targets; 200% text tested; Help in the
  same place on every screen.

### 4.1 Visual design
- Brand lives in content (balance card, amounts, status, receipts); navigation
  and controls stay platform-native.
- System fonts (SF Pro / Roboto) with tabular figures; avoid fonts without ₦.
- Each of the six payment states has its own colour, icon and label; outgoing
  money is neutral, red only means failure.
- Haptics only on final outcomes; respect Reduce Motion; no shimmer on balance.
- Design tokens in W3C DTCG format, compiled to Dart.
- A contract designer runs a 2–4 week brand sprint (accent colour, core
  screens) on Apple/Google official Figma kits; quarterly reviews after.

---

## 5. Backend work (all under `/v1`, contract in `api/openapi.yaml`)

### 5.1 Identity (M1)
- Phone + SMS code signup, then handle/password, then PIN; email verified.
- Sessions per §3.3; `devices` table; device registration and enrollment.
- `approval_challenges` for signed approvals; PIN set/verify/change/reset.
- **Status 2026-12-28:** built, including PIN reset, except the migration that
  retires `/v1/auth/register`. Withdrawal approval waits for
  `POST /v1/bank-accounts/resolve` (§5.2).

### 5.2 Reads (M2)
- `GET /v1/me` — profile, KYC tier, limits and remaining allowance.
- `GET /v1/wallet` — available and held balance.
- `GET /v1/payments` — cursor-paginated, including pending items and incoming
  transfers (recipients can see credits).
- `GET /v1/recipients/lookup?handle=` — verified full name; ~30/hour/user.
- `GET /v1/banks` (cached); `POST /v1/bank-accounts/resolve`.
- `GET /v1/app-config` — minimum version, maintenance flag, feature flags.

### 5.3 Money flows (M3)
- Top-up: `/transaction/initialize` → hosted checkout in an in-app browser →
  deep link back → Processing until webhook / inquiry / polling resolves.
- Withdrawal: Paystack transfer-recipient flow; account name from the bank,
  never from the client; last 5 accounts saved.
- Signature verification on payments; Gate rules from §2 and §3.6.

### 5.4 Notifications (M4)
- Outbox consumer → FCM push (generic content) + SMS (Termii primary,
  Africa's Talking fallback, server-side OTP) + email (Resend).
- SMS alerts on by default, free, for amounts ≥ ₦1,000 (config; confirm once
  rate cards are in); users may turn them off once push works.
- Polling with backoff while a Processing screen is open.

### 5.5 Platform
- Client headers: `X-App-Version`, `X-Platform`, `X-Device-Id`.
- Rate limits: trust `X-Forwarded-For` only from configured proxies; key by
  user + device; generous IP limits on auth/webhook only; `Retry-After` on every
  429.
- OpenAPI drift check in CI; Dart client generated from the spec.

### 5.6 Support and admin (M5)
- `disputes` table + admin view with SLA timers; Help/FAQ, ticket form, phone.
- Admin roles, two-person control, mandatory TOTP (§3.7).

### 5.7 Account closure
- Zero balance and nothing pending; revoke all sessions and devices; delete
  marketing and notification data; remove the handle from lookups; keep
  financial/KYC records for the legal period.

---

## 6. Client architecture

- **Flutter** + an in-house native Kotlin/Swift module for: hardware keys,
  biometric-bound signing, Play Integrity / App Attest, `FLAG_SECURE`, and a
  pinned HTTP client (Flutter's default client ignores Android's network
  security config).
- Code lives in `mobile/` in this repo; CI runs path-filtered jobs.
- Vendors: Firebase Cloud Messaging, Firebase Crashlytics (strict no-PII rules),
  Smile ID Flutter SDK (server-issued short-lived tokens; Biometric KYC at
  onboarding, SmartSelfie on new devices). No Paystack mobile SDK.
- Testing: unit + widget; golden tests for review, processing, success, failed
  and receipt screens; end-to-end against the local `docker-compose` backend
  with fake PSP and KYC; nightly runs on real low-end phones in Firebase Test Lab.

---

## 7. Team

- Hire **one senior mobile engineer** (Flutter + native Android/iOS). The
  backend team owns API work.
- Contract product designer for the brand sprint.

---

## 8. Delivery

| Stage | Scope | Gate |
|---|---|---|
| **M0** ✅ | Payment idempotency scoped per user+kind (migration `0009`); admin gate by user id | Human review |
| **Prototype** (1–2 wks) | Flutter app on 3 phones (2×2 GB, 1×3 GB, Android 10–12) | p50 cold start < 2 s, p90 < 3 s; download < 25 MB; < 5% janky frames on a 500-item list; < 200 MB RAM; native key + biometric signing + Play Integrity + `FLAG_SECURE` working. **Fail → Kotlin Multiplatform, Android first.** |
| **M1** | Identity rework (§5.1) | ADR 0015, 0016 |
| **M2** | Read endpoints (§5.2) | ADR 0021 |
| **M3** | Money flows + Gate rules (§5.3) | ADR 0017, 0018 |
| **M4** | Notifications (§5.4) | ADR 0019 |
| **M5** | Support + admin (§5.6) | ADR 0020 |
| **M6** | Hardening, external pen test, closed beta | — |

**ADRs** (each reviewed by a human before its milestone starts):
0015 sessions and device binding · 0016 signed approval and PIN · 0017 fraud and
limit rules in the Gate · 0018 hosted-checkout top-up · 0019 push and SMS ·
0020 admin roles, two-person control, TOTP · 0021 API contract, codegen, version
gating · 0022 mobile architecture (incl. `mobile/` folder, `AGENTS.md` update,
device farm).

**Launch:** ~100-user closed beta for 4 weeks at Tier 1 limits with attestation
in report-only mode → Play staged rollout 10% → 50% → 100% and iOS phased
release. Go/no-go: pen-test findings fixed, zero ledger invariant breaches,
Processing-resolution rate measured.

---

## 9. Before a real launch (deferred while this is a prototype)

- [ ] Enrol in the Apple Developer Program and Google Play Console **as an
      organisation** (D-U-N-S number; verification takes weeks).
- [ ] Register SMS sender IDs on each network (~2–3 weeks); get Termii and
      Africa's Talking rate cards.
- [ ] Get Smile ID's written position on the May 2026 BVN-access addendum and
      NIBSS consent (iGree).
- [ ] Legal review: March 2026 device-binding circular, tier limits and balance
      caps, record retention.
- [ ] Write the job brief for the senior mobile engineer.
- [ ] Brief the contract designer.

---

## 10. Open risks

- Paystack's Flutter SDK is alpha and stale; we avoid it via hosted checkout.
- No credible low-end-Android benchmark exists for any stack; the prototype
  gate decides.
- Regulatory figures are unconfirmed; all are config.
- Commonly cited CBN limits are lower than ours; changing them affects existing
  users' allowances.
- Some brand and design claims in the research are second-hand; test colour and
  trust choices with Nigerian users.
