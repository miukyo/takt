package takt.modules.androidaudio

import android.media.AudioAttributes
import android.media.AudioDeviceInfo
import android.media.AudioFormat
import android.media.AudioManager
import android.media.AudioRouting as AndroidAudioRouting
import android.media.AudioTimestamp
import android.media.AudioTrack
import android.os.Build
import android.os.Handler
import android.os.Looper
import dev.mygo.NativeBuffer
import java.nio.ByteOrder
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicReference

internal class AudioTrackTransport(
    private val audioManager: AudioManager,
    private val track: AudioTrack,
    private val cfg: StreamConfig,
    private val sampleFormat: SampleFormat,
    private val bitDepth: Int,
    private val initialTransport: TransportKind,
    private val initialDirectPath: Boolean,
    private val initialBitPerfect: Boolean,
    private val initialDevice: ResolvedDevice,
    private val initialFallbackReason: String,
    private val verifyBitPerfectMixer: (() -> Boolean)? = null,
    private val onCloseCleanup: (() -> Unit)? = null,
    private val onStatusChanged: (OutputStatus) -> Unit,
) : Stream {
    private val channels = cfg.channels.coerceIn(1, 2)
    private val frameBytes = channels * OutputNegotiator.bytesPerSample(sampleFormat)
    private val closed = AtomicBoolean(false)
    private val stopping = AtomicBoolean(false)
    private val paused = AtomicBoolean(true)

    private val writeLock = Object()
    private var activeWrites = 0

    private val frameLock = Object()
    private var lastRawHead = 0L
    private var headWrapOffset = 0L
    private val timestamp = AudioTimestamp()

    private val statusRef = AtomicReference(
        OutputStatus(
            active = true,
            deviceID = initialDevice.id,
            deviceName = initialDevice.name,
            deviceKind = initialDevice.kind,
            transport = initialTransport,
            outputFormat = sampleFormat,
            outputSampleRate = cfg.sampleRate,
            outputBitDepth = bitDepth,
            sourceSampleRate = cfg.sampleRate,
            sourceBitDepth = cfg.sourceBits,
            bitPerfect = initialBitPerfect,
            directPath = initialDirectPath,
            dspBypassed = initialBitPerfect,
            fallbackReason = initialFallbackReason,
        ),
    )

    private val mainHandler = Handler(Looper.getMainLooper())
    private val routingListener = AndroidAudioRouting.OnRoutingChangedListener { router ->
        if (closed.get()) return@OnRoutingChangedListener
        val routed = router.routedDevice ?: return@OnRoutingChangedListener
        refreshRoutingStatus(routed)
    }

    init {
        try {
            track.addOnRoutingChangedListener(routingListener, mainHandler)
        } catch (_: Throwable) {
        }
        if (initialBitPerfect) {
            try {
                track.setVolume(1.0f)
            } catch (_: Throwable) {
            }
        }
        onStatusChanged(statusRef.get())
    }

    private fun refreshRoutingStatus(routed: AudioDeviceInfo) {
        val kind = AudioRouting.classify(routed) ?: return
        val name = AudioRouting.displayName(routed, kind)
        val prev = statusRef.get()
        var bitPerfect = prev.bitPerfect
        var dspBypassed = prev.dspBypassed
        var transport = prev.transport
        var fallback = prev.fallbackReason

        if (prev.bitPerfect) {
            val stillExpectedDevice = prev.deviceID == 0 || routed.id == prev.deviceID
            val mixerOk = verifyBitPerfectMixer?.invoke() ?: true
            if (!stillExpectedDevice || !mixerOk) {
                bitPerfect = false
                dspBypassed = false
                transport = TransportKind.TRANSPORT_AUDIO_TRACK
                fallback = if (!stillExpectedDevice) {
                    "Output route changed away from bit-perfect USB device"
                } else {
                    "USB bit-perfect mixer bypassed by system"
                }
            }
        }

        val next = prev.copy(
            deviceID = routed.id,
            deviceName = name,
            deviceKind = kind,
            transport = transport,
            bitPerfect = bitPerfect,
            dspBypassed = dspBypassed,
            fallbackReason = fallback,
        )
        if (next != prev) {
            statusRef.set(next)
            onStatusChanged(next)
        }
    }

    override fun write(buf: NativeBuffer, byteCount: Int): Int {
        if (closed.get()) return 0
        val aligned = (byteCount.coerceAtMost(buf.size) / frameBytes) * frameBytes
        if (aligned <= 0) return 0

        synchronized(writeLock) {
            if (closed.get() || stopping.get() || paused.get()) {
                return 0
            }
            activeWrites++
        }
        try {
            if (!closed.get() && !stopping.get() && !paused.get() && track.playState != AudioTrack.PLAYSTATE_PLAYING) {
                try {
                    track.play()
                } catch (_: Throwable) {
                }
            }
            val slice = buf.bytes.duplicate().order(ByteOrder.LITTLE_ENDIAN)
            slice.clear()
            slice.limit(aligned)
            var total = 0
            while (total < aligned && !closed.get() && !stopping.get() && !paused.get()) {
                val n = track.write(slice, aligned - total, AudioTrack.WRITE_BLOCKING)
                if (n > 0) {
                    total += n
                } else if (n == 0) {
                    break
                } else if (n == AudioTrack.ERROR_DEAD_OBJECT) {
                    if (closed.get() || stopping.get() || paused.get()) {
                        return total
                    }
                    throw AndroidaudioException(AndroidaudioError.DISCONNECTED, "AudioTrack disconnected")
                } else {
                    if (closed.get() || stopping.get() || paused.get()) {
                        return total
                    }
                    throw IllegalStateException("AudioTrack write failed: $n")
                }
            }
            return total
        } finally {
            synchronized(writeLock) {
                activeWrites--
                if (activeWrites == 0) {
                    writeLock.notifyAll()
                }
            }
        }
    }

    override fun play() {
        if (closed.get()) return
        stopping.set(false)
        paused.set(false)
        track.play()
        val routed = try {
            track.routedDevice
        } catch (_: Throwable) {
            null
        }
        if (routed != null) {
            refreshRoutingStatus(routed)
        }
    }

    override fun pause() {
        if (closed.get()) return
        paused.set(true)
        try {
            if (track.playState == AudioTrack.PLAYSTATE_PLAYING) {
                track.pause()
            }
        } catch (_: Throwable) {
        }
    }

    override fun flush() {
        if (closed.get()) return
        val wasPaused = paused.get()
        stopping.set(true)
        try {
            if (track.playState == AudioTrack.PLAYSTATE_PLAYING) {
                track.pause()
            }
            track.flush()
        } catch (_: Throwable) {
        }
        synchronized(frameLock) {
            lastRawHead = 0L
            headWrapOffset = 0L
        }
        waitForWrites()
        stopping.set(false)
        paused.set(wasPaused)
        if (!wasPaused && !closed.get()) {
            try {
                track.play()
            } catch (_: Throwable) {
            }
        }
    }

    override fun stop() {
        if (closed.get()) return
        stopping.set(true)
        paused.set(true)
        try {
            track.pause()
            track.flush()
            track.stop()
        } catch (_: Throwable) {
        }
    }

    override fun setVolume(gain: Float) {
        if (closed.get()) return
        if (statusRef.get().dspBypassed) {
            return
        }
        try {
            track.setVolume(gain.coerceIn(0f, 1f))
        } catch (_: Throwable) {
        }
    }

    override fun playedFrames(): Long {
        if (closed.get()) return 0L
        synchronized(frameLock) {
            val raw = track.playbackHeadPosition.toLong() and 0xFFFFFFFFL
            if (raw < lastRawHead) {
                // Only count as 32-bit wrap if raw jumped back sharply from near max uint32.
                if (lastRawHead - raw > (1L shl 31)) {
                    headWrapOffset += 1L shl 32
                }
            }
            lastRawHead = raw
            val headFrames = headWrapOffset + raw
            return try {
                if (track.getTimestamp(timestamp) && timestamp.framePosition >= 0L) {
                    val tsFrames = timestamp.framePosition
                    if (tsFrames <= headFrames + cfg.sampleRate.toLong()) {
                        maxOf(tsFrames, headFrames)
                    } else {
                        headFrames
                    }
                } else {
                    headFrames
                }
            } catch (_: Throwable) {
                headFrames
            }
        }
    }

    override fun setPreferredDevice(deviceID: Int) {
        if (closed.get()) return
        val targetDevice: AudioDeviceInfo?
        val resolved: ResolvedDevice
        if (deviceID > 0) {
            val found = AudioRouting.findById(audioManager, deviceID)
                ?: throw AndroidaudioException(AndroidaudioError.NO_DEVICE, "Output device $deviceID not found")
            targetDevice = found.first
            resolved = ResolvedDevice(
                info = found.first,
                id = found.first.id,
                name = AudioRouting.displayName(found.first, found.second),
                kind = found.second,
            )
        } else {
            targetDevice = null
            resolved = AudioRouting.resolveTarget(audioManager, 0)
        }
        track.setPreferredDevice(targetDevice)
        val routed = try {
            track.routedDevice
        } catch (_: Throwable) {
            null
        }
        if (routed != null) {
            refreshRoutingStatus(routed)
        } else {
            val prev = statusRef.get()
            val next = prev.copy(
                deviceID = resolved.id,
                deviceName = resolved.name,
                deviceKind = resolved.kind,
            )
            statusRef.set(next)
            onStatusChanged(next)
        }
    }

    override fun status(): OutputStatus = statusRef.get()

    private fun waitForWrites() {
        synchronized(writeLock) {
            while (activeWrites > 0) {
                try {
                    writeLock.wait(250)
                } catch (_: InterruptedException) {
                    break
                }
            }
        }
    }

    override fun close() {
        if (!closed.compareAndSet(false, true)) return
        stopping.set(true)
        paused.set(true)
        try {
            track.removeOnRoutingChangedListener(routingListener)
        } catch (_: Throwable) {
        }
        // Unblock any in-flight blocking write BEFORE waiting and releasing.
        try {
            track.pause()
            track.flush()
            track.stop()
        } catch (_: Throwable) {
        }
        waitForWrites()
        try {
            track.release()
        } catch (_: Throwable) {
        }
        try {
            onCloseCleanup?.invoke()
        } catch (_: Throwable) {
        }
        val inactive = statusRef.get().copy(active = false, bitPerfect = false, dspBypassed = false)
        statusRef.set(inactive)
        onStatusChanged(inactive)
    }

    companion object {
        fun buildTrack(
            sampleRate: Int,
            channels: Int,
            encoding: Int,
            preferredDevice: AudioDeviceInfo?,
        ): AudioTrack {
            val ch = channels.coerceIn(1, 2)
            val channelMask = if (ch == 1) AudioFormat.CHANNEL_OUT_MONO else AudioFormat.CHANNEL_OUT_STEREO
            val sampleBytes = OutputNegotiator.encodingBitDepth(encoding) / 8
            val frameBytes = ch * sampleBytes
            val minBuf = AudioTrack.getMinBufferSize(sampleRate, channelMask, encoding)
            if (minBuf <= 0) {
                throw AndroidaudioException(
                    AndroidaudioError.UNSUPPORTED_FORMAT,
                    "Unsupported AudioTrack format: rate=$sampleRate ch=$ch enc=$encoding err=$minBuf",
                )
            }
            val bytes350ms = (sampleRate * 350L / 1000L).toInt() * frameBytes
            val rawSize = maxOf(minBuf * 2, bytes350ms)
            val alignedSize = ((rawSize + frameBytes - 1) / frameBytes) * frameBytes
            val format = AudioFormat.Builder()
                .setSampleRate(sampleRate)
                .setChannelMask(channelMask)
                .setEncoding(encoding)
                .build()
            val attrs = AudioAttributes.Builder()
                .setUsage(AudioAttributes.USAGE_MEDIA)
                .setContentType(AudioAttributes.CONTENT_TYPE_MUSIC)
                .build()
            val builder = AudioTrack.Builder()
                .setAudioAttributes(attrs)
                .setAudioFormat(format)
                .setBufferSizeInBytes(alignedSize)
                .setTransferMode(AudioTrack.MODE_STREAM)
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                builder.setPerformanceMode(AudioTrack.PERFORMANCE_MODE_NONE)
            }
            val track = builder.build()
            if (track.state != AudioTrack.STATE_INITIALIZED) {
                track.release()
                throw IllegalStateException("AudioTrack failed to initialize for $sampleRate Hz enc=$encoding")
            }
            if (preferredDevice != null) {
                track.setPreferredDevice(preferredDevice)
            }
            return track
        }
    }
}
