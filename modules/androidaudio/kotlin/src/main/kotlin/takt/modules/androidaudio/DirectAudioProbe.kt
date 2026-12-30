package takt.modules.androidaudio

import android.media.AudioAttributes
import android.media.AudioFormat
import android.media.AudioManager
import android.media.AudioProfile
import android.os.Build

internal object DirectAudioProbe {
    val mediaAttributes: AudioAttributes by lazy {
        AudioAttributes.Builder()
            .setUsage(AudioAttributes.USAGE_MEDIA)
            .setContentType(AudioAttributes.CONTENT_TYPE_MUSIC)
            .build()
    }

    fun isSupportedOnApi(): Boolean = Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU

    fun supportsDirectPcm(
        audioManager: AudioManager,
        sampleRate: Int,
        channels: Int,
        encoding: Int,
    ): Boolean {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU) return false
        val channelMask = if (channels <= 1) AudioFormat.CHANNEL_OUT_MONO else AudioFormat.CHANNEL_OUT_STEREO
        return try {
            val format = AudioFormat.Builder()
                .setSampleRate(sampleRate)
                .setChannelMask(channelMask)
                .setEncoding(encoding)
                .build()
            val support = AudioManager.getDirectPlaybackSupport(format, mediaAttributes)
            if (support != AudioManager.DIRECT_PLAYBACK_NOT_SUPPORTED) {
                return true
            }
            val profiles = audioManager.getDirectProfilesForAttributes(mediaAttributes)
            profiles.any { profile -> matchesProfile(profile, sampleRate, channelMask, encoding) }
        } catch (_: Throwable) {
            false
        }
    }

    fun hasAnyDirectPcmProfile(audioManager: AudioManager): Boolean {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU) return false
        return try {
            audioManager.getDirectProfilesForAttributes(mediaAttributes).any { profile ->
                profile.encapsulationType == AudioProfile.AUDIO_ENCAPSULATION_TYPE_NONE &&
                    isLinearPcmEncoding(profile.format)
            }
        } catch (_: Throwable) {
            false
        }
    }

    private fun matchesProfile(
        profile: AudioProfile,
        sampleRate: Int,
        channelMask: Int,
        encoding: Int,
    ): Boolean {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.S) return false
        if (profile.encapsulationType != AudioProfile.AUDIO_ENCAPSULATION_TYPE_NONE) return false
        if (profile.format != encoding) return false
        val rates = profile.sampleRates
        if (rates.isNotEmpty() && sampleRate !in rates) return false
        val masks = profile.channelMasks
        if (masks.isNotEmpty() && channelMask !in masks) return false
        return true
    }

    fun isLinearPcmEncoding(encoding: Int): Boolean {
        if (encoding == AudioFormat.ENCODING_PCM_16BIT || encoding == AudioFormat.ENCODING_PCM_FLOAT) {
            return true
        }
        return Build.VERSION.SDK_INT >= Build.VERSION_CODES.S &&
            (encoding == AudioFormat.ENCODING_PCM_24BIT_PACKED || encoding == AudioFormat.ENCODING_PCM_32BIT)
    }
}
