# Mobile app security research: NGN wallet and P2P payments (Nigeria)

- **Status:** Research note. This is not a decision. Decisions go in `docs/adr/`.
- **Date:** 2026-12-26
- **Scope:** Security for a consumer iOS and Android app on top of this backend: Go + Postgres, Paystack as PSP, opaque server-side bearer sessions (ADR 0008), BVN/NIN KYC tiers (ADR 0009). The client stack (Flutter, React Native or native) is not chosen yet.
- **Method:** Primary sources where possible: OWASP MAS, Apple and Android developer docs, NIST, and CBN/NDPC documents. Several Nigerian regulatory items could only be confirmed through law-firm and press summaries; those items are marked **[secondary]**. Where something could not be confirmed it says so. Nothing here is legal advice. Have counsel read the CBN circulars and your licence conditions before you rely on this.

---

## 0. Executive summary

Three facts shape the design.

1. **Device binding is now a CBN rule, not just good practice.** A CBN circular dated 12 March 2026, effective 1 July 2026, requires that mobile financial services apps "can only be enabled on one device at a time". A device change must trigger re-activation and re-authentication. For the first 24 hours after activation on a new device there is a cap of up to ₦20,000: on outflows for existing customers, and on inflows and outflows for new accounts. Changing limits and opting in or out of instant payments requires MFA. **[secondary: law-firm summaries. The circular PDF was not retrieved.]** Coverage names OPay, Moniepoint, Kuda, PalmPay and Paga as in scope, so assume a wallet operator is covered. ([Manifield Solicitors, 2026](https://manifieldsolicitors.com/cbn-operational-guidelines-the-new-instant-payment-functionalities-for-financial-institutions/); [SimmonsCooper Partners, 16 Aug 2026](https://resource.scp-law.com/2026/08/16/device-binding-and-transaction-caps-the-cbns-instant-payment-guidelines-take-effect/); [Open Africa Pod, Mar 2026](https://openafricapod.substack.com/p/cbn-releases-new-circulars-on-instant); [Technext, Mar 2026](https://technext24.com/fintech/cbn-device-binding-rule-nigeria-fintech/))
2. **Most fraud comes from social engineering, not cryptanalysis.** NIBSS figures presented at the 2026 Nigeria Electronic Fraud Forum: social engineering was 47% of 2025 fraud volume and ₦17.84bn of losses, and mobile was the second most targeted channel by volume (22,470 cases). Regulators also flagged SIM swap, APP scams and insider compromise. **[secondary: press reports of the NIBSS presentation]** ([Guardian NG, 2026](https://guardian.ng/?p=2769916); [Legit.ng, 2026](https://www.legit.ng/business-economy/industry/1693827-n2585bn-2025-nibss-reveals-biggest-fraud-technique-nigerian-banks); [Nairametrics, 22 Jan 2026](https://nairametrics.com/2026/01/22/cbn-to-nigerian-banks-act-faster-against-emerging-fraud-threats/)). The controls that matter most are therefore account-takeover resistance, new-device and new-payee friction, and payee name display. Obfuscation and anti-tamper matter less.
3. **The client cannot be trusted. Every decision is made on the server.** OWASP MASVS says resilience (anti-tamper) measures "must never be used as a replacement for security controls" ([OWASP MASVS v1.2 text via Scribd](https://www.scribd.com/document/522025372/OWASP-MASVS-v1-2-en); [OWASP wiki: Application Hardening](https://wiki.owasp.org/index.php/Application_Hardening_and_Shielding)). Apple says the same about attestation: "You can't rely on your app's logic to perform security checks on itself" ([Apple, Establishing your app's integrity](https://developer.apple.com/documentation/devicecheck/establishing-your-app-s-integrity)).

### Recommended target

**MAS-L2 plus selected MAS-R controls.** In MASVS v2 the L1, L2 and R levels moved out of the standard and became MASTG testing profiles; L2 is the defence-in-depth profile for apps that handle sensitive data ([OWASP MASVS releases](https://github.com/OWASP/owasp-masvs/releases); [MASVS index](https://mas.owasp.org/MASVS/)). A wallet that moves money is clearly L2. Add the R items that cost little and address real local threats: attestation, overlay and accessibility defences, and basic root/hook signals feeding a risk score. Commercial RASP and heavy obfuscation can wait.

### Must / Should / Could for v1 (small team)

**MUST (do not launch without these)**

1. **Device binding with a hardware key.** On enrollment the app generates a non-exportable P-256 key in the Secure Enclave (iOS) or Android Keystore (StrongBox where available). The server stores the public key in a `devices` table, and only one device per user is `ACTIVE`, as the CBN rule requires. Binding a second device revokes the first device and all its sessions.
2. **New-device enrollment flow.** Password, then OTP, then BVN/NIN-linked selfie liveness for re-activation (CBN requires liveness and real-time BVN/NIN validation for online reactivation **[secondary]**). Then a **24-hour probation** with outflows capped at ₦20,000 or lower, plus a push and email alert sent to the old device and the old contact channels.
3. **Transaction signing.** Every money-moving request (transfer, withdrawal, adding a payee, raising a limit, changing PIN, phone or email) carries a signature from the device key over a server challenge and a canonical hash of the request. Unlock the key with biometrics (Class 3 / `biometryCurrentSet`) or a transaction PIN checked by the server. Sign the request body, not "the user said yes".
4. **Separate transaction PIN** (6 digits), verified on the server with attempt limits and lockout, as the fallback when biometrics are unavailable. Never store the PIN or a hash of it on the device.
5. **Session changes (backend, see §13).** Short-lived access tokens bound to the device, a rotating refresh token, idle timeout, absolute re-authentication at 24 hours or less ([NIST SP 800-63B-4](https://pages.nist.gov/800-63-4/sp800-63b.html)), and server-side revocation on device change, password change and logout.
6. **Attestation in report-only mode from day 1.** Use App Attest on iOS and Play Integrity standard requests on Android, verified on the server and fed into risk scoring. Enforce only on high-risk actions, and only after you have observed real verdict rates (Google recommends observing before enforcing).
7. **Payee name display and new-payee friction.** Always show the resolved account name (NIP name enquiry for bank payouts; registered name for wallet handles) before confirmation. Apply a lower limit or a delay to first transfers to a new payee. Show scam warnings when the amount, payee or behaviour is unusual.
8. **Android screen and input protections on sensitive screens.** `FLAG_SECURE`, `HIDE_OVERLAY_WINDOWS`, `setFilterTouchesWhenObscured` / `accessibilityDataSensitive`. On iOS, a privacy cover when the app goes to the background and `isCaptured` handling.
9. **Secure storage.** Secrets live only in the Keychain or Keystore. No tokens in AsyncStorage, SharedPreferences, `NSUserDefaults` or Flutter `shared_preferences`. No PII or tokens in logs or crash reports.
10. **TLS 1.2 or later everywhere, no cleartext, no user-CA trust in release builds.** See §6 for pinning.
11. **Forced upgrade:** a server-driven minimum version, so a vulnerable build can be cut off.
12. **Play App Signing, upload key held in CI or HSM, release builds minified (R8). SBOM generated in CI. Every third-party SDK reviewed before adoption.**
13. **NDPA compliance basics:** a 72-hour breach notification runbook, data minimisation on the device, and a privacy notice ([Afriwise on NDPA s.40](https://www.afriwise.com/blog/data-breaches-compliance-obligations-under-the-nigerian-data-protection-act-2023)).
14. **External pen test against MASVS/MASTG L2 before public launch.**

**SHOULD (first 3 to 6 months)**

1. Enforce attestation on enrollment and money movement, with tiered handling (step up or limit, rather than a hard block) for `MEETS_BASIC_INTEGRITY`-only or unsupported devices.
2. Play Integrity **app access risk** verdict on transfer screens. Prompt `CLOSE_UNKNOWN_ACCESS_RISK` when an unknown app is capturing or controlling the screen.
3. SIM-swap signal: query the NCC/CBN TIRMS portal or telco SIM-swap APIs (MTN Chenosis, GSMA Open Gateway) before sending SMS OTPs or binding a device. Availability is uncertain (§1.4).
4. Velocity rules: per-device, per-payee and per-hour counts; inflow monitoring on new accounts (mule detection); the CBN-style 24-hour hold on transfers involving watch-listed BVNs.
5. Customer-controlled safety settings: instant-payment opt-out and self-set limits behind MFA (CBN circular **[secondary]**), plus a "lock my account" panic button.
6. Generic push payloads ("You have a new notification") with the detail fetched in the app, or content encrypted end-to-end through a Notification Service Extension.
7. Certificate pinning to your own intermediate or SPKI with backup pins, a kill switch and expiry, if you are prepared to run it (§6).

**COULD (later)**

1. Commercial RASP or obfuscation (Guardsquare, Promon, Talsec, Approov) once you have fraud data showing tampering losses.
2. Play Integrity device recall, to flag devices used for fraud across reinstalls.
3. In-call / screen-share detection with an interstitial during transfers.
4. Passkeys for login (NIST 800-63B-4 accepts syncable authenticators at AAL2 ([NIST 800-63B-4 App. B](https://pages.nist.gov/800-63-4/sp800-63b/syncable))). This does not replace the device-bound transaction key.
5. A behavioural-biometrics vendor, and a bug bounty.

---

## 1. Device binding and new-device enrollment

### 1.1 Regulatory floor (Nigeria)

| Requirement | Source | Confidence |
|---|---|---|
| A mobile financial services app is enabled on one device at a time | CBN circular, 12 Mar 2026, effective 1 Jul 2026 ([Manifield](https://manifieldsolicitors.com/cbn-operational-guidelines-the-new-instant-payment-functionalities-for-financial-institutions/), [SCP Law](https://resource.scp-law.com/2026/08/16/device-binding-and-transaction-caps-the-cbns-instant-payment-guidelines-take-effect/)) | High (consistent across sources), secondary |
| A device change triggers automatic re-activation and authentication | same | High, secondary |
| First 24 h after activation: cap up to ₦20,000 (outflow for existing customers; inflow and outflow for new accounts); institutions may set lower | Manifield; [Leadership.ng](https://leadership.ng/cbn-caps-mobile-banking-transactions-at-n20000/) | Medium. Some summaries describe it as a "withdrawal" cap ([Open Africa Pod](https://openafricapod.substack.com/p/cbn-releases-new-circulars-on-instant)). Confirm the wording against the PDF. |
| Online account opening and reactivation: liveness check and real-time BVN/NIN validation; enhanced authentication (biometrics, tokens, liveness) for reactivation | same | Medium-high, secondary |
| Enterprise fraud monitoring on inflows and outflows | same | Medium-high, secondary |
| Customers can opt in or out of instant payments and adjust limits (up to ₦25m individual), with MFA and enhanced due diligence | same | Medium. SCP Law says opt-in/out is "not addressed". Confirm. |
| Temporary BVN fraud watch-list, held up to 24 h while the customer is contacted (BVN Operations and Watch-List addendum, effective 1 May 2026) | [Open Africa Pod](https://openafricapod.substack.com/p/cbn-releases-new-circulars-on-instant) | Medium, secondary. Applies to FIs with BVN access; check whether you access BVN directly or only through Smile ID. |
| The BVN-linked phone number can be changed only once | same; [Technext](https://technext24.com/fintech/cbn-device-binding-rule-nigeria-fintech/) | Medium, secondary |

**Unconfirmed:** whether the circular applies to your licence category (PSSP, MMO, or a wallet operating through a partner bank), and the exact definitions of "device" and "activation". The press says firms "will track IMEI numbers, device IDs, and MAC addresses" ([Technext](https://technext24.com/fintech/cbn-device-binding-rule-nigeria-fintech/)). Third-party apps cannot read IMEI or MAC on modern iOS or Android, so **use a hardware-bound key as the device identity**. It is stronger than any hardware identifier and cannot be spoofed by copying an ID.

### 1.2 What strong apps do

- They bind a **cryptographic key** to the device, not an identifier. Apple recommends one App Attest key "for each user account on each device" and says keys do not survive reinstall, device migration or backup restore, so you re-enroll in those cases ([Apple](https://developer.apple.com/documentation/devicecheck/establishing-your-app-s-integrity)).
- They treat a new device as a high-risk event: step-up identity proofing, a cooling-off period, and alerts to the old channels. In the UK, Monzo's fraud platform drives warnings and blocks from a rules engine ([Monzo engineering blog](https://monzo.com/blog/build-a-reactive-fraud-prevention-platform)). Nigerian practice now follows the CBN 24-hour rule.

### 1.3 Recommendation

**Enrollment state machine (new device):**

1. Credential check (password).
2. Possession check: an OTP to the registered phone, and also to the email address. Before relying on SMS, check the SIM-swap signal if available. NIST classes PSTN/SMS OTP as a "restricted" authenticator and says verifiers "SHOULD consider risk indicators" such as SIM change or number porting before sending a secret ([NIST 800-63B-4 §3.1.3.3](https://pages.nist.gov/800-63-4/sp800-63b.html)).
3. Inherence or identity check: a selfie liveness check matched against the BVN/NIN photo through the KYC provider (Smile ID is already behind the `kyc.Provider` seam in ADR 0009). Required for re-activation **[secondary CBN]**. Optional for a first install with a brand-new account, where KYC onboarding already covers it.
4. Generate the device key (Secure Enclave or StrongBox/TEE). Attest it (App Attest, or Android Key Attestation plus Play Integrity). The server verifies, stores `devices.public_key`, marks the device `ACTIVE`, and marks the previous device `REVOKED` with its sessions revoked.
5. Probation for 24 h: outflow cap ≤ ₦20,000 (or tighter; consider ₦0 for transfers to new payees), no limit increases, no changes to phone, email or PIN.
6. Notify the old device (push, if its token is still valid), the email address and SMS: "Your account was activated on a new phone. If this wasn't you, tap here or call…" The link should freeze the account immediately (the admin freeze already exists in ADR 0010).

**Lost or stolen phone:** a web or USSD path, or support, that freezes the account without needing the phone. The NIBSS data shows insider abuse is a big part of social-engineering losses, so support staff must **not** be able to bind a device or reset a PIN alone. Use dual control with an audit entry (the hash-chained audit log in ADR 0010 fits this).

### 1.4 SIM swap specifically

- In April 2026 the CBN and NCC signed an MoU for **TIRMS** (Telecommunications Identity Risk Management System), which lets authorised organisations check whether a number was recently swapped, recycled or reassigned ([NCC consumer portal](https://consumer.ncc.gov.ng/articles/121-tirms-explained-safeguarding-your-telecom-identity-in-the-digital-age); [Technext, 2026](https://technext24.com/news/ncc-portal-that-curbs-sim-card-fraud-tirms/)). **Status uncertain:** one report says it was due in October 2026, and a secondary post says it missed that date ([Esiri Peters, Substack](https://esiripeters.substack.com/p/your-phone-number-is-the-key-to-your)). Verify before you design around it.
- MTN (Chenosis) and Airtel offer GSMA Open Gateway SIM-swap APIs commercially in some markets. MTN Nigeria wants banks to pay for the checks ([Techpoint Africa](https://techpoint.africa/insight/sim-swap-fraud-mtn-wants-payments/)). Coverage in Nigeria was not confirmed.
- **Design so you do not depend on it.** Never let SMS OTP alone bind a device or reset a credential. Always pair it with the password and liveness. Treat a phone-number change as a high-risk event with its own cooling-off.

---

## 2. Login vs transaction authorisation

### 2.1 Principles

- **Login** unlocks a session for reading (balance, history). **Authorisation** approves one specific money movement. Keep them separate: a stolen session alone must not move money.
- NIST 800-63B-4: biometrics "SHALL only be used as part of multi-factor authentication with a physical authenticator". A non-biometric alternative must always exist. Lock out after 5 consecutive biometric failures, or 10 with presentation-attack detection ([NIST 800-63B-4 §3.2.3](https://pages.nist.gov/800-63-4/sp800-63b.html)). On a phone, that physical authenticator is the device-bound key, so **biometric unlock of a hardware key** is a valid second factor. A local `LAContext.evaluatePolicy` / BiometricPrompt boolean is not.
- Throttling: no more than 100 consecutive failures before the authenticator is disabled (NIST upper bound) ([§3.2.2](https://pages.nist.gov/800-63-4/sp800-63b.html)). For a 6-digit transaction PIN, use much lower limits (for example 5 attempts, then a timed lock, then full re-enrollment). The CBN's card guidance uses a 3-attempt PIN block ([CBN Payments System Supervision](https://www.cbn.gov.ng/PaymentsSystem/index.html)).

### 2.2 Biometrics bound to keys (the core pattern)

**Android:** create the signing key in AndroidKeyStore with `setUserAuthenticationRequired(true)`, `setUserAuthenticationParameters(0, AUTH_BIOMETRIC_STRONG)` (auth-per-use), `setInvalidatedByBiometricEnrollment(true)`, and `setIsStrongBoxBacked(true)` where available. Pass the `Signature` object to `BiometricPrompt` as a `CryptoObject`. CodeQL flags keys without invalidation on enrollment because "an attacker can access this key by enrolling additional biometrics" ([CodeQL java-android-insecure-local-key-gen](https://codeql.github.com/codeql-query-help/java/java-android-insecure-local-key-gen)). OWASP MASTG demos show the CryptoObject pattern next to the insecure "boolean callback" anti-pattern ([MASTG-DEMO-0090](https://mas.owasp.org/MASTG/demos/android/MASVS-AUTH/MASTG-DEMO-0090/MASTG-DEMO-0090/), [MASTG-DEMO-0091](https://mas.owasp.org/MASTG/demos/android/MASVS-AUTH/MASTG-DEMO-0091/MASTG-DEMO-0091/)). Only Class 3 (BIOMETRIC_STRONG) can gate Keystore keys ([Android biometric guide](https://developer.android.com/training/sign-in/biometric-auth); [AOSP biometrics](https://source.android.com/docs/security/biometric)).

**iOS:** create a Secure Enclave P-256 key with `SecAccessControlCreateWithFlags(kSecAttrAccessibleWhenPasscodeSetThisDeviceOnly, [.privateKeyUsage, .biometryCurrentSet])`. `biometryCurrentSet` invalidates the key when Face ID or Touch ID enrollment changes ([Apple SecAccessControlCreateFlags](https://developer.apple.com/documentation/security/secaccesscontrolcreateflags); [Apple: Accessing keychain items with Face ID or Touch ID](https://developer.apple.com/documentation/localauthentication/accessing-keychain-items-with-face-id-or-touch-id); [Apple: Restricting keychain item accessibility](https://developer.apple.com/documentation/security/restricting-keychain-item-accessibility)). If biometric enrollment changes, the key is gone, so the user must go through the PIN plus re-enrollment path. That is intended: someone who learns the phone passcode cannot add their own face and start paying.

**Two keys, not one:**
- `device_key`: no user-presence requirement, unlocked while the device is unlocked. Signs routine API requests (proof of possession for the session). Used for silent token refresh.
- `txn_key`: biometric-gated, auth-per-use. Signs authorisation payloads only.
- Users without biometrics, or who decline them: the `txn_key` has no biometric gate (or use the `device_key`), and the server additionally requires the **transaction PIN**, sent over TLS inside the signed payload and verified server-side (Argon2id, as with passwords). The PIN alone never authorises. Possession of the key is always the other factor.

### 2.3 What to sign

The server issues a single-use challenge bound to `(user_id, device_id, action, expiry ≈ 60–120 s)`. The client signs `SHA-256(canonical_json({challenge, action, amount_kobo, currency, payee_id, payee_name_shown, idempotency_key, device_id, ts}))`. The server verifies the signature with the stored public key, confirms the challenge is unused and matches, and **re-derives** the amount and payee from the request body it is about to execute. That defeats "what you see is not what you sign" attacks by malware that alters the request after confirmation. Including `payee_name_shown` also gives you evidence in APP-fraud disputes that the customer saw the name.

### 2.4 Step-up matrix (suggested starting point)

| Action | Factor |
|---|---|
| Open app / view balance | `device_key`-backed session; optional app-lock (biometric or PIN) after idle |
| Transfer to an existing payee, below the per-transaction threshold | `txn_key` (biometric) **or** PIN |
| New payee, amount above threshold, withdrawal to a new bank account | `txn_key` **and** PIN (or biometric plus OTP); new-payee rules (§9) |
| Change PIN, password, phone or email; raise limits; opt in to instant payments | `txn_key` + PIN + OTP to the *existing* channel, then 24 h cooling-off on outflows |
| New device | Full enrollment flow (§1.3) |

---

## 3. Sessions, tokens, refresh, revocation, request signing

### 3.1 Current state (from ADR 0008)

One opaque 256-bit bearer token, stored as SHA-256 in `sessions`, **30-day TTL**, revoked on logout. This is a good base (revocable, nothing usable if the database leaks), but for a payments app it is too long-lived and **not bound to a device**. A stolen token, from a backup, a log, a proxy or malware, works from anywhere.

### 3.2 Guidance

- NIST 800-63B-4 AAL2: overall re-authentication timeout **SHOULD be ≤ 24 h**, inactivity timeout **SHOULD be ≤ 1 h**. After the inactivity timeout, a session secret plus one factor (for example biometric) can re-authenticate while the overall timeout is still running ([NIST 800-63B-4, Reauthentication / §5](https://pages.nist.gov/800-63-4/sp800-63b.html); [CSRC final, July 2025](https://csrc.nist.gov/pubs/sp/800/63/b/4/final)).

### 3.3 Recommendation

- **Access token:** opaque, 10–15 min TTL, kept in memory only. **Refresh token:** opaque, rotating on every use, with reuse detection (if an old refresh token is presented, revoke the whole family). Stored in the Keychain/Keystore with this-device-only accessibility. Absolute lifetime 24 h for money-moving capability. The read-only experience can stay signed in longer behind app-lock, if product wants that and compliance agrees.
- **Proof of possession:** the refresh call (and optionally every API call) carries a signature from the `device_key` over `(method, path, body-hash, timestamp, nonce)`. Tokens copied off the device then do not work without the key. This is DPoP-style ([RFC 9449](https://www.rfc-editor.org/rfc/rfc9449)) but can be simpler, since we control both ends. At minimum, sign refresh and all mutating calls.
- **Revocation triggers:** logout, binding a new device (revoke all of the old device's sessions), password, PIN or phone change, admin freeze, and attestation failure on a high-risk call.
- **"Log out everywhere"** comes for free with one active device. Still expose it.

---

## 4. Secure local storage

- **Store nothing sensitive you do not need.** No BVN or NIN on the device (the backend already keeps only `id_last4`). Cache the balance and history only if offline viewing is a product requirement, and then in an encrypted DB keyed from the Keystore/Keychain. Clear it on logout.
- **iOS:** Keychain with `kSecAttrAccessibleWhenPasscodeSetThisDeviceOnly` (or `…AfterFirstUnlockThisDeviceOnly` for refresh tokens needed by background refresh). Apple recommends `WhenPasscodeSetThisDeviceOnly` for "extremely sensitive data that you never want stored in iCloud" ([Apple](https://developer.apple.com/documentation/security/restricting-keychain-item-accessibility)). Requiring a device passcode is reasonable for a wallet. Detect when it is not set and refuse to enroll.
- **Android:** Keystore-wrapped AES-GCM keys for anything at rest. Note that **Jetpack `security-crypto` (EncryptedSharedPreferences, MasterKey) is deprecated** and no further versions will ship; Google points to using `KeyGenerator` with AndroidKeyStore directly ([Jetpack Security releases](https://developer.android.com/jetpack/androidx/releases/security); [EncryptedSharedPreferences reference](https://developer.android.com/reference/androidx/security/crypto/EncryptedSharedPreferences)). Use DataStore plus your own Keystore AEAD wrapper, or Tink.
- Set `android:allowBackup="false"` (or precise `dataExtractionRules`), and exclude token stores from iCloud backups.
- **Stack caveats:**
  - **React Native:** the official docs say AsyncStorage is "unencrypted" and must not hold tokens. Use `react-native-keychain` or `expo-secure-store`. The docs also warn against persisting Redux state and sending tokens to Sentry ([reactnative.dev/docs/security](https://reactnative.dev/docs/security)). Check that the library's Android backend is not the deprecated EncryptedSharedPreferences.
  - **Flutter:** `shared_preferences` is plaintext. `flutter_secure_storage` wraps Keychain/Keystore. Review its Android implementation against the deprecation above. Biometric-bound **signing** (CryptoObject, Secure Enclave keys) is not well covered by mainstream plugins in either cross-platform stack. Plan to write a small native module (Kotlin/Swift) for key generation, attestation and signing whichever stack you choose. That module is the security core and should be reviewed like `ledger/post.go`.

---

## 5. App and device integrity attestation; root/jailbreak; limits of RASP

### 5.1 iOS: App Attest

- Generate a Secure Enclave key per user per device, attest it with a server challenge of at least 16 bytes, and verify on the server. Then call `generateAssertion` over a hash of `{request, challenge}` "at sensitive moments". Check `isSupported` and degrade gracefully (the server "can no longer require assertions" for unsupported devices). Keys do not survive reinstall, migration or restore ([Apple: Establishing your app's integrity](https://developer.apple.com/documentation/devicecheck/establishing-your-app-s-integrity); [Apple: Validating apps that connect to your server](https://developer.apple.com/documentation/devicecheck/validating-apps-that-connect-to-your-server)).
- The server must track the **assertion counter** per key and reject non-increasing values. The first attestation's counter must be 0 ([Apple validation steps](https://developer.apple.com/documentation/devicecheck/validating-apps-that-connect-to-your-server); [Apple forum on counter reset](https://developer.apple.com/forums/thread/713639)). Go libraries exist (for example `github.com/bas-d/appattest`). Each is a new dependency and needs an ADR under AGENTS.md §8, or you implement CBOR/X.509 verification yourself, which is not trivial.
- Apple: if you already have millions of DAU, ramp up gradually ([Preparing to use App Attest](https://developer.apple.com/documentation/devicecheck/preparing-to-use-the-app-attest-service)).
- **Option:** the App Attest key can *be* the `device_key`, which saves a key. Its assertions are not biometric-gated, though, so you still need the separate `txn_key`.

### 5.2 Android: Play Integrity plus Key Attestation

- **Play Integrity standard requests:** bind a `requestHash` (hash of the request being protected) and verify on the server that `requestPackageName`, `requestHash` and timestamp freshness match. Check `appRecognitionVerdict == PLAY_RECOGNIZED` and `deviceRecognitionVerdict ⊇ MEETS_DEVICE_INTEGRITY`. Opt in to `MEETS_STRONG_INTEGRITY` (Android 13+: requires security patches in the last year), `recentDeviceActivity`, `appAccessRiskVerdict` and `playProtectVerdict` ([Play Integrity verdicts](https://developer.android.com/google/play/integrity/verdicts)).
- Google warns that **caching verdicts enables proxying**, recommends requesting close to the action, and recommends **observing verdicts before enforcing** ([Android Developers Blog, Oct 2025](https://android-developers.googleblog.com/2025/10/stronger-threat-detection-simpler.html); [Play Integrity overview](https://developer.android.com/google/play/integrity/overview)).
- **Nigeria-specific risk:** many low-cost and older Android devices may not pass `MEETS_DEVICE_INTEGRITY`, and sideloaded installs are `UNLICENSED`. No Nigerian pass-rate data was found. **Measure in report-only mode before deciding** what to block.
- **Device recall (beta)** stores 3 bits per device that survive reinstall and reset. Useful for "this device was used for fraud" ([Device recall](https://developer.android.com/google/play/integrity/device-recall)).
- **Key Attestation:** verify the certificate chain of the Keystore-generated key on the server, check the revocation status list, and check `attestationSecurityLevel` / `keyMintSecurityLevel` (TEE or StrongBox, not Software). **Google began signing with a new attestation root on 1 Feb 2026**, so trust both roots from the published JSON ([Android key attestation](https://developer.android.com/privacy-and-security/security-key-attestation); [Google Security Blog 2019](https://security.googleblog.com/2019/09/trust-but-verify-attestation-with.html)). This proves the transaction key is really hardware-backed. Play Integrity does not.

### 5.3 Root/jailbreak and RASP: realistic limits

- Client-side root or hook detection is bypassable (Frida, Magisk/Zygisk hiding). OWASP says such protections "can ultimately be bypassed, so they must never be used as a replacement for security controls" ([MASVS v1.2](https://www.scribd.com/document/522025372/OWASP-MASVS-v1-2-en)). Use them as **risk signals sent to the server**, not as client-side `exit()` gates.
- Policy: rooted or failed integrity means **allow view-only, block or limit money movement, and explain why**. A hard block at launch produces support load and one-star reviews from legitimate power users. Revisit once you have data.
- Buying RASP: these are binary-protection SDKs with real costs (build complexity, false positives, crashes on OEM ROMs, licence fees). Defer until fraud data shows client tampering is a loss driver. Server-verified attestation plus key binding covers most of the value.

---

## 6. TLS and certificate pinning

- **Baseline (must):** TLS 1.2+ (prefer 1.3), HSTS on any web surface, `cleartextTrafficPermitted="false"`, and no `user` CA trust in release builds. Since Android 7, apps ignore user-installed CAs unless they opt in ([Android Network Security Config](https://developer.android.com/privacy-and-security/security-config)). iOS ATS on with no exceptions.
- **Pinning trade-off:** it stops MITM from a mis-issued or rogue CA and makes casual traffic inspection harder. The risk is bricking every installed app if you rotate certificates wrongly. Android supports `<pin-set>` with an `expiration` and backup pins in Network Security Config ([Android docs](https://developer.android.com/privacy-and-security/security-config)). Pins are SPKI hashes ([OWASP MASTG Android network](https://mas.owasp.org/MASTG/Android/0x05g-Testing-Network-Communication)).
- **If you pin:** pin the SPKI of your **CA's intermediate or of 2–3 keys you control** (including an offline backup key), never the leaf certificate. Set an expiry so old app builds fail open rather than break. Keep a remote kill switch and a forced-upgrade path. Monitor pin-failure telemetry.
- **Recommendation for v1:** *should*, not *must*. Device-bound request signing (§3.3) and attestation reduce what a MITM gains: an attacker who can read traffic still cannot forge signed requests. If you can commit to the operational discipline, pin. If not, skip it rather than do it badly.
- **Stack caveats:**
  - **Flutter:** `dart:io` HttpClient uses its own BoringSSL stack on Android and **does not honour Network Security Config**. There is a long-standing open issue on SPKI pinning in `SecurityContext` (dart-lang/sdk#35981) ([pinned_http package notes](https://pub.dev/packages/pinned_http)). Options: route HTTP through `cronet_http` (Android) / `cupertino_http` (iOS) so platform config applies, or use a vetted SPKI-pinning package. This is a real reason to prefer platform HTTP stacks in Flutter.
  - **React Native:** `fetch` uses OkHttp/NSURLSession, so Network Security Config and ATS apply. iOS pinning needs TrustKit or a native module.

---

## 7. Android screen capture, overlay and accessibility-malware protections (and iOS equivalents)

| Control | What it does | Caveats | Source |
|---|---|---|---|
| `FLAG_SECURE` on sensitive windows | Blocks screenshots and casting; background thumbnails are blank | Does not reliably detect all screen recording. Android 11 and lower help "around 70% of the devices reliably" | [Android: Secure sensitive activities](https://developer.android.com/security/fraud-prevention/activities) |
| `HIDE_OVERLAY_WINDOWS` permission (Android 12+) | Hides third-party overlays over your app (tapjacking, "cloak and dagger") | Manifest permission only | same |
| `setFilterTouchesWhenObscured(true)` / `accessibilityDataSensitive` (Android 16) | Blocks non-`isAccessibilityTool` accessibility services from reading or acting on marked views. On Android 16, filterTouches also implies data-sensitivity | Android 16+ for the accessibility part. Older devices get touch filtering only. Revolut publicly backed the API as a replacement for its own custom defence | [Android Developers Blog, 11 Dec 2025](https://developer.android.com/blog/posts/enhancing-android-security-stop-malware-from-snooping-on-your-app-data) |
| Screen-recording callback (Android 15, `DETECT_SCREEN_RECORDING`) | Notified when your window is being recorded | Bypassable if recording starts first; scrcpy not detected; "not recommended as a first line of defense" | [Guardsquare](https://guardsquare.com/mobile-app-security-research-center/malware/screen-recording-callback) (third-party) |
| Play Integrity `appAccessRiskVerdict` | Server sees whether unknown apps are capturing, controlling or overlaying | Needs a Play-licensed install, API 23+. `CLOSE_UNKNOWN_ACCESS_RISK` remediation dialog | [Play Integrity verdicts](https://developer.android.com/google/play/integrity/verdicts) |
| Google in-call protection pilot | Warns when a banking app is opened during screen sharing with an unknown caller | Pilot started in the UK; not something you control | [Google Security Blog, May 2025](https://security.googleblog.com/2025/05/whats-new-in-android-security-privacy-2025.html) |
| iOS: `UIScreen.isCaptured` / `sceneCaptureState`, `userDidTakeScreenshotNotification`, privacy cover on `sceneWillResignActive` | Detect mirroring or recording and blur sensitive content; there is no screenshot *blocking* API | Forum reports of edge cases (Live Activities, iOS 26 false positives) | [Apple isCaptured](https://developer.apple.com/documentation/uikit/uiscreen/iscaptured); [Apple screenshot notification](https://developer.apple.com/documentation/uikit/uiapplication/userdidtakescreenshotnotification); [Apple forum 801056](https://developer.apple.com/forums/thread/801056) |

**Recommendation:** apply all the Android flags to login, PIN entry, transfer confirmation, card or account detail screens and statements. Use a **custom in-app PIN keypad** (not the system IME) for the transaction PIN. Randomising the layout is optional and hurts accessibility, so do not randomise by default. **Stack caveat:** Flutter and RN draw into a single native view or window, so per-view `accessibilityDataSensitive` may need to go on the hosting view, or `FLAG_SECURE` set per route through a platform channel. Verify on device during the prototype.

---

## 8. Clipboard and notification leakage

- **Clipboard:** do not offer "copy" for PINs or OTPs. For account numbers you *want* to be copyable, set `ClipDescription.EXTRA_IS_SENSITIVE` (API 33+). It is only a hint to hide the preview, not access control. Android 13+ clears the clipboard automatically after a while ([Android: Secure clipboard handling](https://developer.android.com/privacy-and-security/risks/secure-clipboard-handling)). On iOS, use `UIPasteboard` with `expirationDate` / `localOnly` for anything sensitive. Disable autocorrect and keyboard learning on PIN fields (`textContentType = .oneTimeCode` only for OTP; `secureTextEntry`).
- **Notifications:** lock screens and paired wearables show content, and malware with notification-listener access reads it. For OTPs and credit alerts, show **no full amounts, balances, account numbers or OTPs** on the lock screen. Use Android `VISIBILITY_PRIVATE` with a redacted `publicVersion`. See §10.
- **SMS OTP autofill:** use the SMS Retriever / User Consent API (Android) and `oneTimeCode` (iOS) so users never need SMS-read permission and phishing pages cannot easily harvest codes. Put the app hash in the SMS.

---

## 9. Authorised-push-payment (APP) and social-engineering fraud

**Evidence:** social engineering is the top fraud category in Nigeria by volume and loss (§0). In the UK, Monzo reports payment blocks were "60–70% effective" against purchase scams, but 1 in 6 blocked customers called in to push the payment through anyway. Its warning screens "prevented 55% more fraud" in 2024 ([Monzo community update](https://community.monzo.com/t/an-update-on-our-work-to-prevent-purchase-scams/166103); [Monzo blog](https://monzo.com/blog/take-five-stop-challenge-protect)). Revolut reports AI-based scam interventions on card payments cut investment-scam card losses by 30% ([Revolut news, 2024](https://www.revolut.com/news/revolut_launches_ai_feature_to_protect_customers_from_card_scams_and_break_the_scammers_spell/)). These are company claims, not audited figures.

**Recommendations:**
1. **Confirmation of payee:** always resolve and display the payee's verified name (NIP name enquiry for bank accounts; KYC'd legal name, masked as needed, for wallet `@handles`) **before** the amount is confirmed, and include it in the signed payload (§2.3). Warn when the name differs from what the user typed or saved.
2. **New-payee cooling-off:** the first transfer to a new payee is capped (for example ₦20–50k) or held for N minutes, with a cancel option. The limit relaxes after a successful history.
3. **Contextual scam warnings,** triggered by rules: new payee + large amount, a "buying something / investment / someone asked you to pay" purpose, or a transfer soon after a login or device change. Ask the purpose in plain language and show a scenario-specific warning. Do not show the same warning every time, because users learn to tap through it (Monzo notes that customers who already saw a warning may not need another ([Monzo engineering](https://monzo.com/blog/build-a-reactive-fraud-prevention-platform))).
4. **Velocity limits:** per hour and day, per new payee, per device, plus the KYC tier daily limits already enforced by `kyc.Gate`. Extend the `Gate` interface with these (ADR 0009 anticipates "per-transaction limits, velocity checks").
5. **Mule controls on inflows:** CBN requires monitoring inflows as well as outflows **[secondary]**. New accounts that receive many inbound transfers and quickly cash out are the classic mule pattern. The 24-hour inflow cap for new accounts helps.
6. **Panic or kill switch** in the app and over USSD/web, and a 24/7 fraud line. Fast freeze plus the outbox-driven recall workflow.
7. **During an active call:** optionally detect an active phone call (Android `TelephonyManager` call state needs a permission, so weigh it carefully) or screen sharing, and add friction.

---

## 10. Secure push notifications

- Push channels (APNs/FCM) are delivery only. Never put OTPs, full balances, BVN/NIN or account numbers in payloads. Google and Apple, and anything with notification-listener access, can see them.
- Pattern A (simple, recommended for v1): a generic payload `{type: "txn", id}`. The app fetches details over the authenticated API when opened. Lock-screen text stays generic ("Money received").
- Pattern B (richer, later): encrypt the payload to a per-device public key and decrypt it in an iOS Notification Service Extension or an Android FCM data-message handler, so the notification shows "₦5,000 from Ada" without plaintext passing through Apple or Google. The extension needs Keychain access-group sharing.
- **Never** accept actions from a notification tap without the normal authorisation (a deep link to the confirmation screen, not a "Approve" action button that executes directly).
- Rotate and revoke push tokens with the device binding. A revoked device must stop receiving notifications.

---

## 11. Updates and forced upgrade

- A server-driven **minimum supported version** checked on launch and returned on every API response (for example an `X-Min-App-Version` header, and a 426-style error code when the client is below it). This is your kill switch for a vulnerable build.
- Android: Play In-App Updates **immediate** flow for critical updates, using `inAppUpdatePriority` 0–5 set per release through the Play Developer API. Use the flexible flow for the rest ([Android in-app updates](https://developer.android.com/guide/playcore/in-app-updates/kotlin-java)).
- iOS: no equivalent API. Use the server min-version check with a blocking screen that links to the App Store.
- Avoid code-push / OTA JS bundle updates (CodePush, Expo Updates, Shorebird) for security-relevant code unless the bundles are signed and verified. They bypass store review and add a supply-chain path. If you use them, enable code signing and treat the update server as production-critical.

---

## 12. Logging and PII on device

- Apply the backend rule (AGENTS.md §4.4) to the client: no PAN, BVN, NIN, full phone numbers, tokens, PINs or OTPs in logs, analytics events, crash reports or breadcrumbs. Strip `Authorization` headers from network logging interceptors. Compile verbose logging out of release builds (R8 `-assumenosideeffects` for `Log.*`; Swift `#if DEBUG`; `debugPrint` / `console.log` stripping in Flutter/RN).
- Crash/analytics SDKs (Sentry, Crashlytics, Firebase Analytics): configure scrubbing; disable screenshots and session replay on sensitive screens, or entirely. The RN docs call out tokens leaking to Sentry ([reactnative.dev](https://reactnative.dev/docs/security)).
- **NDPA/GAID:** the GAID took effect 19 Sep 2025 and replaced the NDPR ([DLA Piper, Jun 2025](https://privacymatters.dlapiper.com/2025/06/nigeria-ndpc-issues-gaid-key-compliance-insights/); [Afriwise](https://www.afriwise.com/blog/the-nigeria-data-protection-act-general-application-and-implementation-directive-2025-becomes-effective-today)). Breach notification to NDPC is within **72 hours** (NDPA s.40(2)), and high-risk breaches must be communicated to data subjects ([Afriwise](https://www.afriwise.com/blog/data-breaches-compliance-obligations-under-the-nigerian-data-protection-act-2023); [KPMG review](https://assets.kpmg.com/content/dam/kpmg/ng/pdf/nigeria-data-protection-act2023_kpmg-review.pdf)). A wallet provider is very likely a "data controller of major importance" (registration and audit duties). Confirm with counsel. Mobile implications: data minimisation, consent records for any optional data (contacts for P2P discovery, location), a DPIA for liveness/biometric processing, and a documented list of every SDK that receives personal data.
- **Contacts upload for "find friends":** hash-matching phone numbers is weak (the number space is small). If you build it, do it on demand and with explicit consent, and do not store uploaded address books.

---

## 13. Supply chain: SDK vetting and SBOM

- **Insider and vendor risk is real:** Block disclosed that a former employee downloaded Cash App reports covering 8.2M current and former customers after leaving ([TechCrunch, 5 Apr 2022](https://techcrunch.com/2022/04/05/block-cash-app-data-breach/)). NIBSS calls insider abuse "the greatest threat" within social engineering (§0). Least-privilege admin tooling and fast access revocation matter as much as the app.
- **SDK policy:** every third-party SDK in the app gets a short review covering maintainer, licence, last release, permissions and data it collects, network endpoints, and whether it can be loaded lazily or kept off sensitive screens. This mirrors AGENTS.md §8 for Go deps. Keep the number small: every analytics, attribution or chat SDK runs inside your process with your permissions.
- **Apple:** listed "commonly used" SDKs must ship privacy manifests and signatures; enforced for submissions from 12 Feb 2025 ([Apple third-party SDK requirements](https://developer.apple.com/support/third-party-SDK-requirements); [Apple privacy manifest docs](https://developer.apple.com/documentation/bundleresources/privacy-manifest-files)). Flutter and several Flutter plugins are on that list.
- **SBOM:** generate CycloneDX or SPDX in CI for the app (Gradle/CocoaPods/SPM/pub/npm lockfiles) and the Go server, and scan with OSV-Scanner / `govulncheck`. Pin dependency versions and commit lockfiles. Watch Google Play SDK Index / Play Console warnings for vulnerable SDK versions (not verified in this research; check the Console).

---

## 14. Release hardening

- **Android:** use Play App Signing. Google holds the app signing key and you hold an **upload key**, which can be reset if lost or compromised without affecting users ([Play Console help: upload key reset](https://support.google.com/googleplay/android-developer/answer/9842756); [Android: Sign your app](https://developer.android.com/studio/publish/app-signing)). Register the *Google-held* signing certificate fingerprint with Play Integrity, Firebase, etc. Enable R8 minification and obfuscation. Set `debuggable=false` and keep `exported` components to a minimum. Validate deep-link and intent input. Use App Links (verified) rather than custom schemes for anything auth-related.
- **iOS:** strip debug symbols from the shipped binary (upload dSYMs privately), no `get-task-allow` in release, Universal Links for auth flows, ATS on.
- **Flutter:** `--obfuscate --split-debug-info` for release builds. **RN:** Hermes bytecode is not real obfuscation. Do not ship secrets in the JS bundle.
- **No secrets in the app:** no Paystack secret key, Smile ID key or any server credential in the binary. The Paystack *public* key only, if you use the client SDK, and preferably initialise transactions on the server and open the authorisation URL.
- CI signing: keep signing keys in CI secret storage or an HSM/KMS, use protected branches, and require two-person approval for release.

---

## 15. Pen-test and verification target

- **Target profile:** **MAS-L2** across STORAGE, CRYPTO, AUTH, NETWORK, PLATFORM, CODE and PRIVACY, plus **selected MAS-R** controls (attestation, anti-hooking signals, obfuscation) ([OWASP MAS](https://mas.owasp.org/MASVS/); [MASVS v2 release notes](https://github.com/OWASP/owasp-masvs/releases)). The L1 vs L2 difference is concrete: for MASVS-STORAGE-1, unencrypted data in app-internal storage is acceptable at L1 but L2 requires data protection.
- **Timing:** threat model at design time (now). Run MASTG self-checks with MobSF and Frida in CI or pre-release. Do an **external mobile + API pen test before public launch** and after major auth or payment changes, then at least annually. Scope the API (IDOR on `payments/{id}`, idempotency abuse, challenge replay, signature bypass), not only the app binary.
- **CBN cyber framework:** the 2024 Risk-Based Cybersecurity Framework covers DMBs and Payment Service Banks. Whether non-bank PSP/PSSP licensees are covered by it or by the 2018 framework is **unclear** from public sources. Partner banks may flow it down contractually ([CBN 2024 framework PDF](https://cbn.gov.ng/Out/2024/BSD/CBN%20Risk-Based%20Cybersecurity%20Framework%20for%20DMBs%20and%20PSBs_2024.pdf); [Mondaq on OFI framework](https://www.mondaq.com/nigeria/security/1210436/regulatory-update-cybersecurity-framework-and-guidelines-for-financial-institutions-in-nigeria)). Ask counsel which applies to your licence. They typically require periodic VAPT.
- **PCI DSS:** out of scope *if* card data never touches your app or servers (Paystack hosted checkout or SDK tokenisation). Keep it that way. Never build a native card-entry form that posts PANs to your API.

---

## 16. Backend changes this implies

Each item below touches auth, payments or schema and needs an ADR and human review under AGENTS.md §5.4 / §6.

1. **`devices` table** (new migration, e.g. `0009_devices.sql`): `id`, `user_id`, `platform` (`ios`/`android`), `status` (`PENDING`/`ACTIVE`/`REVOKED`), `device_pubkey` (SPKI, for request signing), `txn_pubkey` (biometric-gated key), `key_security_level` (`SE`/`StrongBox`/`TEE`/`Software`), `attest_key_id` (App Attest) and `attest_counter`, `attestation_verdict` (jsonb, last summary), `app_version`, `os_version`, `push_token`, `activated_at`, `probation_until`, `revoked_at`, `revoked_reason`, `created_at`. Partial unique index `(user_id) WHERE status='ACTIVE'` enforces the CBN one-device rule in the database.
2. **Device enrollment endpoints:** `POST /v1/devices/challenge` → `POST /v1/devices/enroll` (attestation objects, public keys, OTP proof, liveness reference). This atomically revokes the previous device and its sessions, sets `probation_until = now()+24h`, writes an audit entry, and inserts outbox events (`device.bound`, `device.revoked`) that drive notifications to the old channels.
3. **Attestation verification service** (`internal/attest`): App Attest CBOR/X.509 verification with counter tracking, and Play Integrity token decode (server-to-server call to Google's `decodeIntegrityToken`) plus Android Key Attestation chain and revocation-list checks (both Google roots). New dependencies need ADRs; the Google API call is a new external service (AGENTS.md §5.4).
4. **Sessions rework (supersedes part of ADR 0008):** add `device_id` to `sessions`; split into access tokens (≈15 min) and rotating refresh tokens with `family_id` and reuse detection; absolute 24 h money-moving lifetime; inactivity timeout; revoke-all-for-device.
5. **Request signing middleware:** verify `X-Device-Signature` over method, path, body hash, timestamp and nonce for refresh and all mutating routes. Keep a nonce cache (Postgres table with TTL, or an in-process LRU per instance with short skew windows).
6. **Transaction authorisation challenges:** a `txn_challenges` table (`id`, `user_id`, `device_id`, `action`, `payload_hash`, `expires_at`, `used_at`). `POST /v1/transfers` and `/v1/withdrawals` require `challenge_id` + `signature` (+ `pin` when required). The service verifies before the idempotency/gate path moves money. Interaction with idempotency replays must be specified (a replay with the same key returns the original result without a new challenge).
7. **Transaction PIN:** `users.txn_pin_hash` (Argon2id), `pin_failed_count`, `pin_locked_until`. Endpoints to set and change the PIN (with step-up). Never logged.
8. **Gate extensions (ADR 0009 seam):** device probation cap (₦20,000 outflow in the first 24 h; inflow too for new accounts), new-payee cap and cooldown, velocity counters, attestation-risk-based limits, instant-payment opt-out flag, user-set limits.
9. **Payees:** a `payees` table (`user_id`, `counterparty`, `resolved_name`, `first_paid_at`, `created_at`) to drive new-payee logic, plus a name-resolution endpoint (`GET /v1/payees/resolve?handle=` / bank account via Paystack's resolve-account or NIP name enquiry) whose response is echoed in the signed payload.
10. **Risk events and fraud monitoring:** a `risk_events` table (attestation failures, root signals, app-access-risk, SIM-swap hits, new device, PIN failures) feeding rules. Inflow monitoring on new accounts. A BVN watch-list hold (up to 24 h) if the CBN addendum applies to you.
11. **Min app version:** config plus middleware returning `upgrade_required` with an `X-Min-App-Version` header.
12. **Push:** store push tokens per device, never per user. Generic payloads, or encrypted payloads to a per-device key.
13. **Self-service freeze:** `POST /v1/me/freeze` (low friction, no step-up needed to *lock*) and an unauthenticated web/USSD path that verifies identity before freezing. Unfreeze requires full step-up.
14. **OpenAPI updates** for all of the above (AGENTS.md §11).

---

## 17. Open decisions for the product owner

1. **Licence and scope:** which CBN licence does this product operate under (PSSP, MMO, or a wallet through a partner bank)? This decides whether the March 2026 instant-payment circular, the BVN watch-list addendum and the 2024 cyber framework bind you directly. *Needs counsel, and needs the circular PDF read.*
2. **New-device probation limits:** use the CBN ceiling (₦20,000 for 24 h) or something stricter (for example ₦0 to new payees during probation)? Should new *accounts* also get the inflow cap (CBN text suggests yes **[secondary]**)?
3. **Re-activation identity proof:** is selfie liveness against BVN/NIN photo mandatory on every device change, accepting the cost per check and drop-off on low-end cameras, or only above a risk score? CBN wording suggests liveness is expected for online reactivation **[secondary]**.
4. **Biometrics vs PIN:** is biometric alone enough for small transfers to known payees, or is the PIN always required? Where is the amount threshold for PIN plus biometric?
5. **Attestation enforcement policy:** what happens on rooted, uncertified or sideloaded devices: block, view-only, or lower limits? (Recommendation: view-only plus low limits after a report-only period.) What is the policy for Huawei/HarmonyOS or other devices without Google Play services, which cannot do Play Integrity?
6. **Session length:** how long can a user stay "signed in" for read-only viewing behind app-lock (7 days? 30?) given the 24 h re-auth guidance for money movement?
7. **Certificate pinning:** pin (with the ops burden of key management, a kill switch and expiry) or not in v1?
8. **SIM-swap checks:** budget for telco SIM-swap API fees (MTN wants payment) and/or wait for TIRMS?
9. **New-payee cooling-off:** a hard hold (for example 30 min or 4 h on the first transfer above X) or a soft cap? How much friction will the growth team accept?
10. **Stack choice:** given the need for a native security module either way, plus Flutter's TLS caveat, is the team comfortable writing roughly 1–2k lines of Kotlin and Swift for keys, attestation, signing and secure windows? (This leans toward native, or RN with native modules, but it is not decisive.)
11. **Analytics and session-replay SDKs:** which, if any, are allowed? Every one adds NDPA processor obligations and a leak path.
12. **Contacts sync for P2P discovery:** build it or not, given NDPA consent and hashing weaknesses?
13. **Pen-test budget and timing:** an external MASVS-L2 test before launch is recommended. Who will do it, and when?
14. **Support desk powers:** which agent actions (device unbind, PIN reset, limit raise) need dual control, given that insider abuse leads the Nigerian fraud data?

---

## Appendix: uncertainty log

- CBN March 2026 circulars: confirmed only through law-firm, press and newsletter summaries. Exact wording, reference numbers and scope for non-bank PSPs are **not verified**. The ₦20,000 cap is described inconsistently (outflow-only for existing customers vs a general "withdrawal limit").
- The 2020 CBN Guidelines on Operations of Electronic Payment Channels may contain mobile 2FA requirements; the relevant clauses were not retrieved ([CBN PDF](https://www.cbn.gov.ng/Out/2020/CCD/Reviewed%20and%20Approved%20Guidelines%20on%20Operations%20of%20Electronic%20Payment%20Channels%20in%20Nigeria%202020.pdf)).
- TIRMS live status as of Dec 2026: unknown.
- NIBSS 2025 fraud figures come from press coverage of a forum presentation, not a published NIBSS report.
- Play Integrity pass rates on the Nigerian device base: no data found. Measure it.
- Android 15 screen-recording callback details come from third-party write-ups. The official reference was not retrieved.
- Google Play SDK Index vulnerable-SDK warnings: not verified.
