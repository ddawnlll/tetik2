# Tetik2 Android App

Thin native Kotlin Android shell (`android/`) wrapping the exact pre-built Tetik2 web UI (`web/dist`) with zero duplicated screen code and zero runtime npm additions.

## Architecture & Security

- **Same design**: `android/app/build.gradle.kts` copies `web/dist` into generated assets during build (`syncWebAssets`). The WebView serves it from `https://tetik.local/` via `WebViewAssetLoader` under the same strict `default-src 'self'` CSP, with bundled Libre Franklin fonts and SVG logos.
- **No Binance API keys**: The app never asks for, accepts, or stores exchange credentials. Only the operator's `KASA_USER` / `KASA_PASSWORD` (or optional `KASA_TOKEN`) is sent to the configured server.
- **Encrypted session storage**: The ephemeral Bearer session token returned by `POST /api/login` is stored exclusively inside Android Keystore (`AES/GCM/NoPadding`) in `SecureStore.kt`. It is never written to WebView `sessionStorage`/`localStorage` or cloud backups (`allowBackup="false"`, `data_extraction_rules.xml`).
- **HTTPS-only remote connections**: `ServerConfig.kt` and `network_security_config.xml` reject cleartext HTTP for all remote hosts. Loopback HTTP (`127.0.0.1`, `localhost`, `10.0.2.2`) is allowed only when the explicit dev toggle is checked.
- **Typed bridge**: `NativeBridge.kt` (`TetikAndroid`) restricts requests to known `/api/*` console routes, disables redirects, enforces bounded timeouts and response sizes, and injects `Authorization: Bearer` natively.

## Remote Server Setup

`tetik console` binds strictly to loopback (`127.0.0.1:8080`). Expose it to the phone through an encrypted private tunnel or reverse proxy — never expose raw HTTP on the public internet:

```sh
# Server (example with Tailscale Serve HTTPS or Caddy reverse proxy)
KASA_USER=sahip KASA_PASSWORD=<guclu-sifre> \
  ./bin/tetik console --bind 127.0.0.1:8080 --paper-controls var/shadow-tools-go

# Tailscale Serve example (HTTPS automatically managed)
tailscale serve https / http://127.0.0.1:8080
```

Enter the resulting HTTPS URL (for example `https://tetik.tailnet-name.ts.net`) in the Android sign-in screen.

## Push Notifications

Two notification modes work out of the box against **any self-hosted server** (no Firebase/Google account required):

1. **Background periodic polling (`NotificationWorker`)**: Checks `GET /api/notifications?since=<cursor>` every ~15 minutes using `WorkManager` with network constraint.
2. **Optional near-real-time monitoring (`NotificationService`)**: Opt-in foreground service (toggleable in **Ayarlar → Bildirimler ve sunucu**) polling every 30 seconds for low-latency alerts.

Notifications are split into two channels:
- **Kritik uyarılar** (high priority): halt commands, daily loss breaker trips, model disabled, stale feed (>90s).
- **İşlem ve karar bildirimleri** (default priority): episode opens/closes, desk decisions, resume requests.

Tapping a notification opens the corresponding screen (`/`, `/masa`, `/gecmis`, `/ayarlar`). Logging out immediately revokes the session (`POST /api/logout`), unregisters the device (`DELETE /api/devices/{id}`), cancels `NotificationWorker`, stops `NotificationService`, and wipes the Keystore token.

`PushProvider.kt` defines a pluggable interface so cloud push (e.g., Firebase Cloud Messaging or UnifiedPush) can be added later if desired without changing the UI or server event contract. The server's `/api/notifications` and `/api/devices` endpoints report `"push_relay": "none"` until an external relay is explicitly configured.

## Build & Test

Prerequisites: JDK 17 and Android SDK (`platforms;android-35`, `build-tools;35.0.0`).

```sh
# 1. Build web UI first
cd web && npm run build && cd ..

# 2. Run Android unit tests and compile debug APK
cd android
./gradlew testDebugUnitTest assembleDebug

# 3. Install on a connected device or emulator
adb install -r app/build/outputs/apk/debug/app-debug.apk
```

For local emulator testing against a Mac running `tetik console` on `127.0.0.1:8080`, use server URL `http://10.0.2.2:8080` and check **Yerel loopback HTTP’ye izin ver (geliştirme)**.

## Release Signing

Release APKs (`assembleRelease`) must be signed with an owner-managed keystore stored outside the repository. Never commit `.jks` or `.keystore` files (already ignored in `.gitignore`).
