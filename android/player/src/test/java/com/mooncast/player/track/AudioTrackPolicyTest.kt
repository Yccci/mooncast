package com.mooncast.player.track

import com.mooncast.player.TrackItem
import com.mooncast.player.TrackKind
import org.junit.Assert.assertEquals
import org.junit.Test

class AudioTrackPolicyTest {
    @Test fun stereoOutputPreservesLanguageAndManualSelection() {
        val surround = audio("multi", "eng", "truehd", 8)
        val stereo = audio("two", "eng", "aac")
        val tracks = listOf(surround, stereo, audio("dub", "chi", "aac"))
        assertEquals(stereo, AudioTrackPolicy.choose(tracks, "", "", "英语", stereoOutput = true))
        assertEquals(surround, AudioTrackPolicy.choose(tracks, AudioTrackPolicy.remember(surround),
            "", "英语", stereoOutput = true))
    }

    private fun audio(id: String, lang: String, codec: String, channels: Int = 2,
        name: String = "", default: Boolean = false, supported: Boolean = true,
        selected: Boolean = false) = TrackItem(id, TrackKind.AUDIO, 0, 0, name,
        rawLabel = name, language = lang, codec = codec, channels = channels,
        selected = selected, supported = supported, isDefault = default)

    @Test fun rememberedTrackWinsOverGlobalAndSurvivesDifferentId() {
        val remembered = audio("old", "yue", "aac", name = "粤语")
        val restored = remembered.copy(id = "new")
        val better = audio("better", "yue", "truehd", 8)
        val mandarin = audio("mandarin", "chi", "truehd", 8)
        assertEquals(restored, AudioTrackPolicy.choose(listOf(better, mandarin, restored),
            AudioTrackPolicy.remember(remembered), "", "国语"))
    }

    @Test fun sameLanguagePrefersPlayableQualityAndSkipsCommentary() {
        val aac = audio("aac", "chi", "aac")
        val dts = audio("dts", "chi", "dts-hd", 6)
        val unsupported = audio("unsupported", "chi", "truehd", 8, supported = false)
        val commentary = audio("comment", "chi", "truehd", 8, name = "导演评论")
        assertEquals(dts, AudioTrackPolicy.choose(listOf(aac, unsupported, commentary, dts), "", "", "国语"))
    }

    @Test fun noLanguageMatchKeepsOriginalLanguage() {
        val original = audio("orig", "jpn", "aac", default = true)
        val dubbed = audio("dub", "chi", "truehd", 8, name = "国语配音", selected = true)
        assertEquals(original, AudioTrackPolicy.choose(listOf(dubbed, original), "", "", "英语"))
    }

    @Test fun explicitOriginalWinsInOriginalMode() {
        val original = audio("orig", "eng", "aac", name = "Original")
        val dub = audio("dub", "chi", "truehd", 8, default = true)
        assertEquals(original, AudioTrackPolicy.choose(listOf(dub, original), "", "", AudioTrackPolicy.ORIGINAL))
    }

    @Test fun legacyScopedLanguageWinsOverGlobal() {
        val cantonese = audio("c", "yue", "aac")
        val mandarin = audio("m", "chi", "aac")
        assertEquals(cantonese, AudioTrackPolicy.choose(listOf(mandarin, cantonese), "", "粤语", "国语"))
    }
}
