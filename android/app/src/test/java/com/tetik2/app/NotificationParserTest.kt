package com.tetik2.app

import org.junit.Assert.assertEquals
import org.junit.Test

class NotificationParserTest {

    @Test
    fun parsesNotificationFeedAndCursor() {
        val json = """
            {
              "items": [
                {
                  "id": "event:12",
                  "ts_ms": 1700000000000,
                  "severity": "critical",
                  "kind": "halt",
                  "title": "Girişler durduruldu",
                  "body": "Yeni girişleri durdurma komutu kaydedildi.",
                  "route": "/"
                },
                {
                  "id": "episode_closed:7",
                  "ts_ms": 1699999900000,
                  "severity": "warn",
                  "kind": "episode_closed",
                  "title": "İşlem kapandı",
                  "body": "Long Net: -1.280000 USDT",
                  "route": "/gecmis"
                }
              ],
              "next_cursor": "e=12,p=7,pc=1699999900000,d=1,g=0,s=ok",
              "push_relay": "none"
            }
        """.trimIndent()

        val parsed = NotificationPoller.parseResponse(json)
        assertEquals(2, parsed.items.size)
        assertEquals("critical", parsed.items[0].severity)
        assertEquals("/", parsed.items[0].route)
        assertEquals("/gecmis", parsed.items[1].route)
        assertEquals("e=12,p=7,pc=1699999900000,d=1,g=0,s=ok", parsed.nextCursor)
    }

    @Test
    fun sanitizesUnknownNotificationRoutes() {
        assertEquals("/masa", NotificationHelper.sanitizeRoute("/masa"))
        assertEquals("/coin/BTC", NotificationHelper.sanitizeRoute("/coin/BTC"))
        assertEquals("/", NotificationHelper.sanitizeRoute("https://evil.example"))
        assertEquals("/", NotificationHelper.sanitizeRoute("/unknown"))
    }
}
