package com.mooncast.player.track

import com.mooncast.player.TrackItem
import java.util.Locale
import kotlin.math.abs

/** Metadata classification is separate from output suitability and from language selection. */
enum class AudioCodecFamily {
    TRUEHD, DTS_MA, DTS_HRA, DTS_HD_UNKNOWN, DTS_CORE, DTS_UNSPECIFIED, DTS_UHD,
    PCM, FLAC, ALAC, EAC3, AC3, AC4, OPUS, AAC_LC, AAC_HE, AAC_UNKNOWN,
    VORBIS, MP3, UNKNOWN
}
enum class AudioFidelity { LOSSLESS, LOSSY, UNKNOWN }
enum class AudioSpatial { NONE, ATMOS, DTS_X }

data class AudioDescription(
    val family: AudioCodecFamily,
    val fidelity: AudioFidelity,
    val spatial: AudioSpatial = AudioSpatial.NONE
) {
    val identity: String get() = family.name + ":" + spatial.name
}

/** 0 means unknown, never infer a surround system just because HDMI is connected. */
data class AudioOutputProfile(
    val maxChannels: Int = 0,
    val passthroughCodecs: Set<AudioCodecFamily> = emptySet(),
    val sampleRates: Set<Int> = emptySet(),
    val route: String = "unknown",
    val supportsEac3Joc: Boolean = false
)

object AudioQualityRanking {
    private fun norm(s: String) = s.lowercase(Locale.ROOT).replace('_', '-').trim()
        .replace(Regex("\\s+"), " ")

    fun describe(track: TrackItem): AudioDescription {
        val metadata = norm(track.codec + " " + track.audioMimeType + " " + track.codecProfile)
        val label = norm(track.rawLabel)
        fun has(s: String, vararg keys: String) = keys.any { s.contains(it) }
        // Profile metadata wins over tags. A label may refine an unspecified DTS profile,
        // but never turn an explicit AC3/EAC3/AAC bitstream into a lossless one.
        val dts = has(metadata, "dts", "dca", "dtsc", "dtsh", "dtsl")
        val ma = has(metadata, "master audio", "dts-hd ma", "dts hd ma", "dtsl", "dts-hd master")
        val hra = has(metadata, "high resolution", "dts-hd hra", "dts hd hra", "dts-hd hi-res")
        val core = has(metadata, "dts core", "dts-core", "dtsc") ||
            track.audioMimeType.equals("audio/vnd.dts", ignoreCase = true)
        val hd = has(metadata, "dts-hd", "dts hd", "dtshd", "dca-hd", "vnd.dts.hd", "dtsh")
        val family = when {
            has(metadata, "truehd", "true-hd", "mlp") -> AudioCodecFamily.TRUEHD
            has(metadata, "dts.uhd", "dts-uhd", "dts uhd") -> AudioCodecFamily.DTS_UHD
            dts && ma -> AudioCodecFamily.DTS_MA
            dts && hra -> AudioCodecFamily.DTS_HRA
            dts && core -> AudioCodecFamily.DTS_CORE
            // MPV may expose only "dts" until a track has been decoded.
            // Retain useful label hints but keep their fidelity unverified.
            dts && has(label, "dts-hd ma", "dts hd ma", "dts-hd master", "dts hd master") -> AudioCodecFamily.DTS_MA
            dts && has(label, "dts-hd hra", "dts hd hra", "dts-hd high resolution") -> AudioCodecFamily.DTS_HRA
            dts && (hd || has(label, "dts-hd", "dts hd", "dtshd")) -> AudioCodecFamily.DTS_HD_UNKNOWN
            dts && has(label, "dts core", "dts-core") -> AudioCodecFamily.DTS_CORE
            dts -> AudioCodecFamily.DTS_UNSPECIFIED
            has(metadata, "pcm", "lpcm", "audio/raw") -> AudioCodecFamily.PCM
            "flac" in metadata -> AudioCodecFamily.FLAC
            "alac" in metadata -> AudioCodecFamily.ALAC
            has(metadata, "eac3", "e-ac-3", "ec-3", "ddp", "dolby digital plus") -> AudioCodecFamily.EAC3
            has(metadata, "ac3", "ac-3") -> AudioCodecFamily.AC3
            has(metadata, "ac4", "ac-4") -> AudioCodecFamily.AC4
            "opus" in metadata -> AudioCodecFamily.OPUS
            has(metadata, "mp3", "audio/mpeg", "mp4a.69", "mp4a.6b") -> AudioCodecFamily.MP3
            has(metadata, "aac", "mp4a") && has(metadata, "he-aac", "he aac", "mp4a.40.5", "mp4a.40.29", "aac he") -> AudioCodecFamily.AAC_HE
            has(metadata, "aac-lc", "aac lc", "mp4a.40.2 ") || metadata.endsWith("mp4a.40.2") -> AudioCodecFamily.AAC_LC
            has(metadata, "aac", "mp4a") -> AudioCodecFamily.AAC_UNKNOWN
            "vorbis" in metadata -> AudioCodecFamily.VORBIS
            else -> AudioCodecFamily.UNKNOWN
        }
        val fidelity = when (family) {
            AudioCodecFamily.DTS_MA -> if (ma) AudioFidelity.LOSSLESS else AudioFidelity.UNKNOWN
            AudioCodecFamily.DTS_HRA -> if (hra) AudioFidelity.LOSSY else AudioFidelity.UNKNOWN
            AudioCodecFamily.TRUEHD, AudioCodecFamily.PCM,
            AudioCodecFamily.FLAC, AudioCodecFamily.ALAC -> AudioFidelity.LOSSLESS
            AudioCodecFamily.UNKNOWN, AudioCodecFamily.DTS_HD_UNKNOWN,
            AudioCodecFamily.DTS_UNSPECIFIED, AudioCodecFamily.DTS_UHD -> AudioFidelity.UNKNOWN
            else -> AudioFidelity.LOSSY
        }
        val spatial = when {
            family in setOf(AudioCodecFamily.TRUEHD, AudioCodecFamily.EAC3, AudioCodecFamily.AC4) &&
                has(metadata + " " + label, "atmos", "joc") -> AudioSpatial.ATMOS
            family in setOf(AudioCodecFamily.DTS_MA, AudioCodecFamily.DTS_HD_UNKNOWN, AudioCodecFamily.DTS_UHD) &&
                has(metadata + " " + label, "dts:x", "dts-x", "dts x") -> AudioSpatial.DTS_X
            else -> AudioSpatial.NONE
        }
        return AudioDescription(family, fidelity, spatial)
    }

    /** Scores are heuristics, not measured sound quality. Missing metadata is neutral. */
    fun score(track: TrackItem, output: AudioOutputProfile, candidates: List<TrackItem>): Int {
        val desc = describe(track)
        val max = output.maxChannels
        val channels = track.channels
        val direct = desc.family in output.passthroughCodecs
        val fit = when {
            max <= 0 || channels <= 0 -> if (direct) 26 else 22
            channels <= max -> 30
            else -> 12
        }
        val fidelity = when (desc.fidelity) {
            AudioFidelity.LOSSLESS -> 25
            AudioFidelity.LOSSY -> 17
            AudioFidelity.UNKNOWN -> when (desc.family) {
                AudioCodecFamily.DTS_MA -> 21 // explicit label hint, not verified losslessness
                AudioCodecFamily.DTS_HD_UNKNOWN -> 19
                else -> 17
            }
        }
        val layout = when {
            max <= 0 || channels <= 0 -> 12
            channels == max -> 20
            channels < max -> (18 - (max - channels) * 2).coerceAtLeast(6)
            else -> (10 - abs(max - channels)).coerceAtLeast(2)
        }
        // Only compare per-track bitrates within the same known coding family and
        // channel count. Lossless compression ratio is not a fidelity indicator.
        val rates = if (desc.fidelity == AudioFidelity.LOSSY && channels > 0 &&
            track.bitrateBps > 0 && desc.family != AudioCodecFamily.AAC_UNKNOWN) {
            candidates.filter { it.channels == channels && describe(it).family == desc.family &&
                it.bitrateBps > 0 }.map { it.bitrateBps }
        } else emptyList()
        val low = rates.minOrNull() ?: 0
        val high = rates.maxOrNull() ?: 0
        val rateScore = if (high > low) 3 + (4L * (track.bitrateBps - low) / (high - low)).toInt() else 5
        // A compatible bitstream is a transport capability, not proof of an
        // Atmos/DTS:X speaker layout. Never boost spatial audio on stereo output.
        val spatial = if (direct && max > 2) when (desc.spatial) {
            AudioSpatial.ATMOS -> if (desc.family == AudioCodecFamily.EAC3 && !output.supportsEac3Joc) 0 else 10
            AudioSpatial.DTS_X -> if (desc.family == AudioCodecFamily.DTS_MA &&
                desc.fidelity == AudioFidelity.LOSSLESS) 10 else 0
            AudioSpatial.NONE -> 0
        } else 0
        // Rate/depth are weak evidence, only reward a known matched output rate.
        val detail = 2 + (if (track.sampleRateHz > 0 && track.sampleRateHz in output.sampleRates) 1 else 0) +
            (if (desc.fidelity == AudioFidelity.LOSSLESS && track.bitDepth >= 24 && max > 2) 2 else 0)
        return (fit + fidelity + layout + rateScore + spatial + detail).coerceIn(0, 100)
    }

    fun best(tracks: List<TrackItem>, output: AudioOutputProfile): TrackItem? =
        tracks.maxWithOrNull(compareBy<TrackItem> { score(it, output, tracks) }
            .thenBy { it.isDefault }
            .thenBy { it.selected })
}
