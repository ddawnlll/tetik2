package com.tetik2.app

import android.content.Context
import androidx.work.Constraints
import androidx.work.ExistingPeriodicWorkPolicy
import androidx.work.NetworkType
import androidx.work.PeriodicWorkRequestBuilder
import androidx.work.WorkManager
import androidx.work.Worker
import androidx.work.WorkerParameters
import java.util.concurrent.TimeUnit

/**
 * Battery-friendly periodic background notification poller (15 minutes).
 * Works on any self-hosted Tetik2 server over HTTPS with zero Firebase dependency.
 */
class NotificationWorker(
    context: Context,
    params: WorkerParameters,
) : Worker(context, params) {

    override fun doWork(): Result {
        val store = SecureStore(applicationContext)
        if (!store.hasSession() || !store.notificationsEnabled) {
            return Result.success()
        }
        val outcome = NotificationPoller.pollOnce(applicationContext, store)
        return when {
            outcome.unauthorized -> Result.success()
            outcome.error.isNotEmpty() -> Result.retry()
            else -> Result.success()
        }
    }

    companion object {
        private const val WORK_NAME = "tetik2_notification_poll"

        fun schedule(context: Context) {
            val constraints = Constraints.Builder()
                .setRequiredNetworkType(NetworkType.CONNECTED)
                .build()
            val request = PeriodicWorkRequestBuilder<NotificationWorker>(15, TimeUnit.MINUTES)
                .setConstraints(constraints)
                .build()
            WorkManager.getInstance(context).enqueueUniquePeriodicWork(
                WORK_NAME,
                ExistingPeriodicWorkPolicy.KEEP,
                request,
            )
        }

        fun cancel(context: Context) {
            WorkManager.getInstance(context).cancelUniqueWork(WORK_NAME)
        }
    }
}
