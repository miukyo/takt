package takt.modules.androidaudio

import android.media.AudioFormat
import android.media.AudioManager
import android.os.Build

internal data class NegotiatedTrackFormat(
    val androidEncoding: Int,
    val sampleFormat: SampleFormat,
    val bitDepth: Int,
    val transport: TransportKind,
    val directPath: Boolean,
    val fallbackReason: String,
)

internal object OutputNegotiator {
    fun encodingToSampleFormat(encoding: Int): SampleFormat = when {
        encoding == AudioFormat.ENCODING_PCM_FLOAT -> SampleFormat.FORMAT_FLOAT32
        Build.VERSION.SDK_INT >= Build.VERSION_CODES.S && encoding == AudioFormat.ENCODING_PCM_24BIT_PACKED ->
            SampleFormat.FORMAT_PCM24
        Build.VERSION.SDK_INT >= Build.VERSION_CODES.S && encoding == AudioFormat.ENCODING_PCM_32BIT ->
            SampleFormat.FORMAT_PCM32
        else -> SampleFormat.FORMAT_PCM16
    }

    fun encodingBitDepth(encoding: Int): Int = when {
        encoding == AudioFormat.ENCODING_PCM_FLOAT -> 32
        Build.VERSION.SDK_INT >= Build.VERSION_CODES.S && encoding == AudioFormat.ENCODING_PCM_24BIT_PACKED -> 24
        Build.VERSION.SDK_INT >= Build.VERSION_CODES.S && encoding == AudioFormat.ENCODING_PCM_32BIT -> 32
        else -> 16
    }

    fun bytesPerSample(format: SampleFormat): Int = when (format) {
        SampleFormat.FORMAT_PCM16 -> 2
        SampleFormat.FORMAT_PCM24 -> 3
        SampleFormat.FORMAT_PCM32, SampleFormat.FORMAT_FLOAT32 -> 4
    }

    fun negotiate(
        audioManager: AudioManager,
        cfg: StreamConfig,
        prefs: Preferences,
        target: ResolvedDevice,
        initialFallbackReason: String,
    ): NegotiatedTrackFormat {
        val sampleRate = cfg.sampleRate.coerceAtLeast(8000)
        val channels = cfg.channels.coerceIn(1, 2)

        // Phone speaker safety rule: always use 16-bit PCM on built-in speakers.
        if (target.kind == DeviceKind.DEVICE_PHONE) {
            val reason = when {
                initialFallbackReason.isNotEmpty() -> initialFallbackReason
                prefs.bitPerfectMode != BitPerfectMode.BIT_PERFECT_OFF ->
                    "Built-in speaker uses safe 16-bit output"
                else -> ""
            }
            return NegotiatedTrackFormat(
                androidEncoding = AudioFormat.ENCODING_PCM_16BIT,
                sampleFormat = SampleFormat.FORMAT_PCM16,
                bitDepth = 16,
                transport = TransportKind.TRANSPORT_AUDIO_TRACK,
                directPath = false,
                fallbackReason = reason,
            )
        }

        val deviceEncodings = target.info?.encodings ?: IntArray(0)
        val deviceSupportsFloat = deviceEncodings.isEmpty() || AudioFormat.ENCODING_PCM_FLOAT in deviceEncodings

        when (prefs.precisionMode) {
            PrecisionMode.PRECISION_PCM16 -> {
                val direct = DirectAudioProbe.supportsDirectPcm(
                    audioManager, sampleRate, channels, AudioFormat.ENCODING_PCM_16BIT,
                )
                return NegotiatedTrackFormat(
                    androidEncoding = AudioFormat.ENCODING_PCM_16BIT,
                    sampleFormat = SampleFormat.FORMAT_PCM16,
                    bitDepth = 16,
                    transport = if (direct) TransportKind.TRANSPORT_DIRECT_PCM else TransportKind.TRANSPORT_AUDIO_TRACK,
                    directPath = direct,
                    fallbackReason = initialFallbackReason,
                )
            }
            PrecisionMode.PRECISION_FLOAT32 -> {
                if (deviceSupportsFloat) {
                    val direct = DirectAudioProbe.supportsDirectPcm(
                        audioManager, sampleRate, channels, AudioFormat.ENCODING_PCM_FLOAT,
                    )
                    return NegotiatedTrackFormat(
                        androidEncoding = AudioFormat.ENCODING_PCM_FLOAT,
                        sampleFormat = SampleFormat.FORMAT_FLOAT32,
                        bitDepth = 32,
                        transport = if (direct) TransportKind.TRANSPORT_DIRECT_PCM else TransportKind.TRANSPORT_AUDIO_TRACK,
                        directPath = direct,
                        fallbackReason = initialFallbackReason,
                    )
                }
                return NegotiatedTrackFormat(
                    androidEncoding = AudioFormat.ENCODING_PCM_16BIT,
                    sampleFormat = SampleFormat.FORMAT_PCM16,
                    bitDepth = 16,
                    transport = TransportKind.TRANSPORT_AUDIO_TRACK,
                    directPath = false,
                    fallbackReason = initialFallbackReason.ifEmpty { "Device does not support Float32 output" },
                )
            }
            PrecisionMode.PRECISION_AUTO -> {
                if (DirectAudioProbe.isSupportedOnApi()) {
                    val directCandidates = buildList {
                        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                            when {
                                cfg.sourceBits >= 32 -> {
                                    add(AudioFormat.ENCODING_PCM_32BIT)
                                    add(AudioFormat.ENCODING_PCM_FLOAT)
                                    add(AudioFormat.ENCODING_PCM_24BIT_PACKED)
                                }
                                cfg.sourceBits >= 24 -> {
                                    add(AudioFormat.ENCODING_PCM_24BIT_PACKED)
                                    add(AudioFormat.ENCODING_PCM_32BIT)
                                    add(AudioFormat.ENCODING_PCM_FLOAT)
                                }
                                else -> {
                                    add(AudioFormat.ENCODING_PCM_16BIT)
                                    add(AudioFormat.ENCODING_PCM_FLOAT)
                                    add(AudioFormat.ENCODING_PCM_24BIT_PACKED)
                                }
                            }
                        } else {
                            if (cfg.sourceBits >= 24) {
                                add(AudioFormat.ENCODING_PCM_FLOAT)
                                add(AudioFormat.ENCODING_PCM_16BIT)
                            } else {
                                add(AudioFormat.ENCODING_PCM_16BIT)
                                add(AudioFormat.ENCODING_PCM_FLOAT)
                            }
                        }
                    }
                    for (enc in directCandidates) {
                        if (DirectAudioProbe.supportsDirectPcm(audioManager, sampleRate, channels, enc)) {
                            return NegotiatedTrackFormat(
                                androidEncoding = enc,
                                sampleFormat = encodingToSampleFormat(enc),
                                bitDepth = encodingBitDepth(enc),
                                transport = TransportKind.TRANSPORT_DIRECT_PCM,
                                directPath = true,
                                fallbackReason = initialFallbackReason,
                            )
                        }
                    }
                }

                val wantFloat = deviceSupportsFloat && (cfg.sourceBits >= 24 || sampleRate > 48000 || cfg.lossless)
                if (wantFloat) {
                    return NegotiatedTrackFormat(
                        androidEncoding = AudioFormat.ENCODING_PCM_FLOAT,
                        sampleFormat = SampleFormat.FORMAT_FLOAT32,
                        bitDepth = 32,
                        transport = TransportKind.TRANSPORT_AUDIO_TRACK,
                        directPath = false,
                        fallbackReason = initialFallbackReason,
                    )
                }
                return NegotiatedTrackFormat(
                    androidEncoding = AudioFormat.ENCODING_PCM_16BIT,
                    sampleFormat = SampleFormat.FORMAT_PCM16,
                    bitDepth = 16,
                    transport = TransportKind.TRANSPORT_AUDIO_TRACK,
                    directPath = false,
                    fallbackReason = initialFallbackReason,
                )
            }
        }
    }
}
