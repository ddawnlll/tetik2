package com.tetik2.app

import java.net.URI

data class ServerValidationResult(
    val ok: Boolean,
    val normalizedUrl: String = "",
    val error: String = "",
)

/**
 * Validates the remote Tetik2 console URL.
 * Remote hosts must use HTTPS. Cleartext HTTP is only permitted for loopback hosts
 * (127.0.0.1, localhost, 10.0.2.2) when the explicit dev toggle is enabled.
 */
object ServerConfig {
    private val LOCAL_HOSTS = setOf("127.0.0.1", "localhost", "10.0.2.2")

    fun validate(rawInput: String, allowCleartextLocal: Boolean): ServerValidationResult {
        val trimmed = rawInput.trim().trimEnd('/')
        if (trimmed.isEmpty()) {
            return ServerValidationResult(ok = false, error = "Sunucu adresi boş olamaz.")
        }
        val uri = try {
            URI(trimmed)
        } catch (_: Exception) {
            return ServerValidationResult(ok = false, error = "Geçersiz sunucu adresi.")
        }
        val scheme = uri.scheme?.lowercase() ?: ""
        val host = uri.host?.lowercase() ?: ""
        if (host.isEmpty()) {
            return ServerValidationResult(ok = false, error = "Geçerli bir alan adı veya IP gir.")
        }
        if (uri.userInfo != null) {
            return ServerValidationResult(ok = false, error = "Adreste kullanıcı bilgisi yer alamaz.")
        }
        if (uri.query != null || uri.fragment != null) {
            return ServerValidationResult(ok = false, error = "Adreste sorgu veya # bulunmamalı.")
        }
        if (uri.port != -1 && (uri.port < 1 || uri.port > 65535)) {
            return ServerValidationResult(ok = false, error = "Geçersiz port numarası.")
        }
        when (scheme) {
            "https" -> Unit
            "http" -> {
                if (!allowCleartextLocal) {
                    return ServerValidationResult(
                        ok = false,
                        error = "Uzak sunucu HTTPS olmalı. Yerel geliştirme için HTTP iznini aç.",
                    )
                }
                if (host !in LOCAL_HOSTS) {
                    return ServerValidationResult(
                        ok = false,
                        error = "HTTP yalnızca yerel adreslerde (127.0.0.1, localhost, 10.0.2.2) kullanılabilir.",
                    )
                }
            }
            else -> {
                return ServerValidationResult(
                    ok = false,
                    error = "Adres https:// ile başlamalı.",
                )
            }
        }
        val path = uri.rawPath?.trimEnd('/').orEmpty()
        val authority = if (uri.port != -1) "$host:${uri.port}" else host
        val normalized = "$scheme://$authority$path"
        return ServerValidationResult(ok = true, normalizedUrl = normalized)
    }

    /** Only allow Tetik2 console API paths; prevents arbitrary URL requests from the WebView bridge. */
    fun isAllowedApiPath(rawPath: String): Boolean {
        if (!rawPath.startsWith("/api/")) return false
        if (rawPath.contains("://") || rawPath.contains("..") || rawPath.contains("\\")) return false
        val pathOnly = rawPath.substringBefore('?')
        return pathOnly == "/api/login" ||
            pathOnly == "/api/logout" ||
            pathOnly == "/api/shadow" ||
            pathOnly == "/api/state" ||
            pathOnly == "/api/system" ||
            pathOnly == "/api/episodes" ||
            pathOnly == "/api/board" ||
            pathOnly == "/api/sources" ||
            pathOnly == "/api/learn" ||
            pathOnly == "/api/halt" ||
            pathOnly == "/api/resume" ||
            pathOnly == "/api/directive" ||
            pathOnly == "/api/radar" ||
            pathOnly == "/api/candles" ||
            pathOnly == "/api/posts" ||
            pathOnly == "/api/activity" ||
            pathOnly == "/api/strategy" ||
            pathOnly == "/api/models" ||
            pathOnly == "/api/setup" ||
            pathOnly.startsWith("/api/setup/") ||
            pathOnly == "/api/notifications" ||
            pathOnly == "/api/devices" ||
            pathOnly.startsWith("/api/devices/") ||
            pathOnly.startsWith("/api/desk/")
    }
}
