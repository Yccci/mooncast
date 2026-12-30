package com.mooncast.player.track

import android.content.Context
import android.media.AudioAttributes
import android.media.AudioDeviceInfo
import android.media.AudioFormat
import android.media.AudioManager
import android.os.Build

/** Query the media route when available; older Android versions use conservative inference. */
object AudioOutputDetector {
    fun detect(context: Context, passthroughEnabled: Boolean): AudioOutputProfile = runCatching {
        val manager = context.getSystemService(AudioManager::class.java)
            ?: return AudioOutputProfile()
        val connected = manager.getDevices(AudioManager.GET_DEVICES_OUTPUTS).toList()
        val routed = if (Build.VERSION.SDK_INT >= 33) runCatching {
            manager.getAudioDevicesForAttributes(AudioAttributes.Builder()
                .setUsage(AudioAttributes.USAGE_MEDIA)
                .setContentType(AudioAttributes.CONTENT_TYPE_MOVIE).build())
        }.getOrDefault(emptyList()) else emptyList()
        val devices = if (routed.isNotEmpty()) routed else when {
            connected.size == 1 -> connected
            connected.isNotEmpty() && connected.all(::isStereoDevice) -> connected
            else -> emptyList()
        }
        if (devices.isEmpty()) return AudioOutputProfile()
        val counts = devices.map { device ->
            val reported = device.channelCounts.filter { it > 0 }.maxOrNull()
            if (isStereoDevice(device)) minOf(reported ?: 2, 2) else reported ?: 0
        }
        val maxChannels = if (counts.all { it > 0 }) counts.minOrNull() ?: 0 else 0
        val commonRates = devices.map { it.sampleRates.toSet() }.reduceOrNull { a,b -> a intersect b }.orEmpty()
        val common = if (passthroughEnabled && devices.all(::isHdmiDevice))
            devices.map { it.encodings.toSet() }.reduceOrNull { a,b -> a intersect b }.orEmpty()
        else emptySet()
        val formats = buildSet {
            if (AudioFormat.ENCODING_DOLBY_TRUEHD in common) add(AudioCodecFamily.TRUEHD)
            if (AudioFormat.ENCODING_E_AC3 in common || AudioFormat.ENCODING_E_AC3_JOC in common) add(AudioCodecFamily.EAC3)
            if (AudioFormat.ENCODING_AC3 in common) add(AudioCodecFamily.AC3)
            if (AudioFormat.ENCODING_DTS in common) add(AudioCodecFamily.DTS_CORE)
            if (AudioFormat.ENCODING_DTS_HD in common) {
                // Legacy Android used one DTS-HD encoding for MA/HRA.
                if (Build.VERSION.SDK_INT < 34) add(AudioCodecFamily.DTS_MA)
                add(AudioCodecFamily.DTS_HRA)
                add(AudioCodecFamily.DTS_HD_UNKNOWN)
            }
            if (Build.VERSION.SDK_INT >= 34 && AudioFormat.ENCODING_DTS_HD_MA in common) {
                add(AudioCodecFamily.DTS_MA)
            }
        }
        AudioOutputProfile(maxChannels = maxChannels, passthroughCodecs = formats,
            sampleRates = commonRates, route = (if (routed.isNotEmpty()) "routed:" else "inferred:") +
                devices.joinToString(",") { it.type.toString() },
            supportsEac3Joc = AudioFormat.ENCODING_E_AC3_JOC in common)
    }.getOrDefault(AudioOutputProfile())

    private fun isHdmiDevice(device: AudioDeviceInfo): Boolean = device.type in setOf(
        AudioDeviceInfo.TYPE_HDMI, AudioDeviceInfo.TYPE_HDMI_ARC, AudioDeviceInfo.TYPE_HDMI_EARC
    )

    private fun isStereoDevice(device: AudioDeviceInfo): Boolean = device.type in setOf(
        AudioDeviceInfo.TYPE_BUILTIN_SPEAKER, AudioDeviceInfo.TYPE_BUILTIN_EARPIECE,
        AudioDeviceInfo.TYPE_WIRED_HEADPHONES, AudioDeviceInfo.TYPE_WIRED_HEADSET,
        AudioDeviceInfo.TYPE_BLUETOOTH_A2DP, AudioDeviceInfo.TYPE_BLUETOOTH_SCO,
        AudioDeviceInfo.TYPE_HEARING_AID, AudioDeviceInfo.TYPE_BLE_HEADSET
    )
}
