package takt.modules.androidaudio

import android.app.Service
import android.content.Context
import android.content.Intent
import android.os.IBinder

/**
 * Lightweight non-foreground service whose only job is to receive Android's
 * onTaskRemoved callback when the user swipes Takt away from Recents.
 *
 * MyGo's BackgroundAudioService does not override onTaskRemoved, so without
 * this hook the mediaPlayback foreground service keeps playing audio even
 * after the app is closed from the Recents screen.
 */
class TaskRemovalService : Service() {
    companion object {
        @Volatile
        private var onRemoved: (() -> Unit)? = null

        fun setCallback(cb: (() -> Unit)?) {
            onRemoved = cb
        }

        fun ensureStarted(context: Context) {
            try {
                context.startService(Intent(context, TaskRemovalService::class.java))
            } catch (_: Throwable) {
                // Ignore background-start restrictions; the hook will be armed on next foreground start/play.
            }
        }

        fun stop(context: Context) {
            try {
                context.stopService(Intent(context, TaskRemovalService::class.java))
            } catch (_: Throwable) {
            }
        }
    }

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int =
        START_NOT_STICKY

    override fun onTaskRemoved(rootIntent: Intent?) {
        onRemoved?.invoke()
        stopSelf()
    }
}
