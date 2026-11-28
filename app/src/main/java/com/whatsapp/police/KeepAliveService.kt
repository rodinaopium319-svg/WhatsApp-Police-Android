package com.whatsapp.police

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.Service
import android.content.Intent
import android.os.Build
import android.os.IBinder
import android.util.Log
import java.io.File

/**
 * Keeps the WhatsApp connection alive while the app is in the background, so
 * messages keep arriving without reopening it. The bridge object itself lives
 * in MainActivity.bridge; this service only keeps the process running.
 */
class KeepAliveService : Service() {

    companion object {
        private const val CHANNEL = "whatsapp-police"
        private const val NOTIF_ID = 1
    }

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        startForeground(NOTIF_ID, notification())
        ensureBridge()
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        ensureBridge()
        return START_STICKY
    }

    private fun ensureBridge() {
        if (MainActivity.bridge != null || MainActivity.starting) return
        MainActivity.starting = true
        Thread {
            try {
                val dir = File(filesDir, "wa").absolutePath
                val b = wabridge.Wabridge.newBridge(dir, object : wabridge.EventHandler {
                    override fun onEvent(json: String) {
                        MainActivity.eventSink?.invoke(json)
                    }
                })
                MainActivity.bridge = b
                b.start()
            } catch (e: Exception) {
                Log.e("WhatsAppPolice", "bridge start failed", e)
                MainActivity.eventSink?.invoke("{\"type\":\"pair_error\",\"error\":\"Could not start the connection - restart the app\"}")
            } finally {
                MainActivity.starting = false
            }
        }.start()
    }

    private fun notification(): Notification {
        if (Build.VERSION.SDK_INT >= 26) {
            val nm = getSystemService(NotificationManager::class.java)
            if (nm.getNotificationChannel(CHANNEL) == null) {
                val ch = NotificationChannel(CHANNEL, "Connection", NotificationManager.IMPORTANCE_LOW)
                ch.setShowBadge(false)
                nm.createNotificationChannel(ch)
            }
        }
        val b = if (Build.VERSION.SDK_INT >= 26) Notification.Builder(this, CHANNEL) else Notification.Builder(this)
        return b.setContentTitle("WhatsApp Police")
            .setContentText("Connected - messages arrive in the background")
            .setSmallIcon(android.R.drawable.stat_notify_chat)
            .setOngoing(true)
            .build()
    }
}
