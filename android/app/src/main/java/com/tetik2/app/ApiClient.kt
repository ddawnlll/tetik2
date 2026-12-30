package com.tetik2.app

import java.io.ByteArrayOutputStream
import java.io.IOException
import java.io.InputStream
import java.net.HttpURLConnection
import java.net.URL

data class ApiResponse(
    val status: Int,
    val body: String,
    val error: String = "",
)

/**
 * Minimal bounded HttpURLConnection client for the remote Tetik2 console.
 * Attaches Authorization: Bearer from Keystore-encrypted SecureStore and fails closed on errors.
 */
class ApiClient(private val store: SecureStore) {

    fun request(
        path: String,
        method: String,
        body: String? = null,
        timeoutMs: Int = DEFAULT_TIMEOUT_MS,
    ): ApiResponse {
        if (!ServerConfig.isAllowedApiPath(path)) {
            return ApiResponse(status = 0, body = "", error = "İzin verilmeyen API yolu")
        }
        val baseCheck = ServerConfig.validate(store.serverUrl, store.allowCleartextLocal)
        if (!baseCheck.ok) {
            return ApiResponse(status = 0, body = "", error = baseCheck.error)
        }
        val upperMethod = method.uppercase()
        if (upperMethod != "GET" && upperMethod != "POST" && upperMethod != "DELETE") {
            return ApiResponse(status = 0, body = "", error = "Desteklenmeyen HTTP metodu")
        }

        val fullUrl = baseCheck.normalizedUrl + path
        var conn: HttpURLConnection? = null
        return try {
            conn = (URL(fullUrl).openConnection() as HttpURLConnection).apply {
                requestMethod = upperMethod
                instanceFollowRedirects = false
                useCaches = false
                connectTimeout = timeoutMs.coerceIn(1000, MAX_TIMEOUT_MS)
                readTimeout = timeoutMs.coerceIn(1000, MAX_TIMEOUT_MS)
                setRequestProperty("Accept", "application/json")
                setRequestProperty("Cache-Control", "no-store")
                val token = store.getSessionToken()
                if (token.isNotEmpty() && !path.startsWith("/api/login")) {
                    setRequestProperty("Authorization", "Bearer $token")
                }
                if (body != null && body.isNotEmpty() && upperMethod == "POST") {
                    doOutput = true
                    setRequestProperty("Content-Type", "application/json; charset=utf-8")
                    outputStream.use { out ->
                        out.write(body.toByteArray(Charsets.UTF_8))
                    }
                }
            }
            val code = conn.responseCode
            val stream = if (code in 200..399) conn.inputStream else conn.errorStream
            val text = stream?.use { readBounded(it, MAX_RESPONSE_BYTES) } ?: ""
            ApiResponse(status = code, body = text)
        } catch (e: IOException) {
            ApiResponse(status = 0, body = "", error = e.message ?: "Bağlantı hatası")
        } catch (e: Exception) {
            ApiResponse(status = 0, body = "", error = e.message ?: "Beklenmeyen hata")
        } finally {
            conn?.disconnect()
        }
    }

    private fun readBounded(stream: InputStream, limitBytes: Int): String {
        val out = ByteArrayOutputStream()
        val buf = ByteArray(4096)
        var total = 0
        while (true) {
            val n = stream.read(buf)
            if (n <= 0) break
            total += n
            if (total > limitBytes) {
                throw IOException("Yanıt boyutu sınırı aşıldı")
            }
            out.write(buf, 0, n)
        }
        return out.toString(Charsets.UTF_8.name())
    }

    companion object {
        private const val DEFAULT_TIMEOUT_MS = 5000
        private const val MAX_TIMEOUT_MS = 10000
        private const val MAX_RESPONSE_BYTES = 2 * 1024 * 1024
    }
}
