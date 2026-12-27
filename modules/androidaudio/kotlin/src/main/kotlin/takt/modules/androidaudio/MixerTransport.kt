package takt.modules.androidaudio

import android.media.AudioAttributes
import android.media.AudioDeviceInfo
import android.media.AudioFormat
import android.media.AudioManager
import android.media.AudioMixerAttributes
import android.os.Build

internal object MixerTransport {
    private val mediaAttributes: AudioAttributes by lazy {
        AudioAttributes.Builder()
            .setUsage(AudioAttributes.USAGE_MEDIA)
            .setContentType(AudioAttributes.CONTENT_TYPE_MUSIC)
            .build()
    }

    fun supportsBitPerfectUsb(audioManager: AudioManager, device: AudioDeviceInfo): Boolean {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.UPSIDE_DOWN_CAKE) return false
        return try {
            audioManager.getSupportedMixerAttributes(device).any {
                it.mixerBehavior == AudioMixerAttributes.MIXER_BEHAVIOR_BIT_PERFECT
            }
        } catch (_: Throwable) {
            false
        }
    }

    fun tryOpen(
        audioManager: AudioManager,
        cfg: StreamConfig,
        target: ResolvedDevice,
        onStatusChanged: (OutputStatus) -> Unit,
    ): Result<Stream> {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            return Result.failure(IllegalStateException("USB bit-perfect mixer requires Android 14+"))
        }
        val usbDevice = target.info
            ?: return Result.failure(IllegalStateException("No USB device resolved"))
        if (target.kind != DeviceKind.DEVICE_USB) {
            return Result.failure(IllegalStateException("Android mixer bit-perfect requires a USB DAC"))
        }
        val channels = cfg.channels.coerceIn(1, 2)
        val channelMask = if (channels == 1) AudioFormat.CHANNEL_OUT_MONO else AudioFormat.CHANNEL_OUT_STEREO
        val supported = try {
            audioManager.getSupportedMixerAttributes(usbDevice)
        } catch (e: Throwable) {
            return Result.failure(IllegalStateException("Failed to query USB mixer attributes: ${e.message}"))
        }
        val chosen = selectMixerAttribute(supported, cfg.sampleRate, channelMask, cfg.sourceBits)
            ?: return Result.failure(
                IllegalStateException("USB DAC does not offer bit-perfect mixer for ${cfg.sampleRate} Hz / ${cfg.sourceBits}-bit"),
            )
        val applied = try {
            audioManager.setPreferredMixerAttributes(mediaAttributes, usbDevice, chosen)
        } catch (e: Throwable) {
            return Result.failure(IllegalStateException("Failed to enable USB bit-perfect mixer: ${e.message}"))
        }
        if (!applied) {
            return Result.failure(IllegalStateException("System rejected USB bit-perfect mixer request"))
        }

        val enc = chosen.format.encoding
        val verifyMixer: () -> Boolean = {
            try {
                val active = audioManager.getPreferredMixerAttributes(mediaAttributes, usbDevice)
                active != null && active.mixerBehavior == AudioMixerAttributes.MIXER_BEHAVIOR_BIT_PERFECT
            } catch (_: Throwable) {
                false
            }
        }
        if (!verifyMixer()) {
            clearQuietly(audioManager, usbDevice)
            return Result.failure(IllegalStateException("USB bit-perfect mixer did not remain active"))
        }

        return try {
            val track = AudioTrackTransport.buildTrack(
                sampleRate = cfg.sampleRate,
                channels = channels,
                encoding = enc,
                preferredDevice = usbDevice,
            )
            Result.success(
                AudioTrackTransport(
                    audioManager = audioManager,
                    track = track,
                    cfg = cfg,
                    sampleFormat = OutputNegotiator.encodingToSampleFormat(enc),
                    bitDepth = OutputNegotiator.encodingBitDepth(enc),
                    initialTransport = TransportKind.TRANSPORT_BIT_PERFECT_USB,
                    initialDirectPath = true,
                    initialBitPerfect = true,
                    initialDevice = target,
                    initialFallbackReason = "",
                    verifyBitPerfectMixer = verifyMixer,
                    onCloseCleanup = { clearQuietly(audioManager, usbDevice) },
                    onStatusChanged = onStatusChanged,
                ),
            )
        } catch (e: Throwable) {
            clearQuietly(audioManager, usbDevice)
            Result.failure(e)
        }
    }

    private fun selectMixerAttribute(
        supported: List<AudioMixerAttributes>,
        sampleRate: Int,
        channelMask: Int,
        sourceBits: Int,
    ): AudioMixerAttributes? {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.UPSIDE_DOWN_CAKE) return null
        return supported
            .filter { attr ->
                attr.mixerBehavior == AudioMixerAttributes.MIXER_BEHAVIOR_BIT_PERFECT &&
                    attr.format.sampleRate == sampleRate &&
                    attr.format.channelMask == channelMask &&
                    mixerEncodingBits(attr.format.encoding) >= sourceBits
            }
            .minByOrNull { mixerEncodingBits(it.format.encoding) }
    }

    private fun mixerEncodingBits(encoding: Int): Int = when (encoding) {
        AudioFormat.ENCODING_PCM_16BIT -> 16
        AudioFormat.ENCODING_PCM_24BIT_PACKED -> 24
        AudioFormat.ENCODING_PCM_32BIT -> 32
        else -> 0
    }

    private fun clearQuietly(audioManager: AudioManager, usbDevice: AudioDeviceInfo) {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.UPSIDE_DOWN_CAKE) return
        try {
            audioManager.clearPreferredMixerAttributes(mediaAttributes, usbDevice)
        } catch (_: Throwable) {
        }
    }
}
