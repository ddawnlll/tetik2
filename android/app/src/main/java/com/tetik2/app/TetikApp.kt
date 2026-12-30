package com.tetik2.app

import android.app.Application

class TetikApp : Application() {
    override fun onCreate() {
        super.onCreate()
        NotificationHelper.createChannels(this)
    }
}
