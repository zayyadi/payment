# Payments — Android app (prototype)

Flutter app with an in-house native security module
(`android/app/src/main/kotlin/ng/payments/payments_app/SecurityModule.kt`).
It talks to the Go server in this repository. No external service is needed:
SMS codes and the new-phone selfie check are simulated by the server
(`docs/mobile/PLAN.md` §0).

## What it does

- **Sign up** with a Nigerian phone number, an SMS code, a username and a
  password. The phone's **device key** (ECDSA P-256) is created in the Android
  Keystore (StrongBox when the phone has it) and never leaves it.
- **Verify identity** with a BVN (simulated: any 11 digits except all zeros).
- **Home:** balance (tap the eye to hide it), recent activity in WAT, pull to
  refresh.
- **Add money** through the simulated card processor, and **send** to a
  `@username`. Each send is approved with a fingerprint, or with the PIN on a
  phone that has no fingerprint set up. If the connection drops, the screen locks
  and offers **Check again**, which reuses the same key and approval, so it never
  pays twice.
- **PIN:** chosen right after sign-up; change it from the menu.
- **Log in** on the same phone, or on a **new phone**: password, SMS code, then
  a selfie check that an operator passes or fails by hand at `/dev/liveness`.
  The old phone is signed out, and the new one has lower limits for 24 hours.
- **Log out**, or log out everywhere.

Security (ADR 0015):
- Every state-changing request is signed by the device key.
- Login, refresh and enrollment use single-use server nonces.
- The phone's clock is corrected from `X-Server-Time`.
- The 15-minute access token refreshes on its own.
- Tokens are stored encrypted with a Keystore AES key.
- Screenshots and the recents thumbnail are blocked, and backups are off.

Payment approval (ADR 0016):
- The **approval key** signs the exact payment text only after a fingerprint
  check in the system prompt (`ApprovalPrompt.kt`, Android 9+; older phones use
  the PIN).
- The app refuses to sign a text that differs from what is on the screen.
- Adding a fingerprint disables the key by design. The app then offers to set it
  up again with the PIN, with lower limits for 24 hours.

## Run it

1. **Start the server** on your computer. It must listen on the network, which
   the default `HTTP_ADDR=:8080` does:

   ```bash
   docker compose up -d   # Postgres (or any Postgres 16)
   APP_ENV=development PSP_PROVIDER=memory go run ./cmd/server
   ```

   `SMS_PROVIDER` defaults to `simulated` when no Termii key is set.

2. **Install the APK** on an Android 7.0+ phone. Turn on USB debugging, then:

   ```bash
   ~/dev-tools/android-sdk/platform-tools/adb install -r mobile/build/app/outputs/flutter-apk/app-debug.apk
   ```

   Or copy the APK to the phone and open it, allowing installs from unknown
   sources.

3. **Point the app at the server.** On the welcome screen, tap the server icon
   (top right) and enter `http://<your computer's Wi-Fi IP>:8080`. The phone
   and computer must be on the same network. From the Android emulator, use
   `http://10.0.2.2:8080`.

4. **While testing,** keep two pages open in a browser on the computer:
   - `http://localhost:8080/dev/sms?phone=0801…`: the SMS the server "sent"
     to that number, including codes;
   - `http://localhost:8080/dev/liveness`: new-phone sign-ins and PIN
     resets waiting for a selfie check, with **Pass** and **Fail** buttons.

## Emulator on the dev server

The dev server has no hardware virtualization, so the emulator is slow: about 8
minutes to start, then a few seconds per tap. `~/dev-tools/bin/payments-phone-test`
starts it with a test server (`127.0.0.1:18080`), its own database and a viewer page
(`127.0.0.1:6080`); add `stop` to stop them (stopping and starting again is not tested yet). Open both
ports through an SSH tunnel:

```bash
ssh -L 6080:localhost:6080 -L 18080:localhost:18080 <user>@<dev server>
```

In the app, the server address is `http://10.0.2.2:18080`. Install the pre-compiled
build, because the debug build takes about 20 seconds per tap:

```bash
flutter build apk --profile --target-platform android-x64
adb -s emulator-5580 install -r build/app/outputs/flutter-apk/app-profile.apk
(cd android && ./gradlew --stop)   # Gradle otherwise keeps 2 GB of memory
```

## Build

The toolchain lives in `~/dev-tools`: Flutter 3.50.4, Temurin JDK 17 and the
Android SDK.

```bash
export JAVA_HOME=~/dev-tools/jdk17 ANDROID_HOME=~/dev-tools/android-sdk
export PATH=~/dev-tools/flutter/bin:$JAVA_HOME/bin:$PATH
cd mobile
flutter pub get
flutter analyze
flutter test                      # unit and widget tests (money, send, PIN reset)
flutter build apk --debug         # → build/app/outputs/flutter-apk/app-debug.apk
```

**End-to-end test of the API client.** It needs a running server and no phone;
signing goes through `test/support/KeyHelper.java`, which uses the same JCA
calls as the Keystore module:

```bash
AUTH_RATE_LIMIT_BURST=200 APP_ENV=development PSP_PROVIDER=memory go run ./cmd/server &
E2E_SERVER=http://127.0.0.1:8080 JAVA=$JAVA_HOME/bin/java flutter test test/api_e2e_test.dart
```

The test fires requests faster than a person would, hence the larger
per-IP burst.

## Not yet (see `docs/mobile/PLAN.md`)

- Withdrawals to a bank account.
- Push notifications (the prototype refreshes on open).
- Hiding balances in the recents screen beyond `FLAG_SECURE`, root detection,
  and attestation.
- A release build: it needs a signing key and HTTPS only.

**Tested on an emulator, not on a real phone.** On 2026-12-28 signup, PIN setup,
identity check, top-up and a fingerprint-approved transfer worked on an Android 10
emulator. Hardware-backed keys, real fingerprint sensors and speed still need a
real phone.
