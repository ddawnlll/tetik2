package com.tetik2.app

import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.IBinder
import androidx.core.app.NotificationCompat
import androidx.core.content.ContextCompat
import java.util.concurrent.Executors
import java.util.concurrent.ScheduledFuture
import java.util.concurrent.TimeUnit

/**
 * Optional foreground service for near-real-time (30s) alerts on self-hosted servers
 * without requiring Google Play Services / Firebase.
 */
class NotificationService : Service() {
    private val executor = Executors.newSingleThreadScheduledExecutor()
    private var future: ScheduledFuture<*>? = null

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == ACTION_STOP) {
            SecureStore(this).realtimeServiceEnabled = false
            stopSelf()
            return START_NOT_STICKY
        }
        val store = SecureStore(this)
        if (!store.hasSession() || !store.notificationsEnabled || !store.realtimeServiceEnabled) {
            stopSelf()
            return START_NOT_STICKY
        }

        val openIntent = PendingIntent.getActivity(
            this,
            0,
            Intent(this, MainActivity::class.java).apply {
                this.flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
            },
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
        val stopIntent = PendingIntent.getService(
            this,
            1,
            Intent(this, NotificationService::class.java).apply { action = ACTION_STOP },
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )

        val notification = NotificationCompat.Builder(this, NotificationHelper.CHANNEL_SERVICE)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle(getString(R.string.service_notification_title))
            .setContentText(getString(R.string.service_notification_body))
            .setContentIntent(openIntent)
            .setOngoing(true)
            .setSilent(true)
            .addAction(0, getString(R.string.service_action_stop), stopIntent)
            .build()

        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            startForeground(
                NotificationHelper.SERVICE_NOTIFICATION_ID,
                notification,
                ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC,
            )
        } else {
            startForeground(NotificationHelper.SERVICE_NOTIFICATION_ID, notification)
        }

        if (future == null) {
            future = executor.scheduleWithFixedDelay(
                {
                    try {
                        val s = SecureStore(applicationContext)
                        if (!s.hasSession() || !s.notificationsEnabled || !s.realtimeServiceEnabled) {
                            stopSelf()
                        } else {
                            NotificationPoller.pollOnce(applicationContext, s)
                        }
                    } catch (_: Exception) {
                        // keep polling alive on transient errors
                    }
                },
                5L,
                30L,
                TimeUnit.SECONDS,
            )
        }
        return START_STICKY
    }

    override fun onDestroy() {
        future?.cancel(true)
        future = null
        executor.shutdownNow()
        super.onDestroy()
    }

    companion object {
        const val ACTION_STOP = "com.tetik2.app.action.STOP_REALTIME"

        fun start(context: Context) {
            val intent = Intent(context, NotificationService::class.java)
            ContextCompat.startForegroundService(context, intent)
        }

        fun stop(context: Context) {
            context.stopService(Intent(context, NotificationService::class.java))
        }
    }
}
