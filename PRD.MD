# PRD: NGN Wallet & P2P Payment Platform

| Field | Value |
|---|---|
| **Document owner** | Engineering Lead (team of 3) |
| **Status** | Draft v0.1 — for internal review |
| **Last updated** | 2026-11-21 |
| **Target launch** | v1 internal beta: T+10 weeks; public beta: T+14 weeks |
| **Related docs** | System Design Document v0.2 (Sections 0–4.3 delivered), ADR log |

---

## 1. Problem Statement

Nigerian retail users need a fast, low-friction way to hold NGN, send money to each other instantly, and top up / withdraw via mobile money and cards. Existing options are either bank apps with poor UX and multi-day settlement for P2P, or fintech apps that hide fee structures and fail opaquely when the PSP has an unknown outcome (money "disappears" for hours).

We are building a wallet + P2P platform where:
- P2P transfers settle **instantly** (internal ledger move, no PSP dependency).
- Top-ups and withdrawals via **Paystack** (card + mobile money).
- Every money movement is **provably recorded** in a double-entry ledger (auditable, reversible only by compensating entry).
- Unknown PSP outcomes are **never guessed** — the payment enters an explicit `AWAITING_CONFIRMATION` state, resolved by status inquiry and daily reconciliation.
- Notifications tell the user the truth about state transitions.

**Why now:** Partner-bank sponsorship is in place; Paystack integration is standard; the hard part is correctness (ledger + unknown outcomes), which we are designing for from day one rather than retrofitting.

---

## 2. Goals & Non-Goals

### 2.1 Goals (v1)
- **G1:** A user can register, complete KYC, and hold an NGN wallet.
- **G2:** A user can top up via card or mobile money through Paystack.
- **G3:** A user can send an instant internal P2P transfer to another user by `@handle`.
- **G4:** A user can withdraw to a Nigerian bank account via Paystack Transfers.
- **G5:** Every money movement is recorded in a double-entry, append-only ledger; balances are derivable; corrections are by reversal only.
- **G6:** PSP timeouts never produce a wrong client-facing state — the client sees `PENDING` / `AWAITING_CONFIRMATION`, never a lie.
- **G7:** A daily reconciliation job matches our ledger against Paystack settlement and surfaces exceptions.
- **G8:** Users receive email and SMS notifications on payment state transitions, honoring preferences and deduplication.
- **G9:** Scheduled (cron) and event-based triggers (e.g., "notify on credit > ₦100k") work reliably without double-execution.
- **G10:** The system sustains **500 TPS peak inbound writes** with **99.9% monthly availability** and **zero unbalanced ledger transactions**.

### 2.2 Non-Goals (v1)
- Multi-currency, FX, cross-border.
- Lending, savings, virtual cards, bill payments.
- Chargeback/dispute workflow (recon flags; manual handling).
- Real-time websocket push (polling + email/SMS only).
- Microservices, Kafka, Kubernetes, Temporal (see ADRs).
- Automated regulatory reporting (manual export in v1).
- Admin MFA beyond basic TOTP (hardening step before public beta, but not blocking internal beta).

---

## 3. Target Users & Personas

| Persona | Description | Primary needs |
|---|---|---|
| **Ada (retail sender)** | 28, Lagos, salaried, sends money to family weekly. | Instant P2P, low fees, clear status, SMS confirmation. |
| **Chidi (small merchant)** | 35, receives many small P2P payments daily. | Fast credit, reliable statement, no missing funds. |
| **Ngozi (occasional user)** | 42, tops up via mobile money, withdraws monthly. | Simple top-up/withdrawal, no surprise failures. |
| **Ops/Admin (internal)** | Support staff, risk analyst. | Freeze wallet, reverse txn, inspect recon exceptions, audit trail. |

---

## 4. Scope & Features (v1)

### 4.1 Feature List with Acceptance Criteria

#### F-1: Registration & KYC
- User signs up with phone + email + password (Argon2id hash).
- KYC via Smile ID: BVN + NIN verification. Wallet limits enforced by KYC tier (Tier 1: ₦50k daily; Tier 2: ₦500k; Tier 3: ₦5M).
- **Acceptance:** Unverified user can receive P2P but cannot top up or withdraw beyond ₦0; KYC submission returns within 60s p95; failed KYC shows actionable reason.

#### F-2: Top-up via Paystack
- `POST /v1/topups` with amount, channel (card / mobile money).
- Synchronous success returns `SUCCEEDED` + new balance.
- PSP timeout → `202 Accepted`, `AWAITING_CONFIRMATION`, resolved by inquiry worker (≤60s p95) or recon (≤T+1 day).
- **Acceptance:** Simulated PSP timeout never produces `FAILED` when the charge actually succeeded; duplicate `Idempotency-Key` returns the same response body within 24h.

#### F-3: P2P Transfer
- `POST /v1/transfers` by `@handle` or account number.
- Synchronous, p99 < 300ms. No PSP call on hot path.
- Insufficient balance, frozen wallet, limit exceeded → `422` with reason.
- **Acceptance:** Two concurrent transfers from the same wallet where the sum exceeds balance → exactly one succeeds, one gets `insufficient_funds`. No overdraft.

#### F-4: Withdrawal
- `POST /v1/withdrawals` to a verified bank account.
- Async: `202 Accepted` with `payment_id`; status via polling or notification.
- **Acceptance:** PSP rejection (invalid account) transitions to `FAILED` and reverses the ledger debit within 5s.

#### F-5: Refund / Reversal
- User-initiated refund of a failed top-up (rare); system-initiated reversal after recon mismatch; admin-initiated reversal with reason code.
- **Acceptance:** Reversal is a **new** ledger transaction with `reversal_of` set; original entries untouched; wallet may go negative only for system reversals (flagged, blocks outbound).

#### F-6: Notifications
- Email (Resend) and SMS (Termii) on `payment.succeeded`, `payment.failed`, `payment.reversed`, `withdrawal.settled`.
- User preferences per channel; quiet hours honored (non-transactional only).
- **Acceptance:** Duplicate event → exactly one send. Rate limit: ≤10 SMS/user/hour.

#### F-7: Statement
- `GET /v1/statements?from=&to=` returns CSV/JSON derived from ledger entries.
- **Acceptance:** Sum of statement lines equals current balance (proven by invariant test).

#### F-8: Admin
- Freeze/unfreeze wallet; reverse payment with reason; view recon exceptions; audit log.
- **Acceptance:** Every admin action is logged with actor, reason, timestamp; audit log is append-only and hash-chained.

#### F-9: Reconciliation
- Nightly job matches Paystack settlement against ledger.
- **Acceptance:** 100% of settlement rows either matched or in `recon_exceptions`; auto-resolves status mismatches; amount mismatches require human review.

#### F-10: Triggers
- Cron: daily statement email at 08:00 WAT.
- Event rule: user-defined "notify when credit > ₦X" (v1: single threshold per user).
- **Acceptance:** A timer fires exactly once even with 2 app instances running. Event rule evaluated exactly once per qualifying event.

#### F-11: Event Backbone
- Every state transition emits an event via transactional outbox.
- Consumers: notifications, triggers, analytics (v2).
- **Acceptance:** No event lost on crash; at-least-once delivery; per-aggregate ordering preserved.

#### F-12: API Idempotency
- All mutating endpoints accept `Idempotency-Key` header.
- **Acceptance:** Replay within 24h returns the original response verbatim; key reuse with different body → `409`.

---

## 5. Non-Functional Requirements

| ID | Requirement | Target | Measurement |
|---|---|---|---|
| N-1 | API availability | 99.9% monthly | Uptime check, 1-min interval |
| N-2 | P2P p99 latency | < 300 ms | Server-side histogram |
| N-3 | Top-up p99 latency (incl. PSP) | < 5 s | Same |
| N-4 | Peak inbound writes | 500 TPS sustained 5 min; 1,000 TPS burst 30 s | Load test quarterly |
| N-5 | Durability | Zero acknowledged-write loss | `synchronous_commit=on`, fsync |
| N-6 | Ledger integrity | Zero unbalanced txns; invariant checker every 5 min | Alert on any drift |
| N-7 | RPO | ≤ 5 min | Streaming replica + WAL archive |
| N-8 | RTO | ≤ 30 min | Manual failover runbook, game day monthly |
| N-9 | Event delivery | ≤ 5 s p99 commit → consumed | Outbox lag metric |
| N-10 | Notification delivery | ≤ 30 s p95 | Provider webhook + internal metric |
| N-11 | Recon completion | ≤ 15 min after settlement file available | Job duration histogram |
| N-12 | Observability | 100% requests traceable by `request_id` | Structured log + OTel |
| N-13 | Security | PCI SAQ-A (no PAN on servers); TLS 1.3; secrets in env | Config audit |
| N-14 | Auditability | Every admin action logged, hash-chained | Audit log verification job |

---

## 6. User Stories (v1, prioritized)

### Must-have (P0)
- **US-1:** As Ada, I can top up ₦5,000 via card and see my new balance within 5 seconds, so I can send it to family.
- **US-2:** As Ada, I can send ₦2,500 to @chidi and it lands instantly, so I know it's done.
- **US-3:** As Ada, when a top-up is pending, I see "Processing" not "Failed," so I don't panic.
- **US-4:** As Chidi, I get an SMS when I'm credited, so I can release goods.
- **US-5:** As Ngozi, I can withdraw to my GTBank account and get notified when it settles.
- **US-6:** As ops, I can freeze a wallet and reverse a fraudulent txn with a reason.
- **US-7:** As ops, I see a daily recon report with any mismatches.

### Should-have (P1)
- **US-8:** As Ada, I can download my statement.
- **US-9:** As Ada, I get a daily statement email.
- **US-10:** As Chidi, I can set "alert me on credits > ₦100k."

### Nice-to-have (P2, defer to v2)
- Saved beneficiaries.
- Scheduled transfers.
- In-app chat with support.

---

## 7. Success Metrics

| Metric | Target (Month 3 post-launch) |
|---|---|
| Registered users | 5,000 |
| DAU / MAU | 25% |
| P2P transactions / day | 30,000 |
| Top-up success rate (sync + async) | ≥ 99.5% |
| Top-up sync success rate (no inquiry needed) | ≥ 95% |
| Reconciliation match rate | ≥ 99.9% |
| p99 P2P latency | < 300 ms |
| Ledger invariant violations | 0 |
| Duplicate notification rate | < 0.01% |
| Support tickets / 1,000 txns | < 2 |

---

## 8. Risks & Mitigations

| Risk | Likelihood | Impact | Mitigation |
|---|---|---|---|
| Paystack outage or rate limit breach | Medium | High | Queue top-ups; P2P path independent; fallback PSP interface |
| PSP webhook forgery / replay | Low | High | HMAC verify; never credit from webhook alone — always verify |
| Ledger bug causes money loss | Low | Critical | Property-based tests; continuous invariant checker; append-only |
| Single VPS failure | Medium | High | Streaming replica + documented 30-min failover; monthly game day |
| Regulatory change (CBN) | Medium | Medium | Partner-bank sponsorship; manual reporting workflow |
| Team capacity (3 engineers) | High | High | Ruthless scope; deferred features explicit; no gold-plating |
| SMS provider deliverability in Nigeria | Medium | Medium | Termii primary; Africa's Talking fallback (v1.1) |
| Fraud (account takeover, mule accounts) | Medium | High | Rate limits, velocity checks (basic v1), admin freeze, recon anomalies |

---

## 9. Timeline & Milestones

| Week | Milestone | Deliverable |
|---|---|---|
| 1 | Ledger core | `Post()` + property tests passing at 1,000 iterations |
| 2 | Outbox + Payments skeleton | Outbox poller; payment state machine; Paystack client |
| 3 | Top-up + inquiry worker + Notifications | Top-up E2E; timeout→inquiry→resolution verified |
| 4 | Recon + Triggers + P2P + Withdrawals | All v1 flows working; recon produces exceptions |
| 5 | Hardening, load test, runbook | 500 TPS load test passed; failover rehearsed |
| 6 | Internal beta | Team uses it for real ₦1,000 txns |
| 7–10 | Bug fixes, admin tooling, KYC integration | Admin UI; KYC provider wired |
| 11–14 | Public beta | Marketing; support process live |

---

## 10. Open Questions

1. **KYC provider:** Smile ID vs VerifyMe vs Dojah — decision needed by Week 3. (Blocks F-1 Tier 2.)
2. **Partner-bank settlement account:** Which bank, and what's the T+0/T+1 settlement schedule? (Affects recon timing.)
3. **Fee model:** v1 = zero fees? Or flat ₦10 per P2P? (Affects ledger chart of accounts.)
4. **Admin UI:** Build minimal internal (React) or use Retool/Metabase? (Affects Week 7–10.)
5. **Public beta marketing:** Organic vs paid? (Affects capacity assumptions.)

---

## 11. Appendix

- **System Design Document** v0.2 (Sections 0–4.3).
- **ADR log** (ADR-001 … ADR-00N).
- **API spec** (`api/openapi.yaml`).
- **Runbook** (failover, recon exceptions, incident response).