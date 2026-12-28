# Mobile app UX research: NGN wallet and P2P payments (Nigeria)

Status: research input, not a decision record. Compiled 2026-12-26.
Scope: ergonomics, interaction design, content and accessibility for the consumer
mobile app over this repo's API. App security (key storage, attestation, pinning)
is covered only where it changes the user experience (login frequency, unlock).

**How to read citations.** Every external claim has a URL and a date. "pub." is the
source's own publication date where known; "acc." means the page was accessed on
2026-12-26 and has no clear date. Items marked **[unverified]** came from a
secondary source or from search snippets I could not check against the primary
document. Items marked **[opinion]** are my recommendation, not a sourced fact.

---

## 0. Executive summary

The Nigerian market is Android-first, price-sensitive on data and devices, and
scarred by two specific money anxieties: **transfers that hang ("pending",
"debited but not received")** and **fake receipts / fake alerts**. Review data on
the five biggest local apps shows "money and transfers going wrong" and "getting
into the app" are the top two complaint groups for almost all of them
([DataWithMowa analysis of 159,428 Play reviews, Nov 2025 – Oct 2026](https://github.com/DataWithMowa/Nigerian-Fintech-Customer-Experience-Analysis), acc.; note the author reports tag accuracy of only ~61%).
Our backend's honest `AWAITING_CONFIRMATION` / `PENDING` states are an asset here,
but only if the app turns them into calm, specific, trackable status instead of a
spinner.

### Must (v1, small team)

1. **Android-first, low-end budget.** Design and test on a 2–3 GB RAM Android
   device (Tecno/Infinix/itel class). Targets: cold start well under Android
   vitals' 5 s "excessive" line (aim < 2 s on the reference device), download size
   as small as practical (aim < 25 MB) [opinion on the exact numbers].
2. **Server-resolved recipient name on every send** (P2P handle → display/legal
   name; bank account → account name from name enquiry) shown on the review
   screen before the PIN. Never let the client supply `account_name`.
3. **A single review screen + transaction PIN** (4–6 digits) for every debit, with
   biometric as an optional shortcut. Full password only at login on a new device.
4. **Three-outcome result screen: Success / Failed / "Processing – we're
   confirming".** The processing state shows the money as *held, not lost*, gives
   a reference, a plain-language expectation, live updates, and **blocks
   re-sending the same payment** while unresolved.
5. **Shareable receipt** (image + PDF) with a public reference and a
   **receipt-verification path** (QR or reference lookup) to fight fake receipts.
   Pending payments get a "Processing" receipt that is visibly not a success
   receipt.
6. **Transaction list with status chips** (Successful / Processing / Failed /
   Reversed), cursor pagination, filter by type and status, and a monthly
   statement download.
7. **No optimistic UI for debits.** Balances and debit outcomes come from the
   server; optimistic UI only for non-money actions.
8. **Naira formatting:** `₦12,500.00` in lists and receipts, `₦12,500` allowed in
   large display when kobo are zero; custom numeric keypad; amounts in kobo
   (`int64`) end to end.
9. **Accessibility baseline:** 48 dp targets (Material), text in `sp` tested at
   200% font scale, WCAG 2.2 AA contrast, screen-reader labels for amounts,
   status never conveyed by colour alone.
10. **Help in a consistent place on every screen**, with "Report a problem with
    this transaction" on every transaction detail, prefilled with the reference.
11. **Times in WAT** (`Africa/Lagos`, UTC+1, no DST), with the date always shown
    on receipts.

### Should (v1 if time allows, else v1.1)

- Push notifications for every credit/debit and every state change of a pending
  payment; in-app notification inbox as the fallback.
- Duplicate-payment warning (same recipient + same amount within N minutes).
- Hide-balance toggle on home (local competitors ship it).
- Nigerian Pidgin as the second language; Hausa next (largest non-English
  language in the north) [opinion on order].
- Recent/favourite recipients on the send screen.
- Daily-limit meter ("₦38,000 of ₦50,000 left today") and tier-upgrade nudges at
  the moment a limit blocks the user.

### Could (later)

- Yoruba and Igbo localisation; voice/IVR help.
- Request money / payment links; scheduled transfers.
- Rich statement search (by counterparty, amount range).
- Home-screen widget, app shortcuts ("Send money", "Show account").

---

## 1. Context: the Nigerian device and network reality

| Fact | Value | Source |
|---|---|---|
| Android share of mobile OS | 82.67% Android / 17.16% iOS (Jun 2026 snapshot) | [StatCounter Nigeria mobile OS](https://gs.statcounter.com/os-market-share/mobile/nigeria), acc. |
| Android share among smartphone users (survey) | ~88% Android / 12% iOS; smartphone ownership 75% in 2025 (up from 64% in 2023); 13,251 respondents, 12 cities | [KPMG x Orange "Nigeria Smartphone Study"](https://assets.kpmg.com/content/dam/kpmgsites/ng/pdf/2026/09/Nigeria%20Smartphone%20Study%20-%20Orange%20Group%20and%20KPMG.pdf.coredownload.inline.pdf), pub. Sep 2026; figures via [Technext](https://technext24.com/news/9-in-10-nigerians-use-android-smartphones/) and [ThisDay](https://www.thisdaylive.com/2026/09/27/kpmg-report-nigeria-rapidly-becoming-a-mobile-first-economy/), pub. 2026-09-27 **[unverified against PDF]** |
| Brand mix | Tecno 25%, Infinix 24%, Samsung 12%, itel 10%, Xiaomi 8% | Same KPMG study via [Technext](https://technext24.com/news/kpmg-orange-launch-nigeria-smartphone-study/) **[unverified]**; one outlet reports Tecno 30% |
| Android share of mobile *traffic* | ~74% (Cloudflare, 2025) | [Technext](https://technext24.com/2025/12/17/android-drive-74-nigeria-internet-2025-2/), pub. 2025-12-17 |
| Data price | NCC approved up to 50% tariff rise (Jan 2025). 1 GB floor ₦287.50 → ₦431.25; market averages reported ₦475–₦637.5/GB | [Nairametrics](https://nairametrics.com/2025/01/14/tariff-increase-cost-of-data-in-nigeria-ghana-south-africa-and-kenya-compared/), pub. 2025-01-14; [TechCabal](https://techcabal.com/2025/09/01/nigeria-data-spend-721bn-monthly/), pub. 2025-09-01. Sources disagree; treat as a range. |
| 4G population coverage | 84.60% (Dec 2024) | [NCC 2024 Year-End Performance Report](https://ncc.gov.ng/sites/default/files/2025-11/2024-Year-End-Performance-Report.pdf), pub. Nov 2025 |
| Broadband penetration | 50.58% (Nov 2025) | [Nairametrics](https://nairametrics.com/2025/12/25/broadband-penetration-crosses-50-in-november-as-nigeria-misses-target/), pub. 2025-12-25 |
| Phone ownership / digital finance use | 93% mobile phone use; ~45% used digital financial services in past 12 months (2023) | [EFInA A2F 2023](https://a2f.ng/wp-content/uploads/2024/07/A2F-2023-SURVEY-REPORT-1.pdf), pub. Jul 2024 (figures via press coverage **[unverified against PDF]**) |
| Affordability | Affordability is the main barrier to smartphone adoption in Africa; urban/rural smartphone gap in Nigeria (73% vs 39%) | [GSMA Smartphone Adoption report](https://www.gsma.com/about-us/regions/africa/wp-content/uploads/2025/11/GSMA-SmartPhone_Adoption_Report_sm.pdf), pub. Nov 2025 (urban/rural figure **[unverified]**) |

**Not found:** a reliable public source for the RAM/storage distribution of
Nigerian phones in 2025–26. The KPMG PDF may contain it (I could not extract the
21 MB PDF in this environment). Recommendation: buy two reference devices (a
current itel/Tecno Spark-class 3–4 GB phone and an older 2 GB Android Go phone)
and treat them as the performance gate. **[opinion]**

**Implications:** Android is the primary platform (iOS still matters for a
higher-income segment that may hold larger balances). Data is expensive, so every
megabyte of download and every background poll costs users money. 4G coverage is
broad but quality varies, so design for slow and flaky connections rather than
absent ones.

---

## 2. Low-end Android performance budget

**What leaders and platforms say**

- Android vitals treats cold start ≥ 5 s, warm ≥ 2 s and hot ≥ 1.5 s as
  "excessive"; Google's own development target is ≤ 500 ms cold
  ([Android Developers: App startup time](https://developer.android.com/topic/performance/launch-time), acc.).
  Breaching vitals "bad behaviour" thresholds can reduce Play visibility
  ([Play Console help](https://support.google.com/googleplay/android-developer/answer/9844486), acc.).
- Google Play's analysis: each +6 MB of APK size cut install conversion by ~1%;
  in emerging markets, −10 MB correlated with ~+2.5% conversion, and ~70% of
  people in emerging markets consider app size before downloading
  ([Google Play: "Shrinking APKs, growing installs"](https://medium.com/googleplaydev/shrinking-apks-growing-installs-5d3fcba23ce2), pub. 2017). Old, internal, correlational.
- Android (Go edition) guidance: use `ActivityManager.isLowRamDevice()` /
  `getMemoryClass()` to scale memory use (e.g. lower-res images), ship as an
  Android App Bundle
  ([Best practices for Android Go](https://developer.android.com/guide/topics/androidgo/best-practices), acc.;
  [Device capacity](https://developer.android.com/docs/quality-guidelines/build-for-billions/device-capacity), acc.).

**Recommendation [opinion, numbers are team targets]**

| Budget | Target on reference low-end device |
|---|---|
| Download size (AAB-delivered) | < 25 MB |
| Cold start to usable PIN/biometric unlock | < 2 s (hard ceiling 5 s) |
| Home screen data loaded after unlock | < 1 s on 4G, skeleton shown immediately |
| Java/Kotlin heap at steady state | Stay well within `getMemoryClass()`; no large bitmaps; vector icons |
| Network per home load | < 20 KB JSON; no auto-playing media; no remote fonts |
| Frame rate | No jank on list scroll at 60 Hz |

- No marketing carousels, Lottie-heavy animations or remote images on the
  critical path. Bundle one font family (or use the system font).
- Cache the last-known balance and recent transactions **for display only**,
  labelled with "Updated 2 min ago" when stale (see §11).
- Measure TTID/TTFD in CI with Macrobenchmark on a real low-end device. **[opinion]**

---

## 3. Onboarding and KYC funnel

**Context in this codebase.** Tier 0 has a daily limit of 0, so an unverified
user cannot send, top up or withdraw; one document (BVN *or* NIN) → Tier 1
(₦50k/day); BVN + NIN → Tier 2 (₦500k/day); Tier 3 (₦5M/day) is admin-granted
(`docs/API.md`, ADR 0009).

**Regulatory context (verify before launch).**
- CBN's 2023 circular made BVN and/or NIN mandatory for all Tier-1 accounts and
  wallets; unlinked funded wallets were placed on "Post No Debit or Credit" from
  1 March 2024 ([BusinessDay summary](https://businessday.ng/technology/article/what-to-know-about-bvn-nin-deadline), acc.) **[unverified against CBN circular]**.
- Widely reported CBN tier limits are Tier 1 ₦50k per transaction / ₦300k max
  balance; Tier 2 ₦200k / ₦500k balance; Tier 3 ₦5M / no balance cap
  ([Youverify](https://youverify.co/en/blogs/3-tiered-know-your-client-kyc-requirements), acc.) **[unverified; sources conflict]**.
  **Our Tier 2 = ₦500k/day differs from the commonly cited ₦200k figure, and we
  have no balance caps.** This is an open decision (§19).

**What leaders do.** Nigerian leaders (OPay, PalmPay, Kuda, Moniepoint) onboard
with phone number + OTP first and gate higher limits behind BVN/NIN, a pattern
visible in their help centres and app listings (e.g.
[Kuda App Store listing](https://apps.apple.com/ng/app/kuda-money-app-for-africans/id1467373738), acc.).
NN/g's progressive-disclosure guidance: show only what's needed now, defer the
rest ([NN/g: Progressive Disclosure](https://www.nngroup.com/articles/progressive-disclosure/), acc.).
Nubank frames simplicity as a core value and adds deliberate friction only where
it protects users ([Nubank: "What changes when your product reaches 127 million people"](https://building.nubank.com/what-changes-when-your-product-reaches-127-million-people/), acc.).

**Recommendation**

1. **Step 1 (≤ 60 s):** phone number → OTP (SMS auto-read on Android via SMS
   Retriever API, no SMS permission) → choose @handle (live availability check)
   → create 4–6 digit transaction PIN → enable biometric (optional). Email and a
   password can come later; today `RegisterRequest` requires all four up front,
   which is a funnel cost (§18).
2. **Step 2 (immediately, but skippable to explore):** "Verify with BVN or NIN to
   start sending and receiving." Ask for **one** number first, explain why in one
   sentence, show what they get ("₦50,000 a day"). Do not ask for BVN *and* NIN on
   the same screen.
3. **Step 3 (just in time):** when a user hits a limit, show the remaining
   allowance and offer the next tier inline ("Add your NIN to raise your daily
   limit to ₦500,000"). Upgrade prompts at the moment of need, not as nags.
4. Prefill and confirm name/DOB returned from the KYC provider rather than asking
   users to retype (WCAG 2.2 SC 3.3.7 Redundant Entry, see §14).
5. Explain data use in plain words before the BVN field ("We use your BVN only to
   confirm your identity. We can't see your bank balance or move money from your
   bank."). This addresses a widely held fear **[opinion]**.
6. Mask BVN/NIN after entry (`•••• •••• 789`), consistent with the backend
   storing only the last four digits.
7. Do not show an empty, unusable home screen to Tier 0 users: show the balance
   (₦0.00), the account handle, and a single primary call to action "Verify to
   start".

---

## 4. Login frequency and quick unlock

**Standards and leaders**

- NIST SP 800-63B-4 (supersedes 800-63-3 from 1 Aug 2025): at AAL2 a reauth
  overall timeout SHOULD be no more than 24 hours; inactivity timeout also
  required ([NIST 800-63B-4 session management](https://pages.nist.gov/800-63-4/sp800-63b/session), acc.).
  The older 12 h / 30 min AAL2 figures are superseded
  ([Microsoft Entra NIST AAL2 summary](https://learn.microsoft.com/en-us/entra/standards/nist-authenticator-assurance-level-2), acc.).
- Apple: biometrics always need a fallback (device passcode or app credential)
  for when biometrics fail or aren't enrolled
  ([Apple: Logging a user into your app with Face ID or Touch ID](https://developer.apple.com/documentation/localauthentication/logging-a-user-into-your-app-with-face-id-or-touch-id), acc.).
  The HIG has advised against custom icons that imitate Face ID/Touch ID glyphs
  and against naming the wrong biometric for the device
  (archived HIG copy via [uiguy blog](https://uiguy.hatenablog.com/entry/2018/07/27/105847), pub. 2018) **[verify against current HIG]**.
- Review data: "getting into the app" is a top complaint group for OPay, PalmPay,
  Kuda and Moniepoint ([DataWithMowa](https://github.com/DataWithMowa/Nigerian-Fintech-Customer-Experience-Analysis), acc.).

**Recommendation [opinion, aligned to the sources above]**

| Event | Ask for |
|---|---|
| New device / reinstall | Phone + OTP + password (or OTP + PIN + device binding) |
| App open after background > 5 min | Biometric, fallback to app PIN |
| App open within 5 min | Nothing (or just show content) |
| Every debit (send, withdraw) | Review screen + PIN or biometric |
| Sensitive change (new device, PIN reset, change phone) | OTP + PIN; cooling-off period for withdrawals after change |
| Hard session expiry | ≤ 24 h refresh-token rotation; re-unlock silently with biometric |

- Lock screen shows **only** the unlock affordance and a "Forgot PIN?" link; no
  balance.
- After 5 wrong PIN attempts, lock and route to OTP reset, with a clear message
  on how long the lock lasts.
- Hide app contents in the Android recents switcher (`FLAG_SECURE` on balance /
  receipt screens; note it also blocks user screenshots, which conflicts with
  receipt sharing: allow screenshots on the receipt screen, or rely on the share
  button). This trade-off is an open decision (§19).

---

## 5. Home screen information hierarchy

**What leaders do**

- Nubank designs home around "key information at a glance" (balance, recent
  activity) built from usage data and card sorting
  ([Nubank Design: Building the new mobile app header](https://medium.com/nubank-design/building-the-new-mobile-app-header-7331024db1b9), pub. 2017).
- Monzo's home screen unifies activity into one time-ordered feed
  ([Monzo: How we unified our customers' activity on the new home screen](https://monzo.com/blog/how-we-unified-our-customers-activity-on-the-new-home-screen), acc.).
- Kuda and OPay ship "Private Mode" / hide-balance toggles; Kuda also offers a
  "Panic Balance" shown when the phone is shaken
  ([Kuda: Use Private Mode](https://help.kuda.com/en/articles/8943120-use-private-mode), acc.;
  [OPay App Store listing](https://apps.apple.com/app/id1463776084), acc.).
  Revolut blurs balances on demand
  ([Revolut help: Why is my balance blurry](https://help.revolut.com/en-NZ/help/profile-and-plan/security-and-personal-data/why-is-my-balance-blurry/), acc.).

**Recommendation (top to bottom)**

1. Available balance (large), eye icon to hide (persisted preference), "Updated
   just now" freshness hint if from cache.
2. If any payment is processing: a single banner "₦5,000 to @chidi is being
   confirmed" linking to its detail. This is the most important anxiety reducer.
3. Primary actions as 3–4 large buttons: **Send**, **Add money**, **Withdraw**,
   (later) **Request**. Place them in the lower half of the screen (§13).
4. Daily limit meter (compact) for Tier 1 users.
5. Recent transactions (5–10), "See all".
6. Bottom navigation: Home, Transactions, (Cards/Pay later), Help/Profile.

Avoid promotional banners above the balance. Never show the balance in push
notifications by default (shoulder-surfing) **[opinion]**.

---

## 6. Amount entry and Naira formatting

**Facts**

- CLDR/ICU `en_NG` maps NGN to the symbol `₦`
  ([ICU en_NG currency data](https://android.googlesource.com/platform/external/icu4c.git/+/android-4.4.1_r1.0.1/data/curr/en_NG.txt), acc.).
  Kobo are the minor unit (100 kobo = ₦1); the backend stores `int64` kobo
  (AGENTS.md §2.9).
- Baymard: live input formatting reassures users and speeds entry; format as the
  user types rather than on blur
  ([Baymard: input masking](https://baymard.com/blog/input-masking-form-field), acc.;
  [Baymard: card number auto-format](https://baymard.com/blog/credit-card-field-auto-format-spaces), acc.).
- Screen readers mis-read large amounts with thousands separators in some
  configurations; provide an accessible label with the spelled amount
  ([TPGi: "Money Talks! Formatting currency"](https://www.tpgi.com/money-talks-formatting-currency-in-web-content), acc.;
  [Mercado Libre accessible prices](https://medium.com/mercadolibre-tech/lessons-learned-when-developing-accessibility-in-prices-at-mercado-libre-59fd62fe85cb), acc.).

**Recommendation**

- **Custom in-app numeric keypad** on the amount screen (large keys, 0–9, `00`,
  backspace; no decimal key by default). Most P2P amounts are whole naira; add a
  "Add kobo" affordance only for withdrawals of exact sums **[opinion]**.
- Display as you type: `₦` prefix, comma thousands separator, no leading zeros:
  `₦1,250,000`. Lists and receipts always show two decimals: `₦1,250,000.00`.
- Parse from a digit buffer into integer kobo; never via float. Display
  formatting uses ICU (`NumberFormat` with `en-NG`) only at the edge.
- Show the remaining daily limit and available balance *under* the amount, and
  disable "Continue" with a specific reason ("Above your daily limit of ₦50,000")
  instead of letting the server reject it.
- Quick-amount chips (₦1,000 / ₦5,000 / ₦10,000) are optional; avoid them on
  withdrawals.
- Accessibility label: "Five thousand naira" / "₦5,000.00" verified on TalkBack
  and VoiceOver.
- Fees: show "Fee: ₦0" explicitly on P2P and the exact withdrawal fee before the
  review screen. Never reveal fees only on the receipt.

---

## 7. Send-money flow, recipient confirmation and review

**Facts**

- NIBSS Name Enquiry exists so the payer confirms the account name before paying
  ([NIBSS Name Enquiry](https://nibss-plc.com.ng/name-enquiry), acc.).
  Paystack exposes `GET /bank/resolve?account_number=&bank_code=` returning the
  account name ([Paystack: Verify account number](https://paystack.com/docs/identity-verification/verify-account-number/), acc.).
- UK Confirmation of Payee: banks return match / close match / no match and
  customers are told to "stop and think" before ignoring a warning
  ([UK Finance: Confirmation of Payee](https://www.ukfinance.org.uk/policy-and-guidance/guidance/confirmation-payee), acc.;
  [Revolut: close match](https://help.revolut.com/help/transfers/outbound-transfers/how-to-send-money-to-another-bank/what-recipient-account-details-do-i-need/confirmation-of-payee/what-does-a-close-match-mean-in-confirmation-of-payee/), acc.).
- Nigerian UX teardowns praise Moniepoint for showing amount + beneficiary name
  on success with share/download receipt
  ([Medium teardown: Moniepoint, OPay, ProvidusPlus](https://medium.com/@temitopemosunmolaa/moniepoint-opay-providusplus-money-transfer-experience-a-ux-teardown-820d48c34c87), acc.) — informal source.
- CBN draft APP-fraud guidelines (exposure draft, Nov 2025): 14 working days to
  investigate, reimbursement within 48 h of conclusion, customer report within
  72 h **[draft; verify final]**
  ([TechCabal](https://techcabal.com/2025/12/02/nigerian-banks-16-days-fraud-refund-cbn/), pub. 2025-12-02;
  [CBN exposure draft](https://www.cbn.gov.ng/Out/2025/CCD/Exposure%20draft%20of%20the%20Guidelines%20for%20Handling%20Authorised%20Push%20Payment%20Fraud.pdf)).
  OPay ("Scam Alert") and PalmPay ("Transaction Guard") show pre-transfer fraud
  warnings ([Legit.ng on OPay](https://www.legit.ng/business-economy/technology/1744811-beyond-fast-transfers-how-opay-stepping-efforts-protect-customers-fraud/), acc.;
  [Guardian on PalmPay](https://guardian.ng/?p=2891870), acc.).

**Recommended flow (P2P, 4 screens, ≤ 6 taps for a repeat recipient)**

1. **Recipient**: search box (@handle or phone), recent and favourite recipients
   on top. As the user types a handle, the server resolves it and shows
   avatar/initials + **display name + partially masked legal name** ("Chidi
   Okafor · @chidi", or "C***i O****r" if privacy requires) [opinion on masking].
2. **Amount** (§6) with optional note ("What's it for?", max 50 chars).
3. **Review**: big amount, recipient name and handle, fee (₦0), "Arrives:
   instantly", note, source balance after payment. Single primary button
   "Send ₦5,000". Edit links for each field.
4. **Authorise**: PIN pad or biometric sheet.
5. **Result** (§8).

**Withdrawal to bank** adds: bank picker (searchable, recent banks first), 10-digit
NUBAN field with auto-advance, **server-side name enquiry** result shown before
continuing ("JOHN ADEBAYO OKAFOR – GTBank"), option to save as beneficiary.
Show "Arrives: usually within minutes; can take longer" — never promise
"instantly" for a payout that becomes `PENDING`.

**Safeguards**

- **Disable the confirm button on first tap** and reuse the same
  `Idempotency-Key` for any retry of that intent (key generated when the review
  screen opens, persisted until a final outcome). This is the single most
  important double-send defence.
- **Duplicate warning**: same recipient + same amount within e.g. 10 minutes →
  "You sent ₦5,000 to @chidi 3 minutes ago. Send again?" Monzo ships this and
  users report occasional false positives, so make it a soft warning
  ([Monzo community](https://community.monzo.com/t/false-positive-duplicate-transaction-warning/190607), acc.).
- **First-time recipient + large amount** → one-line scam prompt ("Do you know
  @xyz? Scammers often pose as sellers, landlords or relatives.") Useful friction,
  shown sparingly (Nubank's "useful friction" framing, above).

---

## 8. Result states: success, failure and the honest "processing" state

Backend reality: P2P transfers are internal and synchronous (`201` settled);
top-ups can return `202 AWAITING_CONFIRMATION`; withdrawals return `202` and sit
`PENDING` until settled; a PSP timeout never becomes a guessed failure
(AGENTS.md §2.3).

**What others do**

- Cash App: a payment pending 24 hours is cancelled automatically and shows as
  failed; users are told to refresh the Activity feed
  ([Cash App: Payment Pending](https://cash.app/help/us/3042), acc.).
- Wise: a step-by-step tracker reached from the activity list; it is explicit
  that "Transfer sent" does not mean the money has arrived, and gives guidance
  on when to contact the bank
  ([Wise: How do I track my transfer](https://wise.com/help/articles/2977947/how-do-i-track-my-transfer), acc.;
  [Wise: Why does it say complete when money hasn't arrived](https://wise.com/help/articles/2977950/why-does-it-say-my-transfers-complete-when-the-money-hasnt-arrived-yet), acc.).
  Wise publicly reports improving delivery-estimate accuracy from 65% to 82%
  ([Wise blog](https://wise.com/gb/blog/improve-our-delivery-estimates), acc.).
- Paystack: `pending` is never final; it usually resolves in seconds; on no
  definitive answer Paystack retries then marks failed; `transfer.reversed`
  credits back; `transfer.success` means dispatched, not necessarily credited
  at the recipient bank
  ([Paystack: How transfers work](https://paystack.com/docs/transfers/how-transfers-work/), acc.;
  [Paystack support: Why is my transfer pending](https://support2.paystack.com/hc/en-us/articles/360013800499-Why-is-my-transfer-status-pending), acc.).
- Nigerian context: complaints about debits not reversed for days at Kuda,
  OPay, Paga
  ([BusinessDay](https://businessday.ng/?p=718431), acc.;
  [Techeconomy on Paga/NIBSS](https://techeconomy.ng/paga-blames-nibss-downtime-for-transaction-delays-responds-after-techeconomy-report/), acc.).
  CBN e-channel rules set 48 h (ATM) / 72 h (PoS/web) dispute timelines since
  June 2020 ([Mondaq](https://www.mondaq.com/nigeria/financial-services/966324/chargeback-period-reduction-for-atms-pos-and-web-transactions), acc.) **[verify which apply to wallet payouts]**.
- NN/g response-time limits: 0.1 s feels instant, 1 s keeps flow, 10 s loses
  attention ([NN/g: Response times](https://www.nngroup.com/alertbox/response-times.html), acc.).

**Recommendation: the state model the UI shows**

| Backend state | User-facing label | Colour + icon | Balance effect shown | Copy (English) |
|---|---|---|---|---|
| `SUCCEEDED` | Successful | green + check | debited/credited | "₦5,000 sent to Chidi Okafor" |
| `FAILED` | Failed | red + cross | "No money left your wallet" or "Refunded" | specific reason + "Try again" |
| `REVERSED` | Reversed | grey + arrow-back | "₦5,000 returned to your wallet on …" | |
| `AWAITING_CONFIRMATION` (top-up) | Confirming | amber + clock | "Not yet added" | "We're confirming this payment with your bank. This usually takes a few minutes. You don't need to pay again." |
| `PENDING` (withdrawal) | Processing | amber + clock | "₦5,000 is held for this withdrawal" | "Your bank should receive it soon. If it fails, the money comes back to your wallet automatically." |
| `INITIATED` | Processing | amber | held | as above |

Rules:

1. **Never show a spinner longer than ~10 s.** After the request returns `202`,
   switch to a calm "Processing" result screen with: reference, amount,
   recipient, time (WAT), what happens next, and when to worry ("If it's still
   processing after 30 minutes, tap Get help").
2. **Say where the money is.** Held/reserved, not lost. If the backend debits at
   initiation, say "held"; if it doesn't, say "not taken yet". Get this exactly
   right per flow (§18).
3. **Block re-sending while unresolved.** If the user opens Send for the same
   recipient + amount while a pending one exists, show the pending one instead
   of a fresh flow. For top-ups, disable "Pay again" on that card until resolved.
4. **Update live:** push notification + in-app update when the state resolves;
   the result screen polls with backoff while foregrounded (e.g. 2 s, 4 s, 8 s …
   capped at 30 s, stop after 5 min; then rely on push) [opinion on numbers;
   mindful of data cost].
5. **Final failures say why and what next**, without blame
   ([NN/g: Error-message guidelines](https://www.nngroup.com/articles/error-message-guidelines/), acc.).
6. **Success**: one clear confirmation, haptic tick, amount and recipient name,
   buttons "Share receipt" and "Done". Avoid confetti on every payment; reserve
   celebration for milestones **[opinion]**.
7. Network failure *before* the server acknowledged: "We couldn't reach our
   servers. Your payment was not sent." only if we know it never left the device;
   otherwise treat as unknown and look it up by idempotency key on reconnect.

---

## 9. Receipts

**Facts**

- Fake receipts and "flash fund" fake alerts are a common scam on Nigerian
  traders; advice is to confirm the balance in-app, not trust a screenshot or SMS
  ([Dubawa](https://dubawa.org/how-to-identify-fake-bank-alerts-generated-by-flash-fund-apps/), acc.;
  [Sahara Reporters investigation into receipt generators](https://saharareporters.com/2026/09/20/investigation-how-online-platform-slipcraft-helps-scammers-fake-transfers-generate), pub. 2026-09-20;
  [ThisDay](https://www.thisdaylive.com/2025/06/28/how-not-to-fall-prey-to-fake-bank-alerts), pub. 2025-06-28).
- Moniepoint's success page offers share/download receipt (teardown above).
- WhatsApp is a dominant app in Nigeria (KPMG study press coverage:
  [Technext](https://technext24.com/news/kpmg-orange-launch-nigeria-smartphone-study/), pub. 2026) **[unverified ranking detail]**.

**Recommendation**

- Receipt fields: status (large), amount, fee, sender name + handle, recipient
  name + handle / bank + masked account (`****6789`), note, date and time in WAT
  ("26 Dec 2026, 2:14 PM WAT"), our reference, PSP/session reference for bank
  payouts, short verification URL / QR.
- **Share as image (PNG) and PDF** via the system share sheet (WhatsApp first in
  practice). Generate on device from server data to save bandwidth; or fetch a
  server-rendered PDF for statements.
- **Pending receipts are visually distinct**: amber "PROCESSING – NOT YET
  CONFIRMED" header, no green tick. This stops a user from showing a pending
  receipt as proof of payment.
- **Verification**: a public endpoint/page `verify.<domain>/r/<ref>` that shows
  status, amount and masked names for a reference (rate-limited, no PII beyond
  masked names). This is a differentiator against fake receipts **[opinion; no
  Nigerian product found doing this publicly]**.
- Recipients get their own credit notification; the receipt copy should coach:
  "Always confirm money in your app, not from a screenshot."

---

## 10. Transaction history, search, filters, statements

**Facts**

- Monzo users repeatedly ask for clearer pending-vs-settled distinction in the
  feed (amount greyed, icon change, row tint)
  ([Monzo community thread](https://community.monzo.com/t/highlight-pending-vs-debited-transactions/2395), acc.).
- Kuda praised for detailed transaction history in teardowns
  ([Medium teardown](https://medium.com/@chimdindunwobodo32/ux-review-how-nigerians-send-money-3d658da0ec8e), acc.) — informal source.

**Recommendation**

- Group by day ("Today", "Yesterday", "Mon 22 Dec"), newest first. Each row:
  counterparty name/handle or "Card top-up", signed amount (`+₦5,000.00` credit,
  `−₦2,000.00` debit; colour *plus* sign *plus* icon), status chip if not
  successful.
- Pending items pinned at the top of the list in a "Processing" section.
- Filters: type (Sent, Received, Top-ups, Withdrawals), status, date range.
  Search by name/handle/reference (server-side).
- Detail screen: full receipt, timeline of state changes with times (WAT),
  "Share receipt", "Report a problem", "Send again" (disabled while pending).
- Statements: pick month or custom range → PDF (and CSV for power users), share
  or save. Make the statement show opening/closing balance.
- Cursor pagination, 50 per page, infinite scroll with skeleton rows
  ([NN/g: Skeleton screens 101](https://www.nngroup.com/articles/skeleton-screens/), pub. 2023-06-04).

---

## 11. Offline, poor network, and optimistic UI

**Recommendation**

| Action | Optimistic? | Behaviour offline / flaky |
|---|---|---|
| Show balance / history | Cached, labelled stale | Show last known with "Offline – last updated 9:14 AM" |
| Send / withdraw / top up | **Never** | Disable the submit button with "You're offline"; never queue money movements for later automatic send **[opinion]** |
| Submit timed out | **Never infer** | Show "Checking…" and reconcile by idempotency key / payment id when back online |
| Save beneficiary, edit profile, notification prefs | Yes, with rollback | Queue and retry |
| Mark notification read, hide balance | Yes | Local |

- A queued payment that fires hours later when connectivity returns is a classic
  double-spend/regret risk; require the user to be online at the moment of
  authorisation **[opinion]**.
- Requests: timeouts sized for slow networks (e.g. 30 s for payment POSTs),
  retries with exponential backoff + jitter, same idempotency key on every retry.
- Compress JSON (gzip), keep payloads small, avoid chatty polling (§8).

---

## 12. Notifications

**Facts**

- Android 13+: notifications are off by default for new installs; apps should
  ask in context after users see the value, not at launch
  ([Android: Notification runtime permission](https://developer.android.com/develop/ui/views/notifications/notification-permission), acc.).
- Local apps send credit/debit alerts via push, SMS and in-app (PalmPay teardown,
  [Medium](https://medium.com/@johnabasifreke2003/ux-teardown-how-palmpay-kuda-and-fairmoney-dey-run-money-transfer-for-naija-pidgin-version-a0197ab72a98), acc.).

**Recommendation**

- Ask for permission right after the first successful verification or first
  top-up: "Get an alert every time money comes in or goes out."
- Channels (Android notification channels): **Transactions** (high importance),
  **Security** (new login, PIN change; high), **Updates/marketing** (low, opt-in,
  off by default).
- Notification content: "You received ₦5,000.00 from Chidi Okafor" — no balance
  by default (user can opt in). Tap opens the transaction detail.
- Every pending-state resolution notifies ("Your ₦20,000 withdrawal to GTBank
  ****6789 was successful").
- In-app inbox mirrors notifications so nothing is lost if push fails.
- SMS fallback for security events only (cost) **[opinion]**.

---

## 13. Thumb zone and one-handed use

**Facts**

- Hoober's 2013 field observation (n = 780 touching screens): 49% one-handed,
  36% cradled, 15% two-handed
  ([UXmatters: How do users really hold mobile devices](https://www.uxmatters.com/mt/archives/2013/02/how-do-users-really-hold-mobile-devices.php), pub. 2013-02). Old; phones are larger now.
- One-handed design guidance: put primary actions in easy thumb reach, bottom of
  screen ([Smashing Magazine: Design mobile apps for one-hand usage](https://smashingmagazine.com/2020/02/design-mobile-apps-one-hand-usage/), pub. 2020-02).

**Recommendation**

- Primary action buttons (Continue, Send, Confirm) full-width at the bottom,
  above the system gesture area.
- Keypad and PIN pad in the lower 60% of the screen.
- Destructive or rarely used actions (Delete beneficiary, Log out) away from the
  primary button and behind confirmation.
- Avoid swipe-only actions; WCAG 2.2 SC 2.5.7 requires a single-pointer
  alternative to dragging (§14).

---

## 14. Accessibility

**Standards**

- WCAG 2.2 (W3C Rec, 5 Oct 2023) new criteria include 2.5.8 Target Size Minimum
  (24×24 CSS px, AA), 2.5.7 Dragging Movements (AA), 3.2.6 Consistent Help (A),
  3.3.7 Redundant Entry (A), 3.3.8 Accessible Authentication Minimum (AA)
  ([W3C: What's new in WCAG 2.2](https://www.w3.org/WAI/standards-guidelines/wcag/new-in-22/), acc.;
  [W3C: Understanding Target Size Minimum](https://www.w3.org/WAI/WCAG22/Understanding/target-size-minimum), acc.).
- Material/Android: touch targets ≥ 48×48 dp
  ([Android Accessibility Help: Touch target size](https://support.google.com/accessibility/android/answer/7101858), acc.).
- Apple HIG: hit targets ≥ 44×44 pt; support text enlargement to at least 200%
  ([Apple HIG: Accessibility](https://developer.apple.com/design/human-interface-guidelines/accessibility), acc.).
- Android 14: nonlinear font scaling up to 200%; specify text and line height in
  `sp`, don't use `sp` for spacing, test at max scale
  ([Android 14 features](https://developer.android.com/about/versions/14/features), acc.).

**Recommendation**

- Targets 48 dp (Android) / 44 pt (iOS); PIN keys larger (~64 dp).
- Text scales to 200% without truncating amounts; amounts may wrap to two lines
  rather than shrink below legibility.
- Contrast ≥ 4.5:1 for text, ≥ 3:1 for UI components; status uses icon + text +
  colour (green/red is a common colour-blind confusion).
- Screen reader: every amount has an explicit content description; PIN pad
  announces "digit entered, 3 of 4" without speaking digits; result screen
  announces the outcome as a live region.
- **Accessible authentication (3.3.8):** allow biometric and password managers;
  OTP field supports paste/autofill; no puzzles or transcribing.
- **Consistent help (3.2.6):** the Help entry is in the same place on every
  screen.
- No time-limited screens for payment confirmation shorter than a user can
  manage; if a session expires mid-flow, preserve entered data.
- Test plan: TalkBack on the low-end reference device, VoiceOver, 200% font,
  Switch Access smoke test **[opinion]**.

---

## 15. Localisation and time display

**Facts**

- EFInA argues local-language interfaces are a gap in Nigerian fintech: Hausa
  is more widely used than English for everyday financial decisions in the north;
  Pidgin is the common vernacular in the south
  ([EFInA: Local language interfaces – a critical innovation gap](https://efina.org.ng/2026/04/15/local-language-interfaces-a-critical-innovation-gap-in-nigerian-fintech/), pub. 2026-04-15).
- I found no evidence that OPay or Moniepoint offer Hausa/Yoruba/Igbo/Pidgin UIs;
  newer entrants (Agentpesa, Dillali) do
  ([Techpoint: Agentpesa](https://techpoint.africa/feature/agentpesa-reimagining-banking-with-ai/), acc.;
  [Condia: Dillali](https://thecondia.com/dillali-launches-3-new-languages-to-help-nigerian-smes-track-finances/), acc.).
- Tonal languages (Yoruba, Igbo, Hausa) can be ambiguous without diacritics
  (EFInA piece, above).

**Recommendation**

- Externalise all strings from day one (ICU MessageFormat with plurals and
  named arguments); no concatenated sentences.
- v1: English. v1.1: Nigerian Pidgin (cheap to produce, broad reach) and Hausa.
  Later: Yoruba, Igbo with proper diacritics; budget for native-speaker review
  of money terms ("pending", "reversed", "limit") rather than machine
  translation **[opinion]**.
- Keep amounts, references, and handles in Latin digits and unchanged across
  languages.
- Time: store and transmit UTC (RFC 3339); display in `Africa/Lagos` (WAT,
  UTC+1, no DST) regardless of device timezone for receipts and statements,
  with "WAT" shown on receipts; relative times ("2 min ago") in lists. Format:
  `26 Dec 2026, 2:14 PM`.

---

## 16. Customer support entry points and disputes

**Facts**

- Review data: "account, support and trust" is a notable complaint group,
  especially for PalmPay ([DataWithMowa](https://github.com/DataWithMowa/Nigerian-Fintech-Customer-Experience-Analysis), acc.).
- CBN draft APP-fraud guidelines: report within 72 h, 14 working days to
  investigate, reasons required on denial (§7) **[draft]**.
- CBN draft revised Consumer Protection Regulations require notice of service
  interruptions within 12 hours, and 48 h notice of planned disruptions
  ([CBN exposure draft](https://www.cbn.gov.ng/Out/2024/CCD/EXPOSURE%20DRAFT%20REVISED%20CONSUMER%20PROTECTION%20REGULATIONS%202.0.pdf), acc.) **[draft]**.

**Recommendation**

- "Get help" on every screen (same location). From a transaction detail:
  "Report a problem" with structured reasons (Recipient didn't receive it; I was
  debited twice; I didn't make this; I was scammed; Other), prefilled reference
  and amount, optional screenshot.
- Show the case status and expected response time in-app ("Case #A1B2 – we'll
  reply within 24 hours"); notify on updates.
- "I was scammed" fast path: immediate guidance, freeze option for own account,
  and a clear statement of what we can and cannot do.
- Service-status banner in-app when PSP/NIBSS is degraded ("Bank withdrawals are
  slow right now. Wallet-to-wallet transfers are working.").
- Human channels: in-app chat or WhatsApp business line plus phone; publish
  hours in WAT.

---

## 17. Trust-building patterns and dark patterns to avoid

**Trust**

- Show regulatory status and deposit protection facts in Profile → About (only
  what is true for the licence we hold).
- Plain-language copy (Monzo's principles: clear, inclusive, reader-focused,
  "normal is better than formal")
  ([Monzo tone of voice](https://monzo.com/tone-of-voice/), acc.).
- Name every party in every money message; show references everywhere.
- Explain every hold, fee and limit before it bites.
- Security events visible: "New login on Tecno Spark 20, Lagos – not you?"

**Dark patterns to avoid** (FCCPC 2026 exposure drafts propose prohibitions on
pre-ticked boxes, consent by inaction, bundled data consent:
[FCCPC Consumer Protection Regulations exposure draft](https://fccpc.gov.ng/wp-content/uploads/2026/04/FCCP-Consumer-Protection-Regulations-Exposure-Draft-.pdf), pub. Apr 2026 **[draft]**;
EU distance financial services rules ban dark patterns from 19 Jun 2026:
[Osborne Clarke](https://www.osborneclarke.com/insights/digital-fairness-act-unpacked-dark-patterns), acc.):

- Pre-ticked marketing or data-sharing consent; bundling consent with T&Cs.
- Public-by-default activity feeds (Venmo's FTC case turned on default public
  sharing and confusing controls:
  [CDT: The FTC–Venmo settlement is all about design](https://cdt.org/insights/the-ftc-venmo-privacy-settlement-is-all-about-design/), acc.).
  Our P2P history must be private.
- Loans, insurance or savings products pushed inside the send flow
  (PalmPay's insurance complaints: 80% unhappy among 218 mentions,
  [DataWithMowa](https://github.com/DataWithMowa/Nigerian-Fintech-Customer-Experience-Analysis), acc.).
- Hidden fees revealed after PIN entry; confirmshaming ("No, I don't want to be
  safe"); hard-to-find account closure; fake urgency timers.
- Green "success" styling for anything not yet final.

---

## 18. Backend / API implications

Gaps between the current `api/openapi.yaml` and what the app needs:

| # | Need | Current state | Suggested addition |
|---|---|---|---|
| 1 | Current user, balance, tier, remaining daily limit | No `GET /v1/me` / balance endpoint | `GET /v1/me` → user + `balance_kobo`, `kyc_tier`, `daily_limit_kobo`, `daily_used_kobo`, `limit_resets_at` |
| 2 | Resolve P2P recipient before sending | None | `GET /v1/recipients/resolve?handle=` → handle, display name, masked legal name, avatar; rate-limited (enumeration risk) |
| 3 | Bank list and account name enquiry | `WithdrawalRequest.account_name` is client-supplied | `GET /v1/banks`; `POST /v1/bank-accounts/resolve` (server calls Paystack `/bank/resolve`), return a short-lived `resolution_id` that `POST /v1/withdrawals` must reference; drop client `account_name` |
| 4 | Transaction history list | Only `/v1/statements?from&to` (no cursor) and `GET /v1/payments/{id}` | `GET /v1/payments?cursor&limit&kind&state&q` (cursor, default 50, max 200, AGENTS.md §4.7) with counterparty names |
| 5 | Pending-state updates | Poll `GET /v1/payments/{id}` only | Keep polling, add push: `POST /v1/devices` (FCM/APNs token) + outbox consumer sending `payment.state_changed`; add `ETag`/`If-None-Match` to make polls cheap |
| 6 | Look up a payment by idempotency key after a timeout | Not exposed | `GET /v1/payments?idempotency_key=` or return the original response on replay (already idempotent; document it) |
| 7 | Hold semantics | Unclear to the client | Document per kind whether funds are debited/held at `INITIATED`/`PENDING`/`AWAITING_CONFIRMATION`; expose `available_balance` vs `ledger_balance` if holds exist |
| 8 | Receipts | None | `GET /v1/payments/{id}/receipt` (JSON for on-device render + optional `?format=pdf`); public `GET /r/{public_ref}` verification (masked) |
| 9 | Statements | JSON/CSV only | Add `format=pdf`, opening/closing balance, WAT rendering at the edge |
| 10 | User-friendly failure reasons | `failure_reason` free string | Enumerated `failure_code` (e.g. `insufficient_funds`, `limit_exceeded`, `recipient_not_found`, `bank_rejected`, `card_declined`) mapped to localised copy in-app |
| 11 | Expected-resolution hint | None | `expected_by` or `sla_hint` on pending payments for "usually within N minutes" copy |
| 12 | Duplicate-send detection | Idempotency only | Optional `GET /v1/payments?recipient=&amount_kobo=&since=` or a `warnings[]` field on a pre-flight `POST /v1/transfers/quote` |
| 13 | Registration funnel | `RegisterRequest` requires handle, email, phone, password together | Phone + OTP first; email/password later. `GET /v1/handles/{h}/availability` |
| 14 | Transaction PIN | Not modelled | `POST /v1/pin`, PIN verification on debits (server-side, attempt counter), device binding; coordinate with security research |
| 15 | Disputes | Admin-side only | `POST /v1/payments/{id}/disputes`, `GET /v1/disputes` with status |
| 16 | Service status | None | `GET /v1/status` (channel-level degradation) for in-app banners |
| 17 | Localisation | Errors are English `message` | App owns copy keyed by `error` code; keep server `message` as fallback |

Each of these is a contract change: per AGENTS.md §5.2 and §5.4, items touching
payment states or the ledger (7, 11, 12, 14) need human review and possibly an
ADR.

---

## 19. Open decisions for the product owner

1. **Tier limits vs CBN.** Our Tier 2 is ₦500k/day with no balance cap; commonly
   cited CBN figures are ₦200k and a ₦500k balance cap. Which regime and licence
   are we under, and do we need balance caps and per-transaction limits?
2. **Can Tier 0 users receive money or top up?** Today the limit is 0 for
   everything. Allowing receive-only before KYC raises activation but may
   conflict with the CBN BVN/NIN mandate.
3. **How much of the recipient's legal name to show** on P2P resolution (full vs
   masked) — fraud prevention vs privacy and handle enumeration.
4. **Hold semantics for withdrawals and top-ups** (debit at initiation vs at
   settlement) and the user-facing wording that follows.
5. **Auto-resolution SLA:** after how long does an unresolved
   `AWAITING_CONFIRMATION`/`PENDING` escalate to ops and get a proactive message
   to the user? What do we promise in copy?
6. **Transaction PIN** separate from login password: yes/no, length (4 or 6),
   reset flow.
7. **Screenshots:** block via `FLAG_SECURE` on sensitive screens, or allow (users
   screenshot receipts habitually)?
8. **Receipt verification page:** do we publish a public verification endpoint,
   and what may it reveal?
9. **Languages and order** after English; budget for native review.
10. **Platforms and stack:** Android-only first, or both? Native (Kotlin/Swift)
    vs cross-platform (Flutter/React Native) given the size/start-up budget and a
    3-person team.
11. **Fees:** is P2P free, and what is the withdrawal fee? It must be shown
    before confirmation.
12. **Support channels:** in-app chat, WhatsApp, phone; staffing hours in WAT.
13. **Notifications:** SMS alerts for transactions (cost) or push-only?
14. **Low-end reference devices** to purchase and use as the release gate.

---

## Appendix: sources not fully verified

- KPMG x Orange Nigeria Smartphone Study PDF: downloaded but not text-extracted;
  figures come from press coverage.
- CBN tier limits and APP-fraud guidelines: secondary reporting and exposure
  drafts; confirm against final CBN circulars.
- Apple HIG biometric icon guidance: archived copy.
- Nigerian app teardowns (Medium) are informal single-author reviews.
- DataWithMowa review analysis: independent, author-reported ~61% tag accuracy.
