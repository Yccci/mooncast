package com.mooncast.player.track

import com.mooncast.player.TrackItem
import com.mooncast.player.TrackKind
import dev.jdtech.mpv.MPVLib
import java.util.Locale

/**
 * MPV track enumeration and selection.
 *
 * This source is included only in the standard player flavor. The Legacy
 * flavor has no libmpv dependency and cannot load MPV classes.
 */
fun TrackManager.collectFromMpv(mpv: MPVLib): List<TrackItem> {
    val count = mpv.getPropertyInt("track-list/count") ?: 0
    val result = ArrayList<TrackItem>(count)
    var audioOrdinal = 0
    var videoOrdinal = 0
    var textOrdinal = 0
    for (i in 0 until count) {
        val type = mpv.getPropertyString("track-list/$i/type").orEmpty()
        val kind = when (type) {
            "audio" -> TrackKind.AUDIO
            "video" -> TrackKind.VIDEO
            "sub" -> TrackKind.TEXT
            else -> continue
        }
        val id = (mpv.getPropertyInt("track-list/$i/id") ?: i).toString()
        val title = mpv.getPropertyString("track-list/$i/title").orEmpty()
        val lang = mpv.getPropertyString("track-list/$i/lang").orEmpty()
        val codec = mpv.getPropertyString("track-list/$i/codec").orEmpty()
        val selected = mpv.getPropertyBoolean("track-list/$i/selected") == true
        val layout = mpv.getPropertyString("track-list/$i/demux-channels").orEmpty()
        val channels = mpv.getPropertyInt("track-list/$i/demux-channel-count")
            ?: parseChannelLayout(layout)
        val bitrate = mpv.getPropertyInt("track-list/$i/demux-bitrate") ?: 0
        val width = mpv.getPropertyInt("track-list/$i/demux-w") ?: 0
        val height = mpv.getPropertyInt("track-list/$i/demux-h") ?: 0
        val ordinal = when (kind) {
            TrackKind.AUDIO -> audioOrdinal++
            TrackKind.VIDEO -> videoOrdinal++
            TrackKind.TEXT -> textOrdinal++
        }
        val displayName = when (kind) {
            TrackKind.AUDIO -> TrackFormatter.formatAudioTrack(
                rawLabel = title,
                language = lang,
                mimeType = "",
                channels = channels,
                bitrateBps = bitrate,
                codec = codec
            )
            TrackKind.VIDEO -> TrackFormatter.formatVideoTrack(
                rawLabel = title,
                width = width,
                height = height,
                codec = codec
            )
            TrackKind.TEXT -> {
                val base = TrackFormatter.formatTextTrack(
                    rawLabel = title,
                    language = lang,
                    index = ordinal
                )
                val isExternal = mpv.getPropertyBoolean("track-list/$i/external") == true
                appendSubtitleSourceSuffix(base, isExternal)
            }
        }
        result += TrackItem(
            id = id,
            kind = kind,
            groupIndex = 0,
            trackIndex = i,
            displayName = displayName,
            rawLabel = title,
            language = lang,
            codec = codec,
            channels = channels,
            bitrateBps = bitrate,
            selected = selected,
            supported = true,
            isDefault = mpv.getPropertyBoolean("track-list/$i/default") == true,
            codecProfile = if (kind == TrackKind.AUDIO) runCatching {
                mpv.getPropertyString("track-list/$i/codec-profile").orEmpty()
            }.getOrDefault("") else "",
            sampleRateHz = if (kind == TrackKind.AUDIO) runCatching {
                mpv.getPropertyInt("track-list/$i/demux-samplerate")?.coerceAtLeast(0) ?: 0
            }.getOrDefault(0) else 0,
            bitDepth = if (kind == TrackKind.AUDIO) pcmSourceBitDepth(codec) else 0,
            channelLayout = if (kind == TrackKind.AUDIO) layout else ""
        )
    }
    return result
}

fun TrackManager.selectOnMpv(mpv: MPVLib, track: TrackItem): Boolean {
    if (track.kind == TrackKind.TEXT && track.id == TrackManager.OFF_TRACK_ID) {
        disableTextOnMpv(mpv)
        return true
    }
    val property = when (track.kind) {
        TrackKind.AUDIO -> "aid"
        TrackKind.VIDEO -> "vid"
        TrackKind.TEXT -> "sid"
    }
    val id = track.id.ifBlank { (track.trackIndex + 1).toString() }
    mpv.setPropertyString(property, id)
    rememberPreference(track)
    return true
}

fun TrackManager.disableTextOnMpv(mpv: MPVLib) {
    mpv.setPropertyString("sid", "no")
}

private fun parseChannelLayout(layout: String?): Int {
    if (layout.isNullOrBlank()) return 0
    val lower = layout.lowercase(Locale.ROOT)
    return when {
        "7.1" in lower -> 8
        "5.1" in lower -> 6
        "2.1" in lower -> 3
        "stereo" in lower || "2.0" in lower -> 2
        "mono" in lower -> 1
        else -> Regex("""(\d+)""").find(lower)?.groupValues?.getOrNull(1)?.toIntOrNull() ?: 0
    }
}

// PCM codec names specify source precision. A decoder's sample format does not.
private fun pcmSourceBitDepth(codec: String): Int =
    Regex("^pcm_[su](8|16|24|32)(?:le|be)?(?:_planar)?$", RegexOption.IGNORE_CASE)
        .matchEntire(codec)?.groupValues?.getOrNull(1)?.toIntOrNull() ?: 0
