# Third-party vendors for the mobile app: SMS, email, liveness, crash reporting

Status: research input, not a decision. Prepared 2026-12-26.
Scope: vendor choices for the consumer NGN wallet app (Flutter client with a thin Kotlin/Swift module, Go backend, Paystack PSP, Smile ID behind `kyc.Provider` per ADR 0009, FCM for push).

Conventions (same as the other files in `docs/research/`):
- Every factual claim carries a source URL. All sources were accessed 2026-12-26 unless noted.
- **[UNVERIFIED]** marks claims from secondary sources (vendor blogs, press, competitors) that I could not confirm against a primary source.
- **[OPINION]** marks my judgement.
- Prices are copied from the vendor's own public page. Where no public price exists, I say so. I did not estimate any price.

---

## 1. Summary and recommendations

| Category | Recommendation [OPINION] | Runner-up / fallback | Avoid |
|---|---|---|---|
| SMS OTP + security alerts | **Termii** (Nigerian, DND/transactional route, Token API with SMS, voice and WhatsApp channels), called over plain REST from Go | **Africa's Talking** as a second route for failover, also via plain REST | **Twilio** for Nigerian SMS: the list price is $0.3868 per segment and Twilio itself warns OTPs "may occasionally fail or be blocked" by DND |
| Transaction alerts | **Push + in-app first, SMS only for security events** (new device, PIN/phone/email change, large debits) | SMS for every debit/credit if product insists (budget for it) | |
| SIM-swap signal | **No dependable source today.** Design so nothing depends on it (as `mobile-security.md` §1.4 already says). Ask Africa's Talking and Termii for Nigerian coverage; track TIRMS. | | |
| Transactional email | **Postmark** (transactional-only stream, $15/month for 10k), plain REST from Go | **Amazon SES in af-south-1** if cost dominates (needs the AWS SDK for SigV4, which is a new dependency) | Mixing marketing and transactional mail on one domain/stream |
| Liveness / re-verification on new device | **Smile ID v12 Flutter SDK (`usesmileid`)** with server-minted v3 tokens (no API key in the app). Biometric KYC at onboarding; **SmartSelfie Authentication** against the enrolled selfie on new-device activation | **Dojah** (verified pub.dev publisher, active Flutter SDK) as the comparison/fallback vendor | Unverified-publisher Flutter wrappers (Prembly community packages, Youverify 0.0.2) |
| Crash reporting | **Firebase Crashlytics** (free, `firebase_core` is already in the app for FCM, minimal data collected by default) with a strict no-custom-PII rule | **Sentry SaaS, EU region** if you want server-side scrubbing and backend correlation | **Self-hosted Sentry** (16 GB+ RAM, single-node Kafka; breaks the operational-simplicity constraint) |

The three things most likely to change these choices:
1. **The CBN BVN addendum (effective 1 May 2026) limits BVN database access to CBN-licensed institutions.** Confirm in writing how Smile ID (and any alternative) lawfully performs BVN checks for you, and whether you hold a licence that gives you access directly. See §4.4.
2. **Real per-route SMS prices.** Termii, Africa's Talking and Infobip do not publish Nigerian per-message rates. Get rate cards before committing.
3. **TIRMS go-live.** If the CBN/NCC TIRMS portal goes live with open access for wallet operators, it becomes the SIM-swap source of record.

---

## 2. SMS: OTP delivery and alerts

### 2.1 Regulatory background (Nigeria)

- **Sender IDs must be pre-registered per network, through an aggregator.** Twilio's Nigeria page: international alphanumeric sender IDs need operator pre-registration (about 3 weeks); domestic pre-registration is supported on MTN, Airtel, Glo and Etisalat (now T2) (2–3 weeks); "Submission with unregistered Sender IDs will be attempted on a best effort basis." Generic IDs ("InfoSMS, INFO, Verify and Notify") should be avoided. Numeric international sender IDs are not supported on MTN, Airtel and 9mobile. Two-way SMS is not supported. ([Twilio Nigeria SMS guidelines](https://www.twilio.com/en-us/guidelines/ng/sms))
- **DND.** The NCC requires operators to keep a Do-Not-Disturb registry for promotional/unsolicited SMS. Twilio warns that "non-promotional traffic, including notifications and One-Time Passwords (OTPs), may occasionally fail or be blocked." ([Twilio guidelines](https://www.twilio.com/en-us/guidelines/ng/sms))
- **Reaching DND numbers requires a sender ID registered on the transactional ("corporate") bind and whitelisted by the telcos.** Africa's Talking states it can deliver to DND numbers on all four major networks only when "the sender ID [is] registered on the transactional bind and approved for whitelisting by the telcos"; otherwise it goes on the promotional bind. ([Africa's Talking help: DND](https://help.africastalking.com/en/articles/2241664-does-africa-s-talking-support-sending-of-sms-to-dnd-numbers-in-nigeria)) Termii's docs say the `generic` route must not be used for OTP/transactional messages and the `dnd` route is the transactional route ([Termii Messaging API](https://developers.termii.com/messaging-api)).
- **Documents for a Nigerian sender ID** (Africa's Talking's list): certificate of incorporation, valid ID, contact-person form, signed letter of request; raising the sender ID is free ([Africa's Talking: sender ID in Nigeria](https://help.africastalking.com/en/articles/2257657-how-do-i-get-a-sender-id-in-nigeria)).
- **NCC international A2P aggregator / single-gateway regime.** Several vendors report that from 2025 the NCC routes international A2P traffic through licensed aggregators, but the official licensee list and enforcement date were not published as of their last update. **[UNVERIFIED]** ([BroadNet](https://www.broadnet.me/blog/nigeria-a2p-sms-ncc-international-gateway-2026); [esmsafrica](https://esmsafrica.io/sms-regulations/nigeria)). Practical consequence [OPINION]: a Nigerian-incorporated sender using a Nigerian aggregator (Termii, Africa's Talking) is the least exposed to this.
- **9mobile is now T2** (rebranded August 2025; ~2.4–3.2M subscribers; infrastructure-sharing deal with MTN) ([Nairametrics, 9 Aug 2025](https://nairametrics.com/2025/08/09/from-9mobile-to-t2-nigerias-4th-telecom-operator-rebrands-after-years-of-survival-battles); [Guardian NG](https://guardian.ng/technology/telecoms/new-name-new-vibe-as-9mobile-rebrands-to-t2/)). Small base, so a weak T2 route matters less than MTN.

### 2.2 Per-network reliability

No vendor publishes per-network delivery rates for Nigeria. What is public is incident history:
- Twilio logged SMS delivery delays to MTN Nigeria on 6 Oct, 14 Nov and 5 Dec 2026 (mirrors of Twilio status) ([servicealert.ai](https://servicealert.ai/incident/twilio/0814g5g4379p)); Vonage logged MTN Nigeria degradation on 6 Oct 2026 ([servicealert.ai](https://servicealert.ai/incident/vonage/ss29rtvvpzjq)); Infobip logged a Nigeria SMS/USSD incident on 11 Feb 2026 ([Infobip status](https://external-connectivity-status.infobip.com/incidents/jfgb4y9y91p0)). **[UNVERIFIED: third-party mirrors]**
- A security firm reports OTP delays of 5–10 minutes during congestion (month-end, holidays) and a pen-test finding where the client could choose the resend channel ([Simpa Labs](https://www.simpalabs.com/blog/otp-fallback-vulnerability-sms-delay-nigeria)). **[UNVERIFIED]**

Takeaway [OPINION]: MTN (the largest network) is where most incidents show up across all vendors, so it is a telco-side problem, not vendor-specific. The mitigation is (a) a second SMS route, (b) voice/WhatsApp fallback chosen **by the server**, (c) Android SMS Retriever autofill and (d) measuring delivery receipts per network yourself.

### 2.3 Vendor comparison

| | Termii | Africa's Talking | Twilio Verify | Infobip | Sendchamp |
|---|---|---|---|---|---|
| Nigerian presence | Nigerian company (TechCrunch calls it "Nigeria's Termii") ([TechCrunch, 12 Jun 2023](https://techcrunch.com/2023/06/12/nigerias-termii-to-launch-mobile-app-and-scale-customer-engagement-business-with-new-funding)); homepage footer says "Termii Inc." | Pan-African (Kenya HQ); Nigerian sender IDs raised directly. Nigerian office not confirmed **[UNVERIFIED]** | No Nigerian entity found | Global; Nigerian office not confirmed | Lagos office on its homepage; reportedly acquired by Whogohost (Sep 2023) **[UNVERIFIED: Tracxn/Crunchbase]** ([sendchamp.com](https://sendchamp.com/); [Tracxn](https://tracxn.com/d/companies/sendchamp/__NeUjtVG66Vaf8AGpXOCZm2hakJWVi9pg-rcFQypVS3k)) |
| DND / transactional route | Yes: `channel: "dnd"`; docs say DND is the transactional route ([Termii Messaging API](https://developers.termii.com/messaging-api)) | Yes, if sender ID is on the transactional bind and whitelisted ([help](https://help.africastalking.com/en/articles/2241664-does-africa-s-talking-support-sending-of-sms-to-dnd-numbers-in-nigeria)) | Not documented; DND may block OTPs ([guidelines](https://www.twilio.com/en-us/guidelines/ng/sms)) | Not found | `dnd` / `non_dnd` route values reported **[UNVERIFIED]** |
| OTP API (generate + verify) | Token API: `/api/sms/otp/send` (channels `dnd`, `generic`, `whatsapp`, `email`), `/api/sms/otp/send/voice`; voice OTPs "can not be verified using our Verify Token API" ([Send Token](https://developers.termii.com/send-token); [Voice](https://developer.termii.com/voice-call)) | SMS API; no managed OTP verify product found | Verify (managed, includes Fraud Guard SMS-pumping protection) ([pricing](https://www.twilio.com/en-us/verify/pricing)) | 2FA API: SMS, voice, email PINs + verify ([Infobip 2FA](https://www.infobip.com/docs/2fa-service/using-2fa-api)) | OTP API over SMS/voice/email/WhatsApp ([sendchamp.com](https://sendchamp.com/)) |
| WhatsApp / voice fallback | Both; `channel: "auto"` failover advertised ([termii.com](https://www.termii.com/)) | Voice yes; WhatsApp not checked | Both | Both (+ Viber) | Both |
| Go SDK | None official; REST + API key | Official Go SDK archived (last push May 2020, `AfricasTalkingLtd/africastalking-go`); REST | `twilio/twilio-go`, MIT, pushed 15 Dec 2026 | `infobip/infobip-api-go-client`, MIT, pushed 26 Oct 2026, 12 stars | None found |
| Public Nigeria price | **Not public.** "Rates vary by destination and channel. Talk to sales" ([termii.com/pricing](https://termii.com/pricing)). $50/month per WhatsApp Business Account. Third parties quote ~$0.0107/SMS **[UNVERIFIED]** | **Not public** on pages found | **$0.3868 per segment** (alphanumeric and international numbers; "contact sales" for discounts) ([Twilio NG pricing](https://www.twilio.com/en-us/sms/pricing/ng)) + Verify $0.05 per successful verification ([Verify pricing](https://www.twilio.com/en-us/verify/pricing)) | **Not public** (calculator / sales) ([Infobip pricing](https://www.infobip.com/products-pricing)) | Not public on primary page; third party says from ₦4.00 **[UNVERIFIED]** |
| Uptime / SLA | "99.9% uptime SLA" on homepage ([termii.com](https://www.termii.com/)); contract terms not seen | Public status page ([status.africastalking.com](https://status.africastalking.com)); SLA not seen | Public status page; SLA per contract | Public status page | Not found |
| Certifications / data | Homepage lists GSMA, SOC 2 Type II, ISO 27001, NCC, NDPC ([termii.com](https://www.termii.com/)) | Not checked | — | — | — |
| SIM-swap signal | "Fraud Guard" ($0.0015/signal) scores OTP abuse (SMS pumping, flooding); **no SIM-swap mention** ([Fraud Guard](https://termii.com/products/fraud-guard)) | **SIM Swap Insights API** exists, docs show +234 examples; which Nigerian networks feed it is **unconfirmed** (docs page returned 403) ([AT SIM swap docs](https://developers.africastalking.com/docs/insights/simswap)) | Twilio Lookup SIM swap: Nigeria coverage not checked | Not found | No |

Recommendation detail [OPINION]:
- **Primary: Termii.** Nigerian company, NGN-denominated customer base, explicit DND transactional route, managed OTP with voice and WhatsApp in the same API, NCC/NDPC listed. Use **your own OTP generation and verification in Go** (HMAC-hashed code, attempt counter, expiry in Postgres) and use Termii only as a transport. That keeps verification logic testable, lets you swap providers without changing semantics, and avoids the "voice OTPs can't be verified with Verify Token" split.
- **Secondary: Africa's Talking** behind the same Go interface (`notifications.SMSSender`), for failover when Termii delivery receipts show MTN trouble. Register the same sender ID on its transactional bind.
- **Twilio** only makes sense if you ever need non-Nigerian numbers; at the published $0.3868/segment it is a poor fit for domestic OTP volume.
- **WhatsApp OTP**: Meta applies a higher "authentication-international" rate for Nigeria (since 1 Feb 2025) only when the business is based in a different country from the user and exceeds 750K such messages in 30 days ([Meta docs](https://developers.facebook.com/docs/whatsapp/pricing/authentication-international-rates)). A Nigerian-registered WhatsApp Business Account avoids it.
- **Server picks the fallback channel**, never the client (Simpa Labs finding above).

### 2.4 SIM-swap detection as of December 2026

- **TIRMS (CBN–NCC).** MoU signed April 2026; lets authorised institutions check whether a number was recently swapped, recycled or reassigned. Reporting conflicts on whether it is live: some outlets say "launched", the most recent reports say it missed its October 2026 go-live. No December 2026 confirmation found. ([NCC consumer article](https://consumer.ncc.gov.ng/articles/121-tirms-explained-safeguarding-your-telecom-identity-in-the-digital-age); [bne IntelliNews](https://www.intellinews.com/nigeria-launches-identity-risk-management-system-to-curb-sim-swap-fraud-in-banking-system-439048/); [Ecofin](https://www.ecofinagency.com/news-digital/2204-54895-nigeria-links-banks-to-telecom-grid-to-catch-fraud-before-it-clears)) **Status: unconfirmed.** Also unconfirmed: whether a non-bank wallet operator will get access.
- An earlier NCC–CBN–NIBSS SIM-swap notification arrangement reportedly exists with low uptake **[UNVERIFIED]** (same IntelliNews coverage).
- **Telco APIs.** MTN SIM-swap APIs via Chenosis/Open Gateway are confirmed only in South Africa; MTN Nigeria has said it wants banks to pay for checks ([Techpoint](https://techpoint.africa/insight/sim-swap-fraud-mtn-wants-payments/); [TechAfrica News, 12 Nov 2026](https://techafricanews.com/2026/11/12/camara-network-apis-telco-sms-revenue/)). No Airtel Nigeria product found.
- **Aggregators.** Africa's Talking has a SIM Swap API that accepts Nigerian numbers; network coverage unconfirmed. Termii, Infobip, Sendchamp: nothing found.

Conclusion [OPINION]: treat SIM-swap as an optional risk signal behind a `SimSwapChecker` interface that returns `unknown` by default. Ask Africa's Talking for written confirmation of which Nigerian MNOs feed its API and at what price; pilot it on high-risk events only (new-device activation, phone-number change).

---

## 3. Transactional email (verification, statements)

### 3.1 Mailbox-provider requirements

- **Gmail, all senders (since 1 Feb 2024):** SPF or DKIM; valid forward and reverse DNS (PTR); TLS; spam rate below 0.3%. **Bulk senders (>5,000/day to Gmail):** SPF **and** DKIM **and** DMARC (p=none allowed); From: domain aligned with SPF or DKIM; one-click unsubscribe for marketing/subscribed mail; aim below 0.10% spam. DKIM ≥1024 bits, 2048 recommended. ([Google Workspace Admin Help](https://support.google.com/a/answer/81126))
- **Yahoo:** the same shape: all senders SPF or DKIM and <0.3% spam; bulk senders SPF + DKIM + DMARC (≥p=none, must pass, relaxed alignment OK), RFC 8058 one-click unsubscribe for marketing, honour within 2 days. ([Yahoo Sender Hub](https://senders.yahooinc.com/best-practices/))

What to do regardless of vendor [OPINION]: send from a dedicated subdomain (e.g. `notify.<domain>`), publish SPF + 2048-bit DKIM + DMARC starting at `p=none` with `rua` reporting, move to `p=quarantine`/`reject` once reports are clean, and keep marketing mail on a different subdomain and stream. Transactional mail is not required to carry one-click unsubscribe, but statement mail that users can opt out of should.

**Statements contain financial data.** Do not attach full statements to email by default [OPINION]; send "your statement is ready" with a deep link into the authenticated app, or a password-protected PDF if a file is required. This keeps NDPA-sensitive data out of mailbox providers' storage.

### 3.2 Comparison

| | Postmark | Amazon SES | Resend | Mailgun |
|---|---|---|---|---|
| Entry price | Basic $15/mo for 10,000; $1.80/1k overage; Pro $16.50 ($1.30/1k) ([pricing](https://postmarkapp.com/pricing)) | $0.10 per 1,000; attachments $0.12/GB; dedicated IP $24.95/mo ([pricing](https://aws.amazon.com/ses/pricing/)) | Free 3,000/mo (100/day); Pro $20/mo for 50,000, $0.90/1k ([pricing](https://resend.com/pricing)) | Basic $15/mo for 10,000, from $1.80/1k; Foundation $35/mo for 50,000 ([pricing](https://www.mailgun.com/pricing/)) |
| Transactional/marketing separation | Separate message streams on separate infrastructure | Configuration sets; you build it | Not checked | Not checked |
| Log/content retention | 45 days default (Pro: up to 365) | You store what you want | 30 days | 1–30 days by plan |
| Region | Not stated on pricing page | **af-south-1 (Cape Town) supported for the API**; SMTP endpoints not available there ([SES endpoints](https://docs.aws.amazon.com/general/latest/gr/ses.html)) | Multi-region sending; regions not listed | US or EU |
| New account limits | Not checked | Sandbox: 200/day, 1/s until production access ([SES quotas](https://docs.aws.amazon.com/general/latest/gr/ses.html)) | 100/day on free | — |
| Go integration | Plain REST (no official Go SDK; community `mrz1836/postmark`, MIT, active) | `aws/aws-sdk-go-v2` (Apache-2.0) for SigV4, or hand-rolled SigV4 | `resend/resend-go` (MIT, active) or plain REST | `mailgun/mailgun-go` (BSD-3, active) or plain REST |
| Ops burden for 3 engineers [OPINION] | Lowest: reputation, bounces, DKIM managed | Highest: warm-up, bounce/complaint handling via SNS, suppression lists are yours | Low | Low–medium |

**Recommendation [OPINION]: Postmark**, called with `net/http` (no new Go dependency). Volume for verification + monthly statement notices is small; paying ~$15–$30/month for managed deliverability is cheaper than an engineer's time. Switch to **SES af-south-1** only if volume grows large or in-Africa processing becomes a requirement; accept the AWS SDK dependency (ADR needed) at that point.

---

## 4. Liveness and selfie re-verification on new-device enrollment

### 4.1 Why this matters
The CBN device-binding rule (effective 1 July 2026, see `mobile-security.md` §1) requires re-activation and re-authentication on a device change. A selfie matched to the identity on file is the strongest factor available and is not defeated by SIM swap.

### 4.2 Smile ID options (the provider already chosen in ADR 0009)

| Item | Finding |
|---|---|
| Flutter SDK, current | **`usesmileid` 12.4.1**, verified publisher `smileidentity.com`, MIT, published ~1 Dec 2026; repo `github.com/smileidentity/flutter`. Supports `smartSelfieEnrollment`, `smartSelfieAuthentication`, `biometricKyc`, `enhancedKyc`, `documentVerification`, `enhancedDocumentVerification`, `bvn`. Android minSdk 24, iOS 15.0, Flutter 3.44 / Dart 3.12. ([pub.dev/usesmileid](https://pub.dev/packages/usesmileid)) |
| Flutter SDK, previous line | `smile_id` 11.2.15 (published 27 Nov 2026, MIT, iOS 13+). Still maintained, but v12 is the new line. ([pub.dev/smile_id](https://pub.dev/packages/smile_id)) Pick v12 for a new app. |
| Native SDKs | iOS (`smileidentity/ios`, MIT, pushed 21 Dec 2026; also `ios-spm`) and Android (Maven Central; sample apps resolve from public registries). The GitHub `smileidentity/android` repo did not resolve publicly; the v12 sample apps repo covers Android, iOS, Flutter and Expo ([usesmileid-sample-apps](https://github.com/smileidentity/usesmileid-sample-apps)). |
| No secrets in the app | v12 "token sessions": the app is given a v3 token minted by your server; "no API key in the app" (sample-apps README). This fits `mobile-security.md` (no server credentials in the binary). |
| Biometric KYC | Selfie + liveness captured on device; ID number (BVN or NIN) sent; Smile ID compares the selfie to the photo returned by the ID authority. Smile ID says NIMC returns a photo it can compare to the user's selfie (vendor statement). Use at onboarding: it also creates the reference selfie for later authentication. |
| Enhanced KYC | Data lookup only (no selfie). What `SmileIDClient` in ADR 0009 does today. |
| SmartSelfie Authentication | Compares a fresh live selfie against the selfie on file for the same `user_id`. Requires a prior job that captured a reference selfie (Biometric KYC, Document Verification, SmartSelfie Compare or Enrollment). ([Smile ID docs](https://docs.smileidentity.com/products/for-individuals-kyc/biometric-authentication)) **Use this for new-device re-activation**: no BVN/NIN round trip, so it avoids NIBSS/NIMC availability problems and BVN access questions at activation time. |
| Go server SDK | `github.com/smileidentity/smileid-sdk-go/v13`: official, MIT, stdlib-only, Go 1.21+, context-first API, https-only URLs, retries only for idempotent operations. Created July 2026, v13.7.0 on 18 Dec 2026, 1 star. ([repo README](https://github.com/smileidentity/smileid-sdk-go)) |
| Pricing | **Not public** on pages found. Ask for per-job prices for Biometric KYC vs SmartSelfie Authentication. |
| Domain | `usesmileid.com` now 301-redirects to `smile.id` (observed 26 Dec 2026). Update allow-lists / certificate pinning plans accordingly. |

### 4.3 Alternatives

| Vendor | Flutter SDK | Notes |
|---|---|---|
| **Dojah** | `dojah_kyc_sdk_flutter` 0.1.22, verified publisher `dojah.io`, MIT, published 3 Dec 2026, ~1.6k downloads/30d ([pub.dev](https://pub.dev/packages/dojah_kyc_sdk_flutter)) | Widget-based hosted flow (requires widget ID). API supports BVN-to-selfie match and virtual NIN; docs say confidence < 80 should be treated as false ([Dojah docs](https://docs.dojah.io/overview/identity-hub/ekyc)). Best-maintained alternative found. Also offers messaging/OTP. |
| **Youverify** | `youverify_liveness_sdk` 0.0.2 (9 Mar 2026), no verified publisher, ~41 downloads/30d ([pub.dev](https://pub.dev/packages/youverify_liveness_sdk)) | Liveness only; ID checks via separate APIs. iOS needs a Podfile fix for MediaPipe linker conflicts. Too immature for a payments app [OPINION]. |
| **Prembly (IdentityPass)** | `prembly_identity_kyc` 0.1.5 (1 Dec 2026), `flutter_identity_kyc` 0.3.9: **no verified publisher** on either ([pub.dev search](https://pub.dev/packages/prembly_identity_kyc)) | Cannot confirm the packages are first-party. If chosen, integrate through the vendor's WebView/web flow, not an unverified plugin. |
| **VerifyMe** | No Flutter package found | Not assessed further. |

### 4.4 Regulatory constraints (CBN / NIBSS / NIMC)

- **CBN BVN framework addendum, circular PSP/DIR/PUB/CIR/001/002 (12 Mar 2026, effective 1 May 2026):** applies to DMBs, PSPs, MMOs and OFIs; adds a temporary BVN fraud watch-list (max 24 h, customer must be contacted); **confines BVN database access to CBN-licensed institutions** (CBN may approve exceptions); limits BVN phone-number changes to one per lifetime; age floor 18. ([Nairametrics, 13 Mar 2026](https://nairametrics.com/2026/03/13/cbn-tightens-bvn-rules-introduces-fraud-watchlist-for-banking-customers/); [RegCompass](https://www.regcompass.com/cbn-amends-the-regulatory-framework-for-bank-verification-number-bvn-operations/)) **[Secondary: circular PDF not retrieved.]** Action: get Smile ID's written position on how it accesses BVN for a partner after 1 May 2026 and whether your licence status matters.
- **NIBSS iGree consent:** new BVN integrations are directed to the iGree consent module; the holder approves access with an OTP sent to the BVN-linked phone/email ([QoreID docs](https://docs.qoreid.com/page/introducing-igree-the-new-bvn-consent-management-system); [Flutterwave blog](https://flutterwave.com/us/blog/the-new-bvn-consent-management-platform-flutterwave-and-you)). **[Secondary]** Confirm whether Smile ID's Nigerian BVN products trigger iGree consent; that affects onboarding UX (an extra OTP the app doesn't control).
- **NIMC:** NINAuth (May 2025) is the designated platform for NIN verification, through licensed partners only; vNIN tokens are single-use and expire after 72 h ([Nairametrics, 30 Jul 2025](https://nairametrics.com/2025/07/30/direct-all-nin-sim-issues-to-telecom-operators-nimc-tells-nigerians-as-it-completes-migration-to-ninauth); [Youverify on vNIN](https://youverify.co/blog/nimc-launches-virtual-nin-vnin)). **[Secondary]** NIMC verification outages have occurred ([BusinessDay](https://businessday.ng/news/article/nimc-resumes-nationwide-nin-verification-services/)). This is another reason to use SmartSelfie Authentication, not a fresh NIN lookup, at device change.
- No rule found that **requires** a selfie liveness check at device change specifically; the CBN device-binding circular requires "re-authentication" **[secondary]**. A selfie is our design choice (see `mobile-security.md` §1.3).

---

## 5. Crash reporting with strict no-PII rules (Flutter)

| | Firebase Crashlytics | Sentry SaaS | Sentry self-hosted |
|---|---|---|---|
| Flutter package | `firebase_crashlytics` 6.2.0, verified `firebase.google.com`, BSD-3, 160/160 pub points, published 14 Dec 2026 | `sentry_flutter` 10.10.0, verified `sentry.io`, MIT, 140/160, published 23 Dec 2026 | Same client |
| Added weight | Small: `firebase_core` already present for FCM | `sentry_flutter` + Sentry Cocoa + Sentry Android native SDKs (separate stack from Firebase) | Same client; plus a server |
| Default data | Crash IDs (crash UUID, Crashlytics installation UUID, Firebase installation ID, session ID), device model, OS, root/jailbreak flag, RAM/disk, stack traces, exception messages ([Firebase privacy](https://firebase.google.com/support/privacy)) | `sendDefaultPii` **false by default**; `attachScreenshot` false; `attachViewHierarchy` false; request bodies never sent ([options](https://docs.sentry.io/platforms/dart/guides/flutter/configuration/options/)) | Same |
| Scrubbing | **Client only.** What you put in custom keys/logs/user ID goes up as-is. No server-side scrubbing. | `beforeSend`, `beforeBreadcrumb`, plus server-side scrubbing rules and an optional local Relay ([sensitive data](https://docs.sentry.io/platforms/dart/guides/flutter/data-management/sensitive-data/)) | Same, fully under your control |
| Session replay | n/a | Masks all text and images by default, "best effort"; `CustomPaint` widgets may leak ([replay privacy](https://docs.sentry.io/platforms/dart/guides/flutter/session-replay/privacy/)) | Same |
| Data location | Global service: "could process data at any of the Google Cloud Platform locations"; no location choice found ([Firebase privacy](https://firebase.google.com/support/privacy)) | US (Iowa) or **EU (Frankfurt)** for events; accounts, org settings, DSNs, audit logs always in US ([data storage](https://docs.sentry.io/organization/data-storage-location/)) | Wherever you host |
| Retention | 90 days for stack traces/identifiers | 30–90 days by plan | Yours |
| Price | No charge for Crashlytics (not re-checked) | Developer free (1 user, 5k errors); Team $29/mo ($26 annual), 50k errors ([pricing](https://sentry.io/pricing/)) | Infra cost; ≥4 cores, 16 GB RAM + 16 GB swap (32 GB recommended), single-node Kafka, "no guarantees or dedicated support"; FSL licence ([self-hosted docs](https://develop.sentry.dev/self-hosted/)) |

**Recommendation [OPINION]: Crashlytics for v1.** It adds almost nothing on top of the Firebase footprint FCM already requires, its default payload carries no user content, and the team has one less vendor. Rules:
1. Never call `setUserIdentifier` with anything other than an opaque, rotating ID (not `user_id`, never phone/email). Prefer not setting it.
2. Ban `Crashlytics.log` / custom keys with free text in code review; allow only an enum of event names and numeric codes. Add a lint/grep in CI similar to AGENTS.md §11's PII grep.
3. Strip exception messages that may echo server responses (e.g. wrap API errors into typed errors before they can reach `recordError`).
4. Opt-in collection (`setCrashlyticsCollectionEnabled(false)` until consent) if the NDPA DPIA concludes consent is the lawful basis.

**Choose Sentry SaaS (EU) instead if** you want defence in depth through server-side scrubbing, release health, or to correlate mobile errors with the Go backend in one tool. Keep replay off on all money and KYC screens (or entirely), keep `sendDefaultPii=false`, and implement `beforeSend`. **Do not self-host Sentry**: the resource and Kafka requirements contradict AGENTS.md §1's operational-simplicity constraint.

---

## 6. Data residency and NDPA

- NDPA 2023 §§41–43 and the GAID 2025 (Schedule 5) allow cross-border transfers on an adequacy decision, an NDPC-approved transfer instrument, or other lawful bases. No binding statutory localisation rule for fintech data was found; the old adequacy whitelist no longer has effect; commentators say cross-border transfer is treated as high-risk and needs a DPIA filed with the NDPC ([Legal500](https://www.legal500.com/developments/thought-leadership/cross-border-data-transfers-an-overview-of-legal-requirements-and-compliance-mechanisms-in-nigeria/); [DLA Piper, Jun 2025](https://privacymatters.dlapiper.com/2025/06/nigeria-ndpc-issues-gaid-key-compliance-insights/); [Mondaq](https://www.mondaq.com/nigeria/fin-tech/1722826/how-nigerias-data-localization-regime-shapes-fintechs-handling-of-financial-identity-and-transaction-data)). **[Secondary: law-firm commentary; get legal review.]** The NDPC fined MultiChoice ₦766m in 2024 partly for unlawful cross-border transfers (same sources).
- Every vendor here except Termii/Africa's Talking processes data outside Nigeria (Postmark/Resend/Mailgun: US/EU; SES can be Cape Town; Crashlytics: global; Sentry: US/EU; Smile ID: not checked). Phone numbers in SMS and selfies/biometrics in KYC are the sensitive flows. List each vendor in the DPIA with its transfer basis and DPA.

---

## 7. AGENTS.md §8 (dependency policy) assessment for Go-side libraries

§8 requires, for any new Go dependency: an ADR, an OK licence (Apache/MIT/BSD), commits in the last 12 months, no known CVEs via `govulncheck`, and human approval. **I did not run `govulncheck`** on these modules; that is a step for the ADR author.

| Candidate | Licence | Maintenance (GitHub `pushed_at`) | Notes | Verdict [OPINION] |
|---|---|---|---|---|
| Plain `net/http` to Termii, Africa's Talking, Postmark, Resend, Mailgun | stdlib | — | Simple JSON REST with API-key headers; fits AGENTS.md §4 (ctx, timeouts, retries with jitter) | **Preferred: no ADR needed** |
| `github.com/smileidentity/smileid-sdk-go/v13` | MIT | 25 Dec 2026; frequent releases | Official, stdlib-only (no transitive deps), context-first. But: created Jul 2026, 1 star, major version 13 implies churn. The existing `SmileIDClient` adapter already does HMAC-signed calls directly. | Acceptable with an ADR if moving to Smile ID V3/token sessions; otherwise keep the hand-written adapter |
| `github.com/twilio/twilio-go` | MIT | 15 Dec 2026 | Large generated client | Not needed (Twilio not recommended) |
| `github.com/infobip/infobip-api-go-client` | MIT | 26 Oct 2026 | Generated client, 12 stars | Not needed; use REST if Infobip is ever chosen |
| `github.com/AfricasTalkingLtd/africastalking-go` | MIT | **Archived**, last push May 2020 | Fails the 12-month maintenance check | **Do not use**; plain REST |
| `github.com/aws/aws-sdk-go-v2` (SES) | Apache-2.0 | 23 Dec 2026 | Needed for SigV4 unless hand-rolled; heavy module tree | Only if SES is chosen; ADR required |
| `github.com/resend/resend-go` | MIT | 23 Dec 2026 | Small | Unnecessary; REST is trivial |
| `github.com/mailgun/mailgun-go` | BSD-3-Clause | 25 Dec 2026 | — | Unnecessary; REST |
| `github.com/mrz1836/postmark` (community) | MIT | 26 Dec 2026 | Not official | Unnecessary; REST |
| `github.com/getsentry/sentry-go` | MIT | 23 Dec 2026 | Only if Sentry is also used on the backend; ADR 0012 already covers observability via OTel | Out of scope for this choice |

Flutter-side packages are not covered by §8 (which is Go-specific), but the same tests are sensible: verified publisher, OSI licence, recent release. `usesmileid`, `dojah_kyc_sdk_flutter`, `firebase_crashlytics`, `sentry_flutter` pass; `youverify_liveness_sdk` and the Prembly packages do not have verified publishers.

---

## 8. Risks

1. **Unpublished SMS pricing.** The recommendation rests on route quality and local presence, not price. A rate card could reorder Termii vs Africa's Talking.
2. **SMS OTP is a weak factor** (NIST "restricted", SIM-swap). Already mitigated by design in `mobile-security.md`; vendor choice cannot fix it.
3. **BVN access after 1 May 2026.** If Smile ID's BVN product depends on access the CBN has now restricted, Biometric KYC against BVN could fail or change; NIN-based Biometric KYC and SmartSelfie Authentication are less exposed.
4. **iGree consent OTP** may add an out-of-app step to onboarding.
5. **Smile ID SDK churn** (v10 → v11 → v12 within ~18 months; Go SDK at v13). Pin versions; budget an upgrade per year.
6. **Crashlytics has no server-side scrubbing.** A single careless `log()` sends PII to Google. Mitigated only by review and CI grep.
7. **T2 (ex-9mobile) stability** is uncertain; small user share.
8. **Third-party mirrors** were used for some incident history; treat reliability claims as indicative.

## 9. Open decisions (for the team)

1. SMS alerts for every transaction, or push/in-app first with SMS only for security events? (Cost vs user expectation; `mobile-ux.md` Q13.)
2. Accept Termii as primary after seeing its rate card and contract SLA? Who requests sender-ID registration (needs CAC docs), and on which networks?
3. Do we run our own OTP generation/verification (recommended) or use the vendor's Token/Verify API?
4. Pilot Africa's Talking SIM Swap API for Nigeria once coverage is confirmed in writing? Budget?
5. Postmark vs SES: is in-Africa email processing a requirement from the DPIA?
6. Statements: link-to-app only, or password-protected PDF attachment?
7. Smile ID: move to V3 API + token sessions + official Go SDK (ADR), or keep the hand-written adapter and only add the mobile SDK?
8. Smile ID's written position on BVN access post-May 2026 and iGree; per-job pricing for Biometric KYC and SmartSelfie Authentication.
9. Crashlytics vs Sentry EU: is server-side scrubbing worth a second vendor?
10. DPIA: list every vendor, data category, region and transfer basis before launch.
