package takt.modules.androidaudio

import android.content.Context
import android.media.AudioDeviceCallback
import android.media.AudioDeviceInfo
import android.media.AudioFormat
import android.media.AudioManager
import android.os.Handler
import android.os.Looper
import dev.mygo.Native
import dev.mygo.NativeCloser
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.atomic.AtomicReference

fun makeEngine(): Engine = AndroidAudioEngine()

private class AndroidAudioEngine : Engine {
    private val audioManager: AudioManager
        get() = Native.context.getSystemService(Context.AUDIO_SERVICE) as AudioManager

    private val prefsRef = AtomicReference(
        Preferences(
            preferredDeviceID = 0,
            bitPerfectMode = BitPerfectMode.BIT_PERFECT_OFF,
            precisionMode = PrecisionMode.PRECISION_AUTO,
        ),
    )

    private val statusRef = AtomicReference(
        OutputStatus(
            active = false,
            deviceID = 0,
            deviceName = "Phone Speaker",
            deviceKind = DeviceKind.DEVICE_PHONE,
            transport = TransportKind.TRANSPORT_AUDIO_TRACK,
            outputFormat = SampleFormat.FORMAT_PCM16,
            outputSampleRate = 0,
            outputBitDepth = 0,
            sourceSampleRate = 0,
            sourceBitDepth = 0,
            bitPerfect = false,
            directPath = false,
            dspBypassed = false,
            fallbackReason = "",
        ),
    )

    private val deviceListeners = CopyOnWriteArrayList<(List<OutputDevice>) -> Unit>()
    private val statusListeners = CopyOnWriteArrayList<(OutputStatus) -> Unit>()
    private val taskRemovedListeners = CopyOnWriteArrayList<() -> Unit>()
    private val callbackHandler = Handler(Looper.getMainLooper())
    private val callbackRegistered = AtomicReference(false)

    private val deviceCallback = object : AudioDeviceCallback() {
        override fun onAudioDevicesAdded(addedDevices: Array<AudioDeviceInfo>) {
            if (addedDevices.any { it.isSink }) {
                notifyDevicesChanged()
            }
        }

        override fun onAudioDevicesRemoved(removedDevices: Array<AudioDeviceInfo>) {
            if (removedDevices.any { it.isSink }) {
                notifyDevicesChanged()
            }
        }
    }

    private fun ensureDeviceCallback() {
        if (callbackRegistered.compareAndSet(false, true)) {
            try {
                audioManager.registerAudioDeviceCallback(deviceCallback, callbackHandler)
            } catch (_: Throwable) {
                callbackRegistered.set(false)
            }
        }
    }

    private fun maybeUnregisterDeviceCallback() {
        if (deviceListeners.isEmpty() && callbackRegistered.compareAndSet(true, false)) {
            try {
                audioManager.unregisterAudioDeviceCallback(deviceCallback)
            } catch (_: Throwable) {
            }
        }
    }

    private fun notifyDevicesChanged() {
        val list = AudioRouting.listOutputs(audioManager, prefsRef.get().preferredDeviceID)
        for (cb in deviceListeners) {
            try {
                cb(list)
            } catch (_: Throwable) {
            }
        }
    }

    private fun publishStatus(next: OutputStatus) {
        statusRef.set(next)
        for (cb in statusListeners) {
            try {
                cb(next)
            } catch (_: Throwable) {
            }
        }
    }

    override fun listOutputs(): List<OutputDevice> =
        AudioRouting.listOutputs(audioManager, prefsRef.get().preferredDeviceID)

    override fun watchDevices(onChange: (List<OutputDevice>) -> Unit): AutoCloseable {
        deviceListeners.add(onChange)
        ensureDeviceCallback()
        try {
            onChange(listOutputs())
        } catch (_: Throwable) {
        }
        return NativeCloser {
            deviceListeners.remove(onChange)
            maybeUnregisterDeviceCallback()
        }
    }

    override fun setPreferences(prefs: Preferences) {
        val prev = prefsRef.getAndSet(prefs)
        if (prev.preferredDeviceID != prefs.preferredDeviceID && deviceListeners.isNotEmpty()) {
            notifyDevicesChanged()
        }
    }

    override fun status(): OutputStatus = statusRef.get()

    override fun watchStatus(onChange: (OutputStatus) -> Unit): AutoCloseable {
        statusListeners.add(onChange)
        try {
            onChange(statusRef.get())
        } catch (_: Throwable) {
        }
        return NativeCloser {
            statusListeners.remove(onChange)
        }
    }

    override fun watchTaskRemoved(onRemoved: () -> Unit): AutoCloseable {
        taskRemovedListeners.add(onRemoved)
        TaskRemovalService.setCallback {
            for (cb in taskRemovedListeners) {
                try {
                    cb()
                } catch (_: Throwable) {
                }
            }
        }
        return NativeCloser {
            taskRemovedListeners.remove(onRemoved)
            if (taskRemovedListeners.isEmpty()) {
                TaskRemovalService.setCallback(null)
                TaskRemovalService.stop(Native.context)
            }
        }
    }

    override fun openStream(cfg: StreamConfig): Stream {
        if (taskRemovedListeners.isNotEmpty()) {
            TaskRemovalService.ensureStarted(Native.context)
        }
        val prefs = prefsRef.get()
        val am = audioManager
        val target = AudioRouting.resolveTarget(am, prefs.preferredDeviceID)
        val channels = cfg.channels.coerceIn(1, 2)
        val explicitPreferred = if (prefs.preferredDeviceID > 0 && target.info?.id == prefs.preferredDeviceID) {
            target.info
        } else {
            null
        }
        var fallbackReason = ""

        val tryBitPerfect = cfg.lossless &&
            prefs.bitPerfectMode != BitPerfectMode.BIT_PERFECT_OFF &&
            target.kind != DeviceKind.DEVICE_PHONE

        if (tryBitPerfect) {
            val tryUsbMixer = (prefs.bitPerfectMode == BitPerfectMode.BIT_PERFECT_AUTO ||
                prefs.bitPerfectMode == BitPerfectMode.BIT_PERFECT_USB_ANDROID) &&
                target.kind == DeviceKind.DEVICE_USB
            if (tryUsbMixer) {
                val res = MixerTransport.tryOpen(am, cfg, target, ::publishStatus)
                if (res.isSuccess) return res.getOrThrow()
                fallbackReason = res.exceptionOrNull()?.message.orEmpty()
            } else if (prefs.bitPerfectMode == BitPerfectMode.BIT_PERFECT_USB_ANDROID) {
                fallbackReason = "USB bit-perfect requires a USB DAC"
            }

            val tryExclusive = prefs.bitPerfectMode == BitPerfectMode.BIT_PERFECT_EXCLUSIVE ||
                (prefs.bitPerfectMode == BitPerfectMode.BIT_PERFECT_AUTO &&
                    (target.kind == DeviceKind.DEVICE_WIRED || target.kind == DeviceKind.DEVICE_USB))
            if (tryExclusive) {
                val res = ExclusiveTransport.tryOpen(am, cfg, target, ::publishStatus)
                if (res.isSuccess) return res.getOrThrow()
                val exMsg = res.exceptionOrNull()?.message.orEmpty()
                fallbackReason = if (fallbackReason.isEmpty()) exMsg else "$fallbackReason; $exMsg"
            } else if (prefs.bitPerfectMode == BitPerfectMode.BIT_PERFECT_EXCLUSIVE && fallbackReason.isEmpty()) {
                fallbackReason = "AAudio exclusive requires wired or USB output"
            }
        } else if (prefs.bitPerfectMode != BitPerfectMode.BIT_PERFECT_OFF) {
            fallbackReason = when {
                target.kind == DeviceKind.DEVICE_PHONE -> "Built-in speaker uses safe 16-bit output"
                !cfg.lossless -> "Bit-perfect applies to lossless tracks"
                else -> ""
            }
        }

        val negotiated = OutputNegotiator.negotiate(am, cfg, prefs, target, fallbackReason)
        try {
            val track = AudioTrackTransport.buildTrack(
                sampleRate = cfg.sampleRate,
                channels = channels,
                encoding = negotiated.androidEncoding,
                preferredDevice = explicitPreferred,
            )
            return AudioTrackTransport(
                audioManager = am,
                track = track,
                cfg = cfg,
                sampleFormat = negotiated.sampleFormat,
                bitDepth = negotiated.bitDepth,
                initialTransport = negotiated.transport,
                initialDirectPath = negotiated.directPath,
                initialBitPerfect = false,
                initialDevice = target,
                initialFallbackReason = negotiated.fallbackReason,
                onStatusChanged = ::publishStatus,
            )
        } catch (_: Throwable) {
            // Last-resort safe 16-bit PCM fallback.
            val track = AudioTrackTransport.buildTrack(
                sampleRate = cfg.sampleRate,
                channels = channels,
                encoding = AudioFormat.ENCODING_PCM_16BIT,
                preferredDevice = explicitPreferred,
            )
            return AudioTrackTransport(
                audioManager = am,
                track = track,
                cfg = cfg,
                sampleFormat = SampleFormat.FORMAT_PCM16,
                bitDepth = 16,
                initialTransport = TransportKind.TRANSPORT_AUDIO_TRACK,
                initialDirectPath = false,
                initialBitPerfect = false,
                initialDevice = target,
                initialFallbackReason = negotiated.fallbackReason.ifEmpty {
                    "Fell back to safe 16-bit AudioTrack"
                },
                onStatusChanged = ::publishStatus,
            )
        }
    }
}
