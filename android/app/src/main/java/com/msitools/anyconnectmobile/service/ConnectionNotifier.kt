package com.msitools.anyconnectmobile.service

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.content.Context
import com.msitools.anyconnectmobile.R

object ConnectionNotifier {
    const val NOTIFICATION_ID = 2001

    fun ensureChannel(context: Context) {
        context.getSystemService(NotificationManager::class.java).createNotificationChannel(
            NotificationChannel(CHANNEL_ID, context.getString(R.string.app_name), NotificationManager.IMPORTANCE_LOW),
        )
    }

    fun build(context: Context, text: String): Notification =
        Notification.Builder(context, CHANNEL_ID)
            .setContentTitle(context.getString(R.string.app_name))
            .setContentText(text)
            .setSmallIcon(android.R.drawable.stat_sys_warning)
            .setOngoing(true)
            .build()

    fun update(context: Context, text: String) {
        context.getSystemService(NotificationManager::class.java).notify(NOTIFICATION_ID, build(context, text))
    }

    private const val CHANNEL_ID = "anyconnect_mobile_vpn"
}
