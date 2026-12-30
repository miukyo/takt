package takt.modules.androidaudio

import android.media.AudioManager
import android.os.Build
import dev.mygo.NativeBuffer
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicReference

internal object AAudioExclusiveBridge {
    val loaded: Boolean = try {
        System.loadLibrary("takt_aaudio")
        true
    } catch (_: Throwable) {
        false
    }

    external fun nativeOpen(
        sampleRate: Int,
        channels: Int,
        sourceBits: Int,
        deviceId: Int,
        outMeta: IntArray,
    ): Long

    external fun nativeWrite(handle: Long, directAddr: Long, byteCount: Int): Int
    external fun nativeStart(handle: Long)
    external fun nativePause(handle: Long)
    external fun nativeFlush(handle: Long)
    external fun nativeStop(handle: Long)
    external fun nativeClose(handle: Long)
    external fun nativePlayedFrames(handle: Long): Long
}

internal object ExclusiveTransport {
    fun isAvailable(): Boolean =
        Build.VERSION.SDK_INT >= Build.VERSION_CODES.O_MR1 && AAudioExclusiveBridge.loaded

    fun tryOpen(
        audioManager: AudioManager,
        cfg: StreamConfig,
        target: ResolvedDevice,
        onStatusChanged: (OutputStatus) -> Unit,
    ): Result<Stream> {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O_MR1) {
            return Result.failure(IllegalStateException("AAudio exclusive requires Android 8.1+"))
        }
        if (!AAudioExclusiveBridge.loaded) {
            return Result.failure(IllegalStateException("AAudio exclusive library unavailable"))
        }
        if (target.kind != DeviceKind.DEVICE_WIRED && target.kind != DeviceKind.DEVICE_USB) {
            return Result.failure(IllegalStateException("AAudio exclusive requires wired or USB output"))
        }
        val channels = cfg.channels.coerceIn(1, 2)
        val bits = when {
            cfg.sourceBits <= 16 -> 16
            cfg.sourceBits <= 24 -> 24
            else -> 32
        }
        val meta = IntArray(2)
        return try {
            val handle = AAudioExclusiveBridge.nativeOpen(
                cfg.sampleRate,
                channels,
                bits,
                target.id,
                meta,
            )
            if (handle == 0L) {
                return Result.failure(IllegalStateException("AAudio exclusive open returned null handle"))
            }
            val sampleFormat = when (meta[0]) {
                1 -> SampleFormat.FORMAT_PCM16
                3 -> SampleFormat.FORMAT_PCM24
                4 -> SampleFormat.FORMAT_PCM32
                2 -> SampleFormat.FORMAT_FLOAT32
                else -> SampleFormat.FORMAT_PCM16
            }
            val bitDepth = when (sampleFormat) {
                SampleFormat.FORMAT_PCM16 -> 16
                SampleFormat.FORMAT_PCM24 -> 24
                SampleFormat.FORMAT_PCM32, SampleFormat.FORMAT_FLOAT32 -> 32
            }
            val actualDevId = if (meta[1] > 0) meta[1] else target.id
            val actualInfo = AudioRouting.findById(audioManager, actualDevId)
            val resolvedName = actualInfo?.let { AudioRouting.displayName(it.first, it.second) } ?: target.name
            val resolvedKind = actualInfo?.second ?: target.kind
            val initial = OutputStatus(
                active = true,
                deviceID = actualDevId,
                deviceName = resolvedName,
                deviceKind = resolvedKind,
                transport = TransportKind.TRANSPORT_A_AUDIO_EXCLUSIVE,
                outputFormat = sampleFormat,
                outputSampleRate = cfg.sampleRate,
                outputBitDepth = bitDepth,
                sourceSampleRate = cfg.sampleRate,
                sourceBitDepth = cfg.sourceBits,
                bitPerfect = true,
                directPath = true,
                dspBypassed = true,
                fallbackReason = "",
            )
            Result.success(AAudioExclusiveStream(handle, initial, onStatusChanged))
        } catch (e: Throwable) {
            Result.failure(e)
        }
    }
}

private class AAudioExclusiveStream(
    private var handle: Long,
    initial: OutputStatus,
    private val onStatusChanged: (OutputStatus) -> Unit,
) : Stream {
    private val closed = AtomicBoolean(false)
    private val statusRef = AtomicReference(initial)

    init {
        onStatusChanged(initial)
    }

    override fun write(buf: NativeBuffer, byteCount: Int): Int {
        if (closed.get() || handle == 0L) return 0
        val count = byteCount.coerceAtMost(buf.size)
        if (count <= 0) return 0
        val n = AAudioExclusiveBridge.nativeWrite(handle, buf.address, count)
        if (n < 0 && !closed.get()) {
            throw AndroidaudioException(AndroidaudioError.DISCONNECTED, "AAudio exclusive write failed: $n")
        }
        return if (n < 0) 0 else n
    }

    override fun play() {
        if (closed.get() || handle == 0L) return
        AAudioExclusiveBridge.nativeStart(handle)
    }

    override fun pause() {
        if (closed.get() || handle == 0L) return
        AAudioExclusiveBridge.nativePause(handle)
    }

    override fun flush() {
        if (closed.get() || handle == 0L) return
        AAudioExclusiveBridge.nativeFlush(handle)
    }

    override fun stop() {
        if (closed.get() || handle == 0L) return
        AAudioExclusiveBridge.nativeStop(handle)
    }

    override fun setVolume(gain: Float) {
        // Unity gain is always preserved in bit-perfect exclusive mode.
    }

    override fun playedFrames(): Long {
        if (closed.get() || handle == 0L) return 0L
        return AAudioExclusiveBridge.nativePlayedFrames(handle)
    }

    override fun setPreferredDevice(deviceID: Int) {
        // Exclusive streams are pinned to the opened device; the Go manager reopens on route changes.
        throw AndroidaudioException(
            AndroidaudioError.DISCONNECTED,
            "Reopen required to switch device in AAudio exclusive mode",
        )
    }

    override fun status(): OutputStatus = statusRef.get()

    override fun close() {
        if (!closed.compareAndSet(false, true)) return
        val h = handle
        handle = 0L
        if (h != 0L) {
            AAudioExclusiveBridge.nativeClose(h)
        }
        val inactive = statusRef.get().copy(active = false, bitPerfect = false, dspBypassed = false)
        statusRef.set(inactive)
        onStatusChanged(inactive)
    }
}
