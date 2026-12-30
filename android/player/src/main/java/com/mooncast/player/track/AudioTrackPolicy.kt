package com.mooncast.player.track

import com.mooncast.player.TrackItem
import com.mooncast.player.TrackKind
import java.util.Locale

/** A shared selection policy; only the activity applies it, never the individual engines. */
object AudioTrackPolicy {
    const val ORIGINAL = "original"
    val options = listOf(
        "" to "自动", ORIGINAL to "原声优先", "国语" to "国语优先", "粤语" to "粤语优先",
        "英语" to "英语优先", "日语" to "日语优先", "韩语" to "韩语优先"
    )

    fun optionLabel(value: String): String = options.firstOrNull { it.first == value }?.second
        ?: value.ifBlank { "自动" }

    private fun canonical(value: String): String = when (value) {
        "普通话", "台配", "中文" -> "国语"
        "粤配" -> "粤语"
        else -> value
    }

    private fun normalized(value: String) = value.trim().lowercase(Locale.ROOT)
    private fun language(track: TrackItem): String {
        val label = track.rawLabel + " " + track.displayName
        val named = TrackFormatter.extractPreferenceKeyword(label)
        if (named != null) return canonical(named)
        val english = normalized(track.rawLabel)
        val aliases = listOf("cantonese" to "粤语", "mandarin" to "国语", "english" to "英语",
            "japanese" to "日语", "korean" to "韩语")
        aliases.firstOrNull { english.contains(it.first) }?.let { return it.second }
        return canonical(TrackFormatter.languageDisplayName(track.language))
    }

    private fun codec(track: TrackItem): String {
        val actual = TrackFormatter.codecBadge("", track.codec)
        return if (actual.isNotBlank()) actual else TrackFormatter.codecBadge("", track.rawLabel)
    }

    private fun auxiliary(track: TrackItem): Boolean {
        val name = normalized(track.rawLabel + " " + track.displayName)
        return track.isAuxiliary || listOf("commentary", "audio description", "descriptive audio",
            "导演评论", "导演解说", "评论音轨", "讲评", "口述影像", "无障碍解说").any { name.contains(it) }
    }

    private fun original(track: TrackItem): Boolean {
        val name = normalized(track.rawLabel + " " + track.displayName)
        return listOf("original", "原声", "原音", "原版音轨").any { name.contains(it) }
    }

    private fun dubbed(track: TrackItem): Boolean {
        val name = normalized(track.rawLabel + " " + track.displayName)
        return listOf("dubbed", " dub", "配音", "国配", "粤配", "台配").any { name.contains(it) }
    }

    private fun best(tracks: List<TrackItem>, output: AudioOutputProfile): TrackItem? =
        AudioQualityRanking.best(tracks, output)

    // Stable fingerprint: no engine-specific ID or track index; separator is stripped from labels.
    private const val SEP = '\u241f'
    private fun safe(value: String) = value.map { if (it == SEP || it.code < 32) ' ' else it }.joinToString("")
    private fun label(track: TrackItem) = safe(normalized(track.rawLabel))
    private fun legacyMemory(track: TrackItem): String =
        listOf(language(track), label(track), codec(track), track.channels.toString()).map(::safe).joinToString(SEP.toString())

    fun remember(track: TrackItem): String =
        legacyMemory(track) + SEP + AudioQualityRanking.describe(track).identity

    fun matchRemembered(tracks: List<TrackItem>, memory: String,
                        output: AudioOutputProfile = AudioOutputProfile()): TrackItem? {
        val parts = memory.split(SEP)
        if (parts.size !in 4..5) return null
        val candidates = tracks.filter { it.kind == TrackKind.AUDIO && it.supported }
        candidates.firstOrNull {
            if (parts.size == 4) legacyMemory(it) == memory else remember(it) == memory
        }?.let { return it }
        if (parts.size == 5) {
            // Profile availability and codec spelling may change across engines.
            val sameIdentity = candidates.filter {
                language(it) == parts[0] && label(it) == parts[1] &&
                    it.channels.toString() == parts[3] &&
                    AudioQualityRanking.describe(it).identity == parts[4]
            }
            sameIdentity.singleOrNull()?.let { return it }
            if (parts[1].isNotBlank()) {
                candidates.filter {
                    language(it) == parts[0] && label(it) == parts[1] &&
                        it.channels.toString() == parts[3] && legacyMemory(it) == parts.take(4).joinToString(SEP.toString())
                }.singleOrNull()?.let { return it }
            }
        }
        return best(candidates.filter { !auxiliary(it) && parts[0].isNotBlank() && language(it) == parts[0] }, output)
    }

    fun choose(tracks: List<TrackItem>, memory: String, scopedLanguage: String, global: String,
               stereoOutput: Boolean = false,
               output: AudioOutputProfile = AudioOutputProfile()): TrackItem? {
        val playable = tracks.filter { it.kind == TrackKind.AUDIO && it.supported }
        if (playable.isEmpty()) return null
        val effectiveOutput = if (stereoOutput) output.copy(maxChannels = 2) else output
        matchRemembered(playable, memory, effectiveOutput)?.let { return it }
        val normal = playable.filterNot(::auxiliary).ifEmpty { playable }
        fun forOutput(candidates: List<TrackItem>): TrackItem? = best(candidates, effectiveOutput)
        fun preferred(keyword: String): TrackItem? {
            if (keyword.isBlank() || keyword == ORIGINAL) return null
            return forOutput(normal.filter { language(it) == canonical(keyword) })
        }
        preferred(scopedLanguage)?.let { return it }
        preferred(global)?.let { return it }
        val explicitOriginal = normal.filter(::original)
        if (explicitOriginal.isNotEmpty()) return forOutput(explicitOriginal)
        val originalPool = if (global == ORIGINAL) normal.filterNot(::dubbed).ifEmpty { normal } else normal
        val anchor = originalPool.firstOrNull { it.isDefault }
            ?: originalPool.firstOrNull { it.selected }
            ?: originalPool.first()
        val lang = language(anchor)
        if (lang.isBlank()) return anchor
        return forOutput(originalPool.filter { language(it) == lang }) ?: anchor
    }
}
