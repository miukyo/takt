package takt.modules.androidupdater

import android.app.Activity
import android.app.Application
import android.content.ActivityNotFoundException
import android.content.Intent
import android.content.pm.PackageInfo
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.provider.Settings
import androidx.core.content.FileProvider
import androidx.core.content.pm.PackageInfoCompat
import dev.mygo.Native
import dev.mygo.NativeCloser
import java.io.File

private const val UPDATES_CACHE_SUBDIR = "updates"
private const val APK_MIME_TYPE = "application/vnd.android.package-archive"

fun makeInstaller(): Installer = AndroidInstaller()

private class AndroidInstaller : Installer {
    override fun deviceInfo(): DeviceInfo {
        val context = Native.context
        val pkg = context.packageName
        val info: PackageInfo? = runCatching {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                context.packageManager.getPackageInfo(pkg, PackageManager.PackageInfoFlags.of(0))
            } else {
                @Suppress("DEPRECATION")
                context.packageManager.getPackageInfo(pkg, 0)
            }
        }.getOrNull()
        val versionName = info?.versionName ?: ""
        val versionCode = info?.let { PackageInfoCompat.getLongVersionCode(it) } ?: 0L
        val cacheDir = File(context.cacheDir, UPDATES_CACHE_SUBDIR).apply { mkdirs() }
        return DeviceInfo(
            packageName = pkg,
            versionName = versionName,
            versionCode = versionCode,
            sdkInt = Build.VERSION.SDK_INT,
            supportedABIs = Build.SUPPORTED_ABIS.toList(),
            cacheDir = cacheDir.absolutePath,
        )
    }

    override fun canRequestPackageInstalls(): Boolean {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return true
        return Native.context.packageManager.canRequestPackageInstalls()
    }

    override fun openInstallPermissionSettings() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return
        val context = Native.context
        val intent = Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES)
            .setData(Uri.parse("package:${context.packageName}"))
        try {
            Native.onMain {
                val act = Native.activity
                if (act != null) {
                    act.startActivity(intent)
                } else {
                    context.startActivity(intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
                }
            }
        } catch (_: ActivityNotFoundException) {
            throw AndroidupdaterException(AndroidupdaterError.SETTINGS_UNAVAILABLE)
        } catch (_: SecurityException) {
            throw AndroidupdaterException(AndroidupdaterError.SETTINGS_UNAVAILABLE)
        }
    }

    override fun watchAppResume(onResume: (Boolean) -> Unit): AutoCloseable {
        val app = Native.context.applicationContext as Application
        val callback = object : Application.ActivityLifecycleCallbacks {
            override fun onActivityResumed(activity: Activity) {
                runCatching { onResume(canRequestPackageInstalls()) }
            }

            override fun onActivityCreated(activity: Activity, savedInstanceState: Bundle?) {}
            override fun onActivityStarted(activity: Activity) {}
            override fun onActivityPaused(activity: Activity) {}
            override fun onActivityStopped(activity: Activity) {}
            override fun onActivitySaveInstanceState(activity: Activity, outState: Bundle) {}
            override fun onActivityDestroyed(activity: Activity) {}
        }
        app.registerActivityLifecycleCallbacks(callback)
        return NativeCloser {
            app.unregisterActivityLifecycleCallbacks(callback)
        }
    }

    override fun verifyAPKPackage(path: String) {
        val file = File(path)
        if (!file.exists() || !file.isFile || file.length() <= 0L) {
            throw AndroidupdaterException(AndroidupdaterError.FILE_MISSING)
        }
        val context = Native.context
        val archive = runCatching {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                context.packageManager.getPackageArchiveInfo(
                    file.absolutePath,
                    PackageManager.PackageInfoFlags.of(0),
                )
            } else {
                @Suppress("DEPRECATION")
                context.packageManager.getPackageArchiveInfo(file.absolutePath, 0)
            }
        }.getOrNull()
        if (archive?.packageName == null || archive.packageName != context.packageName) {
            throw AndroidupdaterException(AndroidupdaterError.PACKAGE_MISMATCH)
        }
    }

    override fun installAPK(path: String, bypassPermissionCheck: Boolean) {
        if (!bypassPermissionCheck && !canRequestPackageInstalls()) {
            throw AndroidupdaterException(AndroidupdaterError.PERMISSION_REQUIRED)
        }
        verifyAPKPackage(path)
        val context = Native.context
        val file = File(path)
        val uri = FileProvider.getUriForFile(context, "${context.packageName}.takt.updates", file)
        Native.onMain {
            val act = Native.activity
            @Suppress("DEPRECATION")
            val installIntent = Intent(Intent.ACTION_INSTALL_PACKAGE)
                .setDataAndType(uri, APK_MIME_TYPE)
                .putExtra(Intent.EXTRA_NOT_UNKNOWN_SOURCE, true)
                .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
            try {
                if (act != null) {
                    act.startActivity(installIntent)
                } else {
                    context.startActivity(installIntent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
                }
            } catch (_: ActivityNotFoundException) {
                val viewIntent = Intent(Intent.ACTION_VIEW)
                    .setDataAndType(uri, APK_MIME_TYPE)
                    .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                if (act != null) {
                    act.startActivity(viewIntent)
                } else {
                    context.startActivity(viewIntent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
                }
            }
        }
    }
}
