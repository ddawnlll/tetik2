package com.tetik2.app

import android.content.Context

/**
 * Optional extension point for cloud push transports (e.g. Firebase Cloud Messaging or UnifiedPush).
 * Default self-hosted deployment uses [PollingPushProvider] with zero third-party cloud keys.
 */
interface PushProvider {
    val id: String
    fun syncRegistration(context: Context, store: SecureStore, client: ApiClient)
    fun unregister(context: Context, store: SecureStore, client: ApiClient)
}

class PollingPushProvider : PushProvider {
    override val id: String = "polling"

    override fun syncRegistration(context: Context, store: SecureStore, client: ApiClient) {
        if (!store.hasSession() || !store.notificationsEnabled) {
            NotificationWorker.cancel(context)
            NotificationService.stop(context)
            return
        }
        NotificationWorker.schedule(context)
        if (store.realtimeServiceEnabled) {
            NotificationService.start(context)
        } else {
            NotificationService.stop(context)
        }
    }

    override fun unregister(context: Context, store: SecureStore, client: ApiClient) {
        NotificationWorker.cancel(context)
        NotificationService.stop(context)
        val deviceId = store.deviceId
        if (store.hasSession()) {
            client.request("/api/devices/$deviceId", "DELETE", null, 3000)
        }
    }
}
