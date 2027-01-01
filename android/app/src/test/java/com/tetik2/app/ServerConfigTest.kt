package com.tetik2.app

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class ServerConfigTest {

    @Test
    fun acceptsValidHttpsRemoteServerAndNormalizesTrailingSlash() {
        val res = ServerConfig.validate("https://Tetik.Example.ts.net/", allowCleartextLocal = false)
        assertTrue(res.ok)
        assertEquals("https://tetik.example.ts.net", res.normalizedUrl)
    }

    @Test
    fun rejectsRemoteCleartextHttpEvenWithLocalToggle() {
        val res1 = ServerConfig.validate("http://tetik.example.com:8080", allowCleartextLocal = false)
        assertFalse(res1.ok)

        val res2 = ServerConfig.validate("http://tetik.example.com:8080", allowCleartextLocal = true)
        assertFalse(res2.ok)
    }

    @Test
    fun allowsLoopbackHttpOnlyWhenDevToggleEnabled() {
        assertFalse(ServerConfig.validate("http://10.0.2.2:8080", allowCleartextLocal = false).ok)
        val ok = ServerConfig.validate("http://10.0.2.2:8080/", allowCleartextLocal = true)
        assertTrue(ok.ok)
        assertEquals("http://10.0.2.2:8080", ok.normalizedUrl)
    }

    @Test
    fun rejectsEmbeddedCredentialsAndNonHttpSchemes() {
        assertFalse(ServerConfig.validate("https://user:pass@tetik.example.com", false).ok)
        assertFalse(ServerConfig.validate("ftp://tetik.example.com", false).ok)
        assertFalse(ServerConfig.validate("javascript:alert(1)", false).ok)
    }

    @Test
    fun restrictsApiPathsToKnownConsoleRoutes() {
        assertTrue(ServerConfig.isAllowedApiPath("/api/shadow"))
        assertTrue(ServerConfig.isAllowedApiPath("/api/notifications?since=e=1&limit=20"))
        assertTrue(ServerConfig.isAllowedApiPath("/api/desk/42"))
        assertTrue(ServerConfig.isAllowedApiPath("/api/radar"))
        assertTrue(ServerConfig.isAllowedApiPath("/api/candles?symbol=BTC"))
        assertTrue(ServerConfig.isAllowedApiPath("/api/posts?limit=60"))
        assertTrue(ServerConfig.isAllowedApiPath("/api/activity"))
        assertTrue(ServerConfig.isAllowedApiPath("/api/strategy"))
        assertTrue(ServerConfig.isAllowedApiPath("/api/models"))
        assertTrue(ServerConfig.isAllowedApiPath("/api/setup"))
        assertTrue(ServerConfig.isAllowedApiPath("/api/setup/binance-demo"))
        assertTrue(ServerConfig.isAllowedApiPath("/api/devices/android-123"))
        assertFalse(ServerConfig.isAllowedApiPath("https://evil.example/api/shadow"))
        assertFalse(ServerConfig.isAllowedApiPath("/api/../secret"))
        assertFalse(ServerConfig.isAllowedApiPath("/other"))
    }
}
