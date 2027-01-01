package com.tetik2.app

import android.content.Context
import org.json.JSONObject
import java.net.URLEncoder

data class NotificationPollResult(
    val items: List<TetikNotificationItem>,
    val nextCursor: String,
    val unauthorized: Boolean = false,
    val error: String = "",
)

/**
 * Shared incremental notification poller used by both WorkManager (15m periodic)
 * and the optional foreground NotificationService (30s near-real-time).
 */
object NotificationPoller {

    fun parseResponse(body: String): NotificationPollResult {
        val obj = JSONObject(body)
        val arr = obj.optJSONArray("items")
        val items = mutableListOf<TetikNotificationItem>()
        if (arr != null) {
            for (i in 0 until arr.length()) {
                val row = arr.optJSONObject(i) ?: continue
                items.add(
                    TetikNotificationItem(
                        id = row.optString("id", "notif-$i"),
                        tsMs = row.optLong("ts_ms", 0L),
                        severity = row.optString("severity", "info"),
                        kind = row.optString("kind", "info"),
                        title = row.optString("title", "Tetik2"),
                        body = row.optString("body", ""),
                        route = row.optString("route", "/"),
                    ),
                )
            }
        }
        return NotificationPollResult(
            items = items,
            nextCursor = obj.optString("next_cursor", ""),
        )
    }

    fun pollOnce(context: Context, store: SecureStore): NotificationPollResult {
        if (!store.hasSession() || !store.notificationsEnabled) {
            return NotificationPollResult(items = emptyList(), nextCursor = store.notificationCursor)
        }
        val prevCursor = store.notificationCursor
        val query = if (prevCursor.isNotEmpty()) {
            "?since=" + URLEncoder.encode(prevCursor, Charsets.UTF_8.name()) + "&limit=20"
        } else {
            "?limit=10"
        }
        val client = ApiClient(store)
        val res = client.request("/api/notifications$query", "GET", null, 5000)
        if (res.status == 401) {
            store.clearSession()
            store.lastNotificationError = "Oturum süresi doldu."
            NotificationWorker.cancel(context)
            NotificationService.stop(context)
            return NotificationPollResult(
                items = emptyList(),
                nextCursor = "",
                unauthorized = true,
                error = "Oturum süresi doldu.",
            )
        }
        if (res.status !in 200..299 || res.body.isBlank()) {
            val msg = if (res.error.isNotEmpty()) res.error else "HTTP ${res.status}"
            store.lastNotificationError = "Bildirim alınamadı: $msg"
            return NotificationPollResult(items = emptyList(), nextCursor = prevCursor, error = msg)
        }
        return try {
            val parsed = parseResponse(res.body)
            val isFirstSync = prevCursor.isEmpty()
            if (parsed.nextCursor.isNotEmpty()) {
                store.notificationCursor = parsed.nextCursor
            }
            store.lastNotificationError = ""
            // On the very first sync, only alert on critical items so users aren't spammed by old history.
            val toShow = if (isFirstSync) {
                parsed.items.filter { it.severity == "critical" }.take(3)
            } else {
                parsed.items
            }
            for (item in toShow.asReversed()) {
                NotificationHelper.postItem(context, item)
            }
            parsed
        } catch (e: Exception) {
            val msg = e.message ?: "Yanıt okunamadı"
            store.lastNotificationError = "Bildirim yanıtı geçersiz: $msg"
            NotificationPollResult(items = emptyList(), nextCursor = prevCursor, error = msg)
        }
    }
}
