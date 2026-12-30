package takt.modules.androidscreen

import android.app.Activity
import android.app.Application
import android.os.Bundle
import android.view.WindowManager
import dev.mygo.Native
import java.util.concurrent.atomic.AtomicBoolean

fun makeController(): Controller = AndroidScreenController()

private class AndroidScreenController : Controller {
    private val keepOn = AtomicBoolean(false)
    private val callbackRegistered = AtomicBoolean(false)

    private val lifecycleCallbacks = object : Application.ActivityLifecycleCallbacks {
        override fun onActivityStarted(activity: Activity) {
            apply(activity, keepOn.get())
        }

        override fun onActivityResumed(activity: Activity) {
            apply(activity, keepOn.get())
        }

        override fun onActivityCreated(activity: Activity, savedInstanceState: Bundle?) {}
        override fun onActivityPaused(activity: Activity) {}
        override fun onActivityStopped(activity: Activity) {}
        override fun onActivitySaveInstanceState(activity: Activity, outState: Bundle) {}
        override fun onActivityDestroyed(activity: Activity) {}
    }

    private fun ensureLifecycleCallback() {
        if (callbackRegistered.compareAndSet(false, true)) {
            val app = Native.context.applicationContext as? Application
            if (app != null) {
                app.registerActivityLifecycleCallbacks(lifecycleCallbacks)
            } else {
                callbackRegistered.set(false)
            }
        }
    }

    private fun apply(activity: Activity?, on: Boolean) {
        val window = activity?.window ?: return
        runCatching {
            if (on) {
                window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
            } else {
                window.clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
            }
        }
    }

    override fun setKeepScreenOn(on: Boolean) {
        keepOn.set(on)
        ensureLifecycleCallback()
        Native.onMain {
            apply(Native.activity, keepOn.get())
        }
    }
}
