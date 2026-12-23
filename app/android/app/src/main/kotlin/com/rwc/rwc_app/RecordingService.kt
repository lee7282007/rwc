package com.rwc.rwc_app

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.IBinder

/**
 * Keeps the microphone available while a meeting is recorded.
 *
 * Android lets an app use the microphone in the background only while a
 * foreground service of the microphone type is running, and shows it as an
 * ongoing notification. The recording itself happens in the app; this
 * service only holds that permission open from the first segment to the
 * last. It must be started while the app is on screen — Android refuses to
 * start a microphone service from the background.
 */
class RecordingService : Service() {
    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        val notification = buildNotification()
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            startForeground(NOTIFICATION_ID, notification, ServiceInfo.FOREGROUND_SERVICE_TYPE_MICROPHONE)
        } else {
            startForeground(NOTIFICATION_ID, notification)
        }
        // If the system kills the app, the recording is over; recovery on the
        // next launch picks up the segments. Restarting the service alone
        // would only leave a notification with nothing recording behind it.
        return START_NOT_STICKY
    }

    private fun buildNotification(): Notification {
        val launch = packageManager.getLaunchIntentForPackage(packageName)?.apply {
            flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
        }
        val tap = launch?.let {
            PendingIntent.getActivity(
                this, 0, it,
                PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
            )
        }
        val builder = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            val manager = getSystemService(NotificationManager::class.java)
            if (manager.getNotificationChannel(CHANNEL_ID) == null) {
                manager.createNotificationChannel(
                    NotificationChannel(CHANNEL_ID, "会议录音", NotificationManager.IMPORTANCE_LOW).apply {
                        description = "录音进行中时显示"
                        setShowBadge(false)
                    },
                )
            }
            Notification.Builder(this, CHANNEL_ID)
        } else {
            @Suppress("DEPRECATION")
            Notification.Builder(this)
        }
        return builder
            .setSmallIcon(R.mipmap.ic_launcher)
            .setContentTitle("任我存正在录音")
            .setContentText("锁屏也会继续录。回到 App 点「停止」结束。")
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .apply { if (tap != null) setContentIntent(tap) }
            .build()
    }

    companion object {
        private const val CHANNEL_ID = "renwocun_recording"
        private const val NOTIFICATION_ID = 7301
    }
}
