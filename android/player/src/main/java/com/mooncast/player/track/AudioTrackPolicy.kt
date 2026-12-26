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

    private fun quality(track: TrackItem): Int = when (codec(track)) {
        "TrueHD", "DTS-HD", "FLAC", "PCM" -> 4
        "Atmos", "DDP", "DTS", "Opus" -> 3
        "AC3", "AAC", "Vorbis" -> 2
        "MP3" -> 1
        else -> 0
    }

    private fun best(tracks: List<TrackItem>): TrackItem? = tracks.maxWithOrNull(
        compareBy<TrackItem> { quality(it) }
            .thenBy { it.channels }
            .thenBy { it.bitrateBps }
            .thenBy { it.isDefault }
            .thenBy { it.selected }
    )

    // Stable fingerprint: no engine-specific ID or track index; separator is stripped from labels.
    private const val SEP = '\u241f'
    private fun safe(value: String) = value.map { if (it == SEP || it.code < 32) ' ' else it }.joinToString("")
    private fun label(track: TrackItem) = safe(normalized(track.rawLabel))
    fun remember(track: TrackItem): String =
        listOf(language(track), label(track), codec(track), track.channels.toString()).map(::safe).joinToString(SEP.toString())

    fun matchRemembered(tracks: List<TrackItem>, memory: String): TrackItem? {
        val parts = memory.split(SEP)
        if (parts.size != 4) return null
        val candidates = tracks.filter { it.kind == TrackKind.AUDIO && it.supported }
        return candidates.firstOrNull { remember(it) == memory }
            ?: best(candidates.filter { !auxiliary(it) && parts[0].isNotBlank() && language(it) == parts[0] })
    }

    fun choose(tracks: List<TrackItem>, memory: String, scopedLanguage: String, global: String,
               stereoOutput: Boolean = false): TrackItem? {
        val playable = tracks.filter { it.kind == TrackKind.AUDIO && it.supported }
        if (playable.isEmpty()) return null
        matchRemembered(playable, memory)?.let { return it }
        val normal = playable.filterNot(::auxiliary).ifEmpty { playable }
        fun forOutput(candidates: List<TrackItem>): TrackItem? {
            if (stereoOutput) best(candidates.filter { it.channels == 2 })?.let { return it }
            return best(candidates)
        }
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
