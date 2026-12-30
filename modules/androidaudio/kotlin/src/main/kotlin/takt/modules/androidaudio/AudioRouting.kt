package takt.modules.androidaudio

import android.media.AudioDeviceInfo
import android.media.AudioFormat
import android.media.AudioManager
import android.os.Build

internal data class ResolvedDevice(
    val info: AudioDeviceInfo?,
    val id: Int,
    val name: String,
    val kind: DeviceKind,
)

internal object AudioRouting {
    private fun routePriority(kind: DeviceKind): Int = when (kind) {
        DeviceKind.DEVICE_USB -> 0
        DeviceKind.DEVICE_WIRED -> 1
        DeviceKind.DEVICE_HDMI -> 2
        DeviceKind.DEVICE_BLUETOOTH -> 3
        DeviceKind.DEVICE_PHONE -> 4
        DeviceKind.DEVICE_SYSTEM_DEFAULT -> 5
    }

    private fun bluetoothSubtypeRank(type: Int): Int = when {
        type == AudioDeviceInfo.TYPE_BLUETOOTH_A2DP -> 0
        Build.VERSION.SDK_INT >= Build.VERSION_CODES.S && type == AudioDeviceInfo.TYPE_BLE_HEADSET -> 1
        Build.VERSION.SDK_INT >= Build.VERSION_CODES.S && type == AudioDeviceInfo.TYPE_BLE_SPEAKER -> 2
        Build.VERSION.SDK_INT >= Build.VERSION_CODES.P && type == AudioDeviceInfo.TYPE_HEARING_AID -> 3
        else -> 4
    }

    fun classify(info: AudioDeviceInfo): DeviceKind? {
        if (!info.isSink) return null
        return when (info.type) {
            AudioDeviceInfo.TYPE_BUILTIN_SPEAKER -> DeviceKind.DEVICE_PHONE
            AudioDeviceInfo.TYPE_WIRED_HEADPHONES,
            AudioDeviceInfo.TYPE_WIRED_HEADSET,
            AudioDeviceInfo.TYPE_LINE_ANALOG,
            AudioDeviceInfo.TYPE_LINE_DIGITAL,
            AudioDeviceInfo.TYPE_AUX_LINE -> DeviceKind.DEVICE_WIRED
            AudioDeviceInfo.TYPE_USB_DEVICE,
            AudioDeviceInfo.TYPE_USB_HEADSET,
            AudioDeviceInfo.TYPE_USB_ACCESSORY -> DeviceKind.DEVICE_USB
            AudioDeviceInfo.TYPE_BLUETOOTH_A2DP -> DeviceKind.DEVICE_BLUETOOTH
            AudioDeviceInfo.TYPE_HDMI,
            AudioDeviceInfo.TYPE_HDMI_ARC -> DeviceKind.DEVICE_HDMI
            else -> {
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                    when (info.type) {
                        AudioDeviceInfo.TYPE_BLE_HEADSET,
                        AudioDeviceInfo.TYPE_BLE_SPEAKER -> return DeviceKind.DEVICE_BLUETOOTH
                        AudioDeviceInfo.TYPE_HDMI_EARC -> return DeviceKind.DEVICE_HDMI
                    }
                }
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P &&
                    info.type == AudioDeviceInfo.TYPE_HEARING_AID
                ) {
                    return DeviceKind.DEVICE_BLUETOOTH
                }
                // Strictly excludes TYPE_BLUETOOTH_SCO, TYPE_BUILTIN_EARPIECE, telephony, submix, bus.
                null
            }
        }
    }

    fun displayName(info: AudioDeviceInfo, kind: DeviceKind): String {
        if (kind == DeviceKind.DEVICE_PHONE) {
            return "Phone Speaker"
        }
        val raw = info.productName?.toString()?.trim().orEmpty()
        if (raw.isNotEmpty()) {
            return raw
        }
        return when (kind) {
            DeviceKind.DEVICE_USB -> "USB DAC"
            DeviceKind.DEVICE_WIRED -> "Wired Headphones"
            DeviceKind.DEVICE_BLUETOOTH -> "Bluetooth Audio"
            DeviceKind.DEVICE_HDMI -> "HDMI Output"
            else -> "Audio Output"
        }
    }

    private fun dedupKey(kind: DeviceKind, name: String): String =
        "${kind.value}:${name.lowercase().trim()}"

    fun candidates(audioManager: AudioManager): List<Pair<AudioDeviceInfo, DeviceKind>> {
        val raw = try {
            audioManager.getDevices(AudioManager.GET_DEVICES_OUTPUTS)
        } catch (_: Throwable) {
            emptyArray()
        }
        val best = LinkedHashMap<String, Pair<AudioDeviceInfo, DeviceKind>>()
        for (info in raw) {
            val kind = classify(info) ?: continue
            val name = displayName(info, kind)
            val key = dedupKey(kind, name)
            val existing = best[key]
            if (existing == null) {
                best[key] = info to kind
            } else if (kind == DeviceKind.DEVICE_BLUETOOTH &&
                bluetoothSubtypeRank(info.type) < bluetoothSubtypeRank(existing.first.type)
            ) {
                best[key] = info to kind
            }
        }
        return best.values.sortedWith(
            compareBy<Pair<AudioDeviceInfo, DeviceKind>> { routePriority(it.second) }
                .thenBy { displayName(it.first, it.second).lowercase() },
        )
    }

    fun findById(audioManager: AudioManager, deviceID: Int): Pair<AudioDeviceInfo, DeviceKind>? {
        if (deviceID <= 0) return null
        val raw = try {
            audioManager.getDevices(AudioManager.GET_DEVICES_OUTPUTS)
        } catch (_: Throwable) {
            emptyArray()
        }
        val info = raw.firstOrNull { it.id == deviceID } ?: return null
        val kind = classify(info) ?: return null
        return info to kind
    }

    fun resolveTarget(audioManager: AudioManager, preferredDeviceID: Int): ResolvedDevice {
        if (preferredDeviceID > 0) {
            val found = findById(audioManager, preferredDeviceID)
            if (found != null) {
                return ResolvedDevice(
                    info = found.first,
                    id = found.first.id,
                    name = displayName(found.first, found.second),
                    kind = found.second,
                )
            }
        }
        val list = candidates(audioManager)
        val top = list.firstOrNull()
        if (top != null) {
            return ResolvedDevice(
                info = top.first,
                id = top.first.id,
                name = displayName(top.first, top.second),
                kind = top.second,
            )
        }
        return ResolvedDevice(
            info = null,
            id = 0,
            name = "Phone Speaker",
            kind = DeviceKind.DEVICE_PHONE,
        )
    }

    fun listOutputs(audioManager: AudioManager, preferredDeviceID: Int): List<OutputDevice> {
        val list = candidates(audioManager)
        val hasDirectProfile = DirectAudioProbe.hasAnyDirectPcmProfile(audioManager)
        val activeResolvedId = (if (preferredDeviceID > 0) {
            list.firstOrNull { it.first.id == preferredDeviceID }
        } else {
            null
        } ?: list.firstOrNull())?.first?.id ?: 0
        return list.map { (info, kind) ->
            val rates = info.sampleRates.filter { it > 0 }.distinct().sorted()
            val encodings = info.encodings
            val isPhone = kind == DeviceKind.DEVICE_PHONE
            val supportsFloat = !isPhone && AudioFormat.ENCODING_PCM_FLOAT in encodings
            val maxBitDepth = if (isPhone) {
                16
            } else {
                when {
                    Build.VERSION.SDK_INT >= Build.VERSION_CODES.S &&
                        AudioFormat.ENCODING_PCM_32BIT in encodings -> 32
                    Build.VERSION.SDK_INT >= Build.VERSION_CODES.S &&
                        AudioFormat.ENCODING_PCM_24BIT_PACKED in encodings -> 24
                    AudioFormat.ENCODING_PCM_FLOAT in encodings -> 24
                    else -> 16
                }
            }
            val supportsDirect = !isPhone && hasDirectProfile &&
                (kind == DeviceKind.DEVICE_USB || kind == DeviceKind.DEVICE_WIRED || kind == DeviceKind.DEVICE_HDMI)
            val supportsBitPerfect = !isPhone && (
                (kind == DeviceKind.DEVICE_USB && MixerTransport.supportsBitPerfectUsb(audioManager, info)) ||
                    ((kind == DeviceKind.DEVICE_USB || kind == DeviceKind.DEVICE_WIRED) &&
                        ExclusiveTransport.isAvailable())
                )
            OutputDevice(
                id = info.id,
                name = displayName(info, kind),
                kind = kind,
                active = info.id == activeResolvedId,
                supportedRates = rates,
                maxBitDepth = maxBitDepth,
                supportsFloat = supportsFloat,
                supportsDirect = supportsDirect,
                supportsBitPerfect = supportsBitPerfect,
            )
        }
    }
}
