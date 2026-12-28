# Mobile client stack for the NGN wallet: research

Status: research input, not a decision. Prepared 2026-12-26.
Scope: choose the client technology for a consumer wallet / P2P payments app (Nigeria, Android-heavy, many low-end devices), built and run by the existing 3-engineer Go team.

Conventions in this document:
- Every factual claim carries a source URL and the date it was accessed (all accessed 2026-12-26 unless noted).
- **[UNVERIFIED]** marks claims taken from secondary sources that I could not confirm against a primary source.
- **[OPINION]** marks my judgement, not a sourced fact.

---

## 1. Summary and recommendation

**Recommendation [OPINION]: Flutter for the app, with a small amount of hand-written Kotlin and Swift for the security primitives (hardware-bound biometric keys, attestation, screen-capture blocking).** Do not adopt over-the-air code push in v1.

Why, in short:

1. **One codebase, one language, for a 3-person team with no mobile specialist.** Flutter and React Native both give this; KMP + Compose Multiplatform gives it too but expects Kotlin/Gradle/Xcode fluency; fully native means two apps and two languages, which a 3-person Go team cannot staff alongside the backend.
2. **Dart is the shortest step from Go of the cross-platform options** [OPINION]: statically typed, AOT-compiled to native code, a single official package manager (pub.dev) with verified publishers, and a first-party toolchain (`flutter test`, `integration_test`, DevTools). React Native brings the npm dependency tree, Metro/Babel, and two native build systems on top of JS/TS.
3. **Paystack ships an official Flutter SDK** (published by the verified `paystack.com` publisher on pub.dev), plus native Android and iOS SDKs. There is **no official React Native SDK**; only community wrappers exist. Caveat: the Flutter SDK is an early pre-release (`0.0.1-alpha.2`), so plan around it (see Risks).
4. **Credible fintech precedent at scale:** Nubank (100M+ customers) and Crédit Agricole Bank Polska publicly use Flutter.
5. **The security requirements do not favour a cross-platform framework anyway.** The best-practice primitives (BiometricPrompt + CryptoObject over a Keystore/StrongBox key, Secure Enclave keys with `.biometryCurrentSet`, Play Integrity standard requests with `requestHash`, App Attest assertions, `FLAG_SECURE`) are platform APIs. In every cross-platform option the robust approach is to own ~a few hundred lines of Kotlin/Swift behind a narrow interface rather than trust a random plugin. Flutter's platform channels / Pigeon make that seam straightforward.

**Runner-up: Kotlin Multiplatform, Android-first** (native Jetpack Compose UI on Android, shared Kotlin logic, iOS later with SwiftUI or Compose Multiplatform). Choose this instead if the product owner says iOS is not needed for 12+ months, or if the team can hire one experienced Android engineer. It gives the best low-end Android performance and zero-friction access to Keystore/BiometricPrompt/Play Integrity, at the cost of a steeper learning curve (Gradle, Android lifecycle) and a later, costlier iOS story.

**Not recommended for this team:** React Native/Expo (viable technically; weaker fit given no official Paystack SDK, App Integrity module still alpha, JS supply-chain surface, and no team JS background is known) and fully native ×2 (best quality, wrong headcount).

The recommendation flips if: iOS is out of scope (→ KMP/native Android), or the team already has strong TypeScript/React skills (→ React Native with Expo becomes roughly equal).

---

## 2. Comparison table

Ratings are [OPINION] summaries of the per-option sections below. "Low-end Android" is unbenchmarked for this app; see §8.

| Criterion | Flutter | React Native (New Arch + Expo) | KMP + Compose Multiplatform | Native (Kotlin + Swift) |
|---|---|---|---|---|
| Maturity | Stable, large; current stable 3.50 (Nov 2026) [UNVERIFIED version] | Stable; New Architecture mandatory since 0.82 (Oct 2025) | KMP core stable since Nov 2023; CMP iOS stable since 1.8.0 (May 2025) | Most mature |
| Codebases / languages | 1 / Dart (+ thin Kotlin/Swift) | 1 / TypeScript (+ thin Kotlin/Swift) | 1 shared logic (+ shared UI optional) / Kotlin (+ Swift) | 2 / Kotlin + Swift |
| Low-end Android perf | Good; ships its own engine (size overhead); Impeller only on API 29+ with Vulkan, OpenGL fallback below | Good with Hermes; JS runtime overhead | Android UI is native Compose: best of the cross-platform options | Best |
| APK size overhead | Engine adds several MB (measure with `--analyze-size`) | Hermes + RN runtime adds several MB | Minimal on Android | Minimal |
| Keystore / StrongBox / BiometricPrompt+CryptoObject | Via plugins of mixed quality, or own platform-channel code (recommended) | Via `expo-secure-store` (no CryptoObject signing API) or own native module | Direct, in Kotlin | Direct |
| Secure Enclave / App Attest | Own Swift code or community plugins | `@expo/app-integrity` (alpha) or own Swift | Swift / Kotlin-Native interop | Direct |
| Play Integrity | Community plugins or own Kotlin | `@expo/app-integrity` (alpha, official Expo) | Direct | Direct |
| FLAG_SECURE / RASP | A few lines in MainActivity; freeRASP has a Flutter SDK | freeRASP RN SDK; own native module | Direct; freeRASP has a KMP SDK | Direct |
| OTA code updates | Shorebird (third-party, paid tiers; Dart only) | EAS Update (JS only; code signing on paid plans) | None for native code (Cash App's Zipline is niche) | None |
| Paystack SDK | **Official** Flutter SDK (alpha) | **None official**; community wrappers | Use official Android + iOS SDKs | Official Android + iOS SDKs |
| Testing | `flutter test`, widget tests, golden tests, `integration_test` | Jest, RNTL, Detox / Maestro | JUnit/Compose tests, XCTest | Espresso/Compose tests, XCTest |
| CI/CD | Codemagic, Bitrise, GH Actions + fastlane; Shorebird | EAS Build/Submit (hosted), or fastlane | Gradle + Xcode + fastlane | Gradle + Xcode + fastlane |
| Hiring (Nigeria) | Large pool [UNVERIFIED, no survey data] | Large pool [UNVERIFIED] | Smaller KMP pool; large Android/Kotlin pool | Large Android, smaller iOS |
| Go-engineer learning curve | Moderate (Dart, widgets, state mgmt) | Moderate-high (TS, React, npm, Metro, 2 native builds) | High (Kotlin, Gradle, Android lifecycle, Xcode) | Highest (two of everything) |
| Notable fintechs (public) | Nubank, Crédit Agricole Bank Polska | Coinbase | Cash App (shared logic) | Most incumbents |

---

## 3. Flutter

**Maturity.** Impeller is the default renderer on iOS and on Android API 29+ since Flutter 3.27; devices below API 29 or without Vulkan fall back to the legacy OpenGL renderer ([docs.flutter.dev/perf/impeller](https://docs.flutter.dev/perf/impeller), accessed 2026-12-26). Latest stable listed as 3.50.0 on 11 Nov 2026 ([Wikipedia](https://en.wikipedia.org/wiki/Flutter_(software)), [UNVERIFIED] against flutter.dev release notes). Secondary sources claim Skia was removed for Android 10+ in 3.44 (May 2026) [UNVERIFIED].

**Low-end Android.** Flutter ships its engine with the app, so there is a fixed size overhead; measure with `flutter build apk --analyze-size --target-platform=android-arm64` ([docs.flutter.dev/perf/app-size](https://docs.flutter.dev/perf/app-size); [DevTools app size](https://docs.flutter.dev/tools/devtools/app-size)). `--split-debug-info` reduces code size ([same](https://docs.flutter.dev/perf/app-size)). Play delivers per-ABI splits automatically from an App Bundle. The low-end concern for Nigeria is that many cheap devices are pre-API-29 or lack good Vulkan drivers, so they hit the OpenGL fallback path; no trustworthy public benchmark for this exists (see §8).

**Security APIs.**
- Secure storage: `flutter_secure_storage` v10 moved off the deprecated Jetpack Security `EncryptedSharedPreferences` to its own cipher implementations with automatic migration; v11 removes the old path, so upgrade via v10 ([pub.dev changelog](https://pub.dev/packages/flutter_secure_storage/changelog)). Good for storing the session token; not sufficient on its own for biometric binding.
- Biometric key binding: the official `local_auth` plugin performs a boolean biometric check and does not expose CryptoObject ([pub.dev local_auth docs](https://pub.dev/documentation/local_auth/latest/)). Several community plugins do proper hardware key binding (BiometricPrompt + CryptoObject on Android, Secure Enclave signing on iOS), e.g. `biometric_signature`, `biometric_security` ([pub.dev](https://pub.dev/packages/biometric_security)), but their maintenance and audit status is unknown. **Recommendation [OPINION]: write this yourself** in Kotlin/Swift behind a Pigeon-generated interface (~200–400 LOC per platform), or fork and vendor a small plugin you have read end to end.
- Play Integrity / App Attest: no first-party Flutter plugin found; community plugins exist [UNVERIFIED quality]. Same recommendation: thin own native code.
- FLAG_SECURE: one call (`window.setFlags(FLAG_SECURE, FLAG_SECURE)`) in `MainActivity` (no plugin needed). freeRASP (Talsec) has a Flutter SDK with root/hook/emulator detection and screenshot/recording blocking on Android and iOS ([GitHub Free-RASP-Flutter](https://github.com/talsec/Free-RASP-Flutter); [pub.dev changelog](https://pub.dev/packages/freerasp/changelog)).

**OTA.** Shorebird provides Dart-only code push; iOS support has been stable since Shorebird 1.0; patches cannot change native code or the Flutter version ([Shorebird 1.0 blog](https://shorebird.dev/blog/1.0); [Shorebird FAQ](https://docs.shorebird.dev/code-push/faq/)). Shorebird asserts store compliance citing Apple DPLA §3.3.1(B); that is the vendor's claim, not Apple's ([shorebird.dev/product/code-push](https://shorebird.dev/product/code-push)). See §7.

**Paystack.** Official `paystack_flutter_sdk`, verified publisher `paystack.com`, Android and iOS, latest `0.0.1-alpha.2` published about 21 months before access ([pub.dev](https://pub.dev/packages/paystack_flutter_sdk), accessed 2026-12-26). Usage: `initialize(publicKey, …)` then `launch(accessCode)`; the access code comes from a server-side Initialize Transaction call ([Paystack Flutter docs](https://paystack.com/docs/developer-tools/flutter-sdk/)). Paystack docs list Flutter >= 3.0.0, Android minSdk 23, iOS 13; pub.dev lists a different Flutter floor, and the app must use `FlutterFragmentActivity` ([Paystack v2 docs](https://paystack.com/docs/v2/developer-tools/mobile-sdks/flutter)). Note: the alpha status and lack of recent releases is a real risk.

**Testing.** Unit, widget, golden and `integration_test` are first-party. Maestro also works for black-box E2E [OPINION].

**CI/CD.** fastlane, Codemagic, Bitrise, GitHub Actions all support Flutter [OPINION, common knowledge; not separately cited].

**Fintechs (public statements only).** Nubank: chose Flutter in 2019 and has scaled it to 100M+ users; reported that non-mobile engineers became productive within weeks, and noted pain integrating legacy native parts ([building.nubank.com/scaling-with-flutter](https://building.nubank.com/scaling-with-flutter/); [Very Good Ventures](https://verygood.ventures/blog/building-for-100m-users-nubanks-flutter-journey/)). Crédit Agricole Bank Polska's CA24 Mobile is on the official Flutter showcase ([flutter.dev/showcase/credit-agricole](https://flutter.io/showcase/credit-agricole/)). Tide is cited by an agency blog only [UNVERIFIED].

**Learning curve for Go engineers [OPINION].** Moderate. Dart's sound null safety, AOT, and `async/await` are easy. The hard parts are the widget tree, choosing one state-management approach (pick one, e.g. Riverpod or BLoC, and stop), and the native build tooling you still touch for signing and the security seam.

---

## 4. React Native (New Architecture, Expo)

**Maturity.** New Architecture became default in 0.76 (Oct 2024) and the only option in 0.82 (Oct 2025); legacy opt-out flags are ignored ([reactnative.dev 0.82 blog](https://reactnative.dev/blog/2025/10/08/react-native-0.82)). Claims that 0.84 removed legacy code and made Hermes V1 default are [UNVERIFIED].

**Low-end Android.** Hermes precompiles JS to bytecode; there is still a JS runtime and RN core in the APK. No reliable low-end benchmark found (§8). Expo documents app-size measurement ([docs.expo.dev/distribution/app-size](https://docs.expo.dev/distribution/app-size)).

**Security APIs.**
- `expo-secure-store`: Keychain / Keystore-backed; `requireAuthentication` gates reads behind biometrics, keys are invalidated when biometric enrolment changes, `getItemAsync` returns `null` (not an error) when invalidated ([docs.expo.dev SecureStore](https://docs.expo.dev/versions/latest/sdk/securestore/)). It gates a stored secret; it does not give you a signing key whose signature the server can verify. For server-verifiable biometric signing you write a native module.
- `@expo/app-integrity`: official Expo module wrapping Play Integrity (standard request) and App Attest; documented as **alpha with frequent breaking changes** ([docs.expo.dev app-integrity](https://docs.expo.dev/versions/latest/sdk/app-integrity/); [Expo blog](https://expo.dev/blog/expo-app-integrity)).
- freeRASP has an RN SDK including `blockScreenCapture` ([GitHub Free-RASP-ReactNative](https://www.github.com/talsec/Free-RASP-ReactNative); [changelog](https://cdn.jsdelivr.net/npm/freerasp-react-native@4.5.2/CHANGELOG.md)).

**OTA.** EAS Update replaces the JS bundle and assets; native changes need a store release ([Expo OTA article](https://expo.dev/articles/updates-and-rollouts/over-the-air-updates)). End-to-end code signing exists but **requires EAS Production or Enterprise plans** ([docs.expo.dev/eas-update/code-signing](https://docs.expo.dev/eas-update/code-signing/)). Apple guideline 2.5.2 forbids downloaded code that "introduces or changes features or functionality"; apps have received 2.5.2 rejections ([Expo forums](https://forums.expo.dev/t/app-store-rejection-remote-code-updates-guideline-2-5-2/25851/2); [Bitrise on OTA policy](https://bitrise.io/blog/post/what-app-stores-allow-with-ota-updates-apple-and-google-policy-explained)).

**Paystack.** No official RN SDK. `react-native-paystack` is a community wrapper (Arttitude 360) around the native SDKs; maintenance unclear ([npm](https://www.npmjs.com/package/react-native-paystack)). Alternatives: write a native module around Paystack's official Android/iOS SDKs, or use Paystack Checkout in a WebView ([Paystack guide](https://paystack.com/docs/guides/using_the_paystack_checkout_in_a_mobile_webview/)).

**Testing / CI.** Jest + React Native Testing Library; Detox or Maestro for E2E; EAS Build/Submit is a hosted build service that removes most local Xcode/Gradle work [OPINION, common knowledge].

**Fintechs.** Coinbase moved its iOS and Android apps fully to React Native as of January 2021 ([Coinbase blog](https://www.coinbase.com/blog/announcing-coinbases-successful-transition-to-react-native)) and published performance work ([Coinbase blog](https://www.coinbase.com/blog/part-1-improving-the-retail-react-native-app-performance)).

**Learning curve [OPINION].** Moderate-high for a Go team with no known JS background: TypeScript, React's render model, hooks, npm dependency hygiene (supply-chain risk is materially larger than pub.dev's), plus Gradle and Xcode when native modules are needed, which they will be for the security work.

---

## 5. Kotlin Multiplatform (+ Compose Multiplatform)

**Maturity.** KMP stable since November 2023 [per secondary source citing JetBrains]; Compose Multiplatform for iOS declared stable in 1.8.0, 6 May 2025 ([JetBrains blog](https://blog.jetbrains.com/kotlin/2025/05/compose-multiplatform-1-8-0-released-compose-multiplatform-for-ios-is-stable-and-production-ready/)). Later versions (1.12.x in Sept 2026) reported by secondary sources [UNVERIFIED].

**Low-end Android.** The Android app is a normal Kotlin/Compose app: no extra runtime, so it has the smallest overhead of the cross-platform options [OPINION, follows from architecture]. iOS with Compose Multiplatform bundles a Skia-based renderer; with SwiftUI it is native.

**Security APIs.** Android side calls Keystore, StrongBox, BiometricPrompt + CryptoObject, Play Integrity directly with the official Jetpack/Play libraries. iOS side uses Swift or Kotlin/Native interop with the Security framework / DeviceCheck. freeRASP has a KMP SDK including screenshot and screen-recording events ([docs.talsec.app KMP](https://docs.talsec.app/freerasp/freerasp/integration/kotlin-multiplatform/api)).

**OTA.** No mainstream OTA for Kotlin. Cash App built Zipline/Redwood for this, a niche approach ([code.cash.app Redwood](https://code.cash.app/native-ui-and-multiplatform-compose-with-redwood)). Not relevant for a 3-person team [OPINION].

**Paystack.** Use the official native SDKs: Android `com.paystack.android:paystack-ui` (launch payment sheet with a server-issued `access_code`) and iOS Swift package `PaystackHQ/paystack-sdk-ios` (`PaystackCore`, `PaystackUI`, described as beta in v2 docs) ([Paystack Android SDK](https://paystack.com/docs/developer-tools/android-sdk/); [Paystack iOS SDK](https://paystack.com/docs/developer-tools/ios-sdk/); [GitHub](https://github.com/PaystackHQ/paystack-sdk-ios)).

**Fintechs.** Cash App uses KMP for shared logic (e.g. a shared money formatter) and moved off JavaScript for shared code to KMP from 2018 ([JetBrains case study](https://blog.jetbrains.com/kotlin/2021/03/cash-app-case-study/); [code.cash.app money formatter](https://code.cash.app/kotlin-multiplatform-money-formatter)). Listed among production users in [Kotlin docs](https://kotlinlang.org/docs/multiplatform/use-cases-examples.html).

**Learning curve [OPINION].** Highest of the cross-platform options for a Go team: Kotlin itself is easy, but Gradle, Android lifecycle/process death, and Kotlin/Native–Swift interop are steep. Very attractive if you can hire one senior Android engineer.

---

## 6. Fully native (Kotlin + Swift)

Best performance, best and earliest access to every security API, official Paystack SDKs on both sides, no framework risk. Cost: two codebases, two languages, two sets of tests, and feature parity drift. For a 3-engineer team that also owns the Go backend, ledger, recon and on-call, this is not staffable [OPINION]. A defensible variant is **native Android only** for launch if iOS demand in the target segment is low (see Open decisions).

---

## 7. Cross-cutting topics

### 7.1 OTA updates in a money app
- Apple 2.5.2: no downloaded code that introduces or changes features ([quoted by Expo](https://expo.dev/articles/updates-and-rollouts/fix-production-bugs-without-app-store-review)). DPLA §3.3.1(B) allows interpreted code that does not change the app's primary purpose; the clause was updated in a recent DPLA revision ([Apple developer news](https://developer.apple.com/news/?id=fnkpd51y); exact current wording not verified).
- Security implication [OPINION]: OTA adds a second, faster code-delivery channel that bypasses store signing. If you adopt it, require end-to-end signing with keys you control, restrict who can publish, and log every release. Play Integrity's app-recognition verdict covers the installed binary, not an OTA patch.
- **Recommendation [OPINION]:** no OTA in v1. Use staged rollouts, a server-driven kill switch / minimum-version check, and feature flags returned by the API instead. Reconsider after launch.

### 7.2 Security primitives the backend must support (all options)
- **Device binding:** on enrolment, generate a non-exportable key pair in Keystore (StrongBox if available, else TEE) / Secure Enclave, register the public key with the Go backend, and sign high-risk requests (transfers, PIN change) after BiometricPrompt + CryptoObject. `setUserAuthenticationParameters` (API 30+) binds use to strong biometric or device credential; timeout 0 forces per-use auth; StrongBox via `setIsStrongBoxBacked` with fallback ([Android Keystore docs](https://developer.android.com/training/articles/keystore); [BiometricPrompt + CryptoObject, Android Developers blog](https://medium.com/androiddevelopers/using-biometricprompt-with-cryptoobject-how-and-why-aace500ccdb7)).
- **Play Integrity standard requests** need a warmed-up token provider and a `requestHash` binding the token to the specific request (max 500 bytes); the server decodes the token and recomputes the hash ([developer.android.com standard request](https://developer.android.com/google/play/integrity/standard)). Min API differs between Google pages (21 vs 24) [verify].
- **App Attest**: per-device hardware key attested once, then assertions per sensitive request; not available on Simulator ([Expo App Integrity docs summarise Apple's flow](https://docs.expo.dev/versions/latest/sdk/app-integrity/)).
- These require new Go endpoints (key registration, nonce issue, attestation verification). Per AGENTS.md this is an API contract change and likely a new ADR.

### 7.3 API typing / BFF
- `api/openapi.yaml` is OpenAPI **3.0.3**, which every mainstream generator supports. Options: openapi-generator `dart-dio` (stable) ([docs](https://openapi-generator.tech/docs/generators/dart-dio/)); Dart-native generators such as `tonik` (3.0/3.1) ([pub.dev](https://pub.dev/documentation/tonik/latest/)); `openapi-kmp-gen` Gradle plugin for KMP ([plugins.gradle.org](https://plugins.gradle.org/plugin/com.kroegerama.openapi-kmp-gen)); for TypeScript, openapi-typescript / orval (not researched here).
- **Recommendation [OPINION]:** generate the client in CI from `api/openapi.yaml` and fail the build on drift; keep money as `int64` kobo end to end (Dart `int` is 64-bit on native; never `double`). No separate BFF service in v1 (operational-simplicity constraint); if mobile-specific shaping is needed, add `/v1/app/...` endpoints in the same Go binary.
- Auth fits as-is: opaque bearer session token (server-side, SHA-256 hashed, 30-day TTL) per `docs/API.md`; store it in Keystore/Keychain-backed storage, and consider a shorter TTL or step-up for mobile.

---

## 8. Risks and gaps

1. **No credible low-end Android benchmark exists for any option** (searches turned up vendor blogs with high-end devices and contradictory results). Mitigation: spike a 3-screen prototype (login, balance, transfer) in the top two options and measure cold start, PSS memory, and APK size on two real target devices (e.g. an Android Go / 2 GB device on API 26–28, and a mid-range API 33 device). One to two engineer-weeks.
2. **Paystack Flutter SDK is alpha and appears not to have been updated in ~21 months.** Mitigation: the server-initialised `access_code` flow means the client part is small; fallback to wrapping the official native Android/iOS SDKs via platform channels, or Paystack Checkout in a WebView. Ask Paystack about roadmap.
3. **Security plugin quality** in Flutter/RN is uneven. Mitigation: own the security seam in native code; review any plugin you keep; pin versions; run freeRASP or similar only as defence in depth, never as the control.
4. **Hiring data for Nigeria is anecdotal.** I found no survey with framework share for Nigeria; Google's 2021 Africa Developer Ecosystem report and a 2026 BCG report give only population numbers ([Google](https://blog.google/around-the-globe/google-africa/african-developers-creating-opportunities-and-building-future/); [BCG 2026](https://www.bcg.com/publications/2026/develop-the-developers-a-strategic-priority-for-africa)). Stack Overflow 2025 percentages for Flutter (~13.6%) and RN (~14.5%) come from a secondary source [UNVERIFIED] ([survey page](https://survey.stackoverflow.co/2025/technology/)).
5. **No confirmed public statements on Nigerian fintech stacks** (Moniepoint, Kuda, PiggyVest, OPay); searches found nothing citable. Do not rely on hearsay.
6. **Flutter's OpenGL fallback below API 29** may matter for the cheapest devices; verify in the spike.
7. **Team capacity:** a mobile app roughly doubles the surface the 3 engineers support (store reviews, device fragmentation, crash triage). Budget for it explicitly.

---

## 9. Open decisions for the product owner

1. **Is iOS required at launch?** If not, native Android (or KMP Android-first) becomes the strongest option.
2. **Minimum Android version.** Paystack SDKs need API 23; Impeller needs API 29 for the fast path; `setUserAuthenticationParameters` needs API 30. What share of the target users are below each line?
3. **Hire a mobile specialist?** One senior hire (Flutter or Android) changes the calculus more than the framework choice.
4. **Card entry in-app vs Paystack UI vs WebView checkout.** Affects PCI scope (any raw PAN handling in our app is a big step) and which SDK path we depend on.
5. **Policy on rooted/compromised devices:** block entirely, allow read-only, or allow with lower limits? This drives the Play Integrity verdict thresholds.
6. **OTA code push: yes or no?** Recommended no for v1.
7. **Biometrics as a factor:** biometric-bound device key for login only, or also as transaction authorisation replacing/supplementing a PIN? Behaviour when biometric enrolment changes (keys get invalidated).
8. **Session lifetime on mobile:** keep 30-day bearer sessions, or shorter sessions + device-key re-auth?
9. **Data-cost budget:** target max APK download size and per-session data usage (e.g. "under 15 MB download"), which constrains image/font/animation choices.
10. **Approve a 1–2 week performance spike** (Flutter vs KMP/native Android) before committing.
