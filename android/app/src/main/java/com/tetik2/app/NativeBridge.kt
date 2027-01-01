package com.tetik2.app

import android.content.Context
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.os.VibrationEffect
import android.os.Vibrator
import android.os.VibratorManager
import android.webkit.JavascriptInterface
import android.webkit.WebView
import org.json.JSONObject
import java.util.concurrent.Executors

/**
 * Narrow, typed bridge between the embedded Tetik2 Web UI and native Android services.
 * Never exposes raw filesystem access, Binance credentials, or arbitrary URL fetching.
 */
class NativeBridge(
    private val context: Context,
    private val webView: WebView,
    private val store: SecureStore,
    private val onThemeChange: (String) -> Unit,
    private val onRequestPermission: () -> Unit,
) {
    private val client = ApiClient(store)
    private val pushProvider: PushProvider = PollingPushProvider()
    private val ioExecutor = Executors.newFixedThreadPool(4)
    private val mainHandler = Handler(Looper.getMainLooper())

    @JavascriptInterface
    fun getState(): String {
        val notif = JSONObject()
            .put("permissionGranted", NotificationHelper.hasPermission(context))
            .put("enabled", store.notificationsEnabled)
            .put("realtimeService", store.realtimeServiceEnabled)
            .put("lastError", store.lastNotificationError)
        return JSONObject()
            .put("serverUrl", store.serverUrl)
            .put("allowCleartextLocal", store.allowCleartextLocal)
            .put("hasSession", store.hasSession())
            .put("notifications", notif)
            .toString()
    }

    @JavascriptInterface
    fun setServerConfig(url: String, allowCleartextLocal: Boolean): String {
        val check = ServerConfig.validate(url, allowCleartextLocal)
        if (!check.ok) {
            return JSONObject()
                .put("ok", false)
                .put("error", check.error)
                .toString()
        }
        if (store.serverUrl != check.normalizedUrl) {
            // Switching servers clears any previous session and notification cursor.
            store.clearSession()
            pushProvider.unregister(context, store, client)
        }
        store.serverUrl = check.normalizedUrl
        store.allowCleartextLocal = allowCleartextLocal
        return JSONObject()
            .put("ok", true)
            .put("normalizedUrl", check.normalizedUrl)
            .toString()
    }

    @JavascriptInterface
    fun setSessionToken(token: String) {
        if (token.isBlank()) {
            clearSession()
            return
        }
        store.setSessionToken(token)
        if (store.notificationsEnabled) {
            pushProvider.syncRegistration(context, store, client)
            ioExecutor.execute {
                val payload = JSONObject()
                    .put("id", store.deviceId)
                    .put("platform", "android")
                    .put("push_token", "")
                    .toString()
                client.request("/api/devices", "POST", payload, 4000)
                NotificationPoller.pollOnce(context, store)
            }
        }
    }

    @JavascriptInterface
    fun clearSession() {
        ioExecutor.execute {
            pushProvider.unregister(context, store, client)
            store.clearSession()
        }
    }

    @JavascriptInterface
    fun setTheme(theme: String) {
        val safe = if (theme == "light") "light" else "dark"
        mainHandler.post { onThemeChange(safe) }
    }

    @JavascriptInterface
    fun hapticConfirm() {
        mainHandler.post {
            try {
                val vibrator = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                    (context.getSystemService(Context.VIBRATOR_MANAGER_SERVICE) as VibratorManager)
                        .defaultVibrator
                } else {
                    @Suppress("DEPRECATION")
                    context.getSystemService(Context.VIBRATOR_SERVICE) as Vibrator
                }
                vibrator.vibrate(VibrationEffect.createOneShot(45, VibrationEffect.DEFAULT_AMPLITUDE))
            } catch (_: Exception) {
                // ignore devices without vibrator
            }
        }
    }

    @JavascriptInterface
    fun setNotificationsEnabled(enabled: Boolean) {
        store.notificationsEnabled = enabled
        pushProvider.syncRegistration(context, store, client)
        notifyStateChanged()
    }

    @JavascriptInterface
    fun setRealtimeService(enabled: Boolean) {
        store.realtimeServiceEnabled = enabled
        pushProvider.syncRegistration(context, store, client)
        notifyStateChanged()
    }

    @JavascriptInterface
    fun requestNotificationPermission() {
        mainHandler.post { onRequestPermission() }
    }

    @JavascriptInterface
    fun sendTestNotification() {
        NotificationHelper.postItem(
            context,
            TetikNotificationItem(
                id = "test-${System.currentTimeMillis()}",
                tsMs = System.currentTimeMillis(),
                severity = "info",
                kind = "test",
                title = "Tetik2 test bildirimi",
                body = "Bildirimler bu cihazda çalışıyor.",
                route = "/ayarlar",
            ),
        )
    }

    @JavascriptInterface
    fun requestAsync(
        reqId: String,
        path: String,
        method: String,
        body: String,
        timeoutMs: Int,
    ) {
        ioExecutor.execute {
            val res = client.request(
                path = path,
                method = method,
                body = body.ifEmpty { null },
                timeoutMs = timeoutMs,
            )
            if (res.status == 401 && !path.startsWith("/api/login")) {
                store.clearSession()
                pushProvider.unregister(context, store, client)
            }
            val jsReqId = JSONObject.quote(reqId)
            val jsBody = JSONObject.quote(res.body)
            val jsError = JSONObject.quote(res.error)
            mainHandler.post {
                webView.evaluateJavascript(
                    "window.__tetikNativeResponse && window.__tetikNativeResponse($jsReqId, ${res.status}, $jsBody, $jsError);",
                    null,
                )
            }
        }
    }

    fun notifyStateChanged() {
        mainHandler.post {
            webView.evaluateJavascript(
                "window.__tetikNativeStateChanged && window.__tetikNativeStateChanged();",
                null,
            )
        }
    }

    fun shutdown() {
        ioExecutor.shutdownNow()
    }
}
