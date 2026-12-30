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
    @Test fun atmosDoesNotImplyLossless() {
        val lossless = audio("thd", "eng", "truehd", 8, "TrueHD Atmos")
        val lossy = audio("ddp", "eng", "eac3", 6, "DDP Atmos")
        assertEquals(AudioFidelity.LOSSLESS, AudioQualityRanking.describe(lossless).fidelity)
        assertEquals(AudioFidelity.LOSSY, AudioQualityRanking.describe(lossy).fidelity)
        assertEquals(AudioSpatial.ATMOS, AudioQualityRanking.describe(lossy).spatial)
    }

    @Test fun dtsProfileDistinguishesMaAndHra() {
        val dts = audio("dts", "eng", "dts", 6)
        assertEquals(AudioFidelity.LOSSLESS,
            AudioQualityRanking.describe(dts.copy(codecProfile = "DTS-HD MA")).fidelity)
        assertEquals(AudioFidelity.LOSSY,
            AudioQualityRanking.describe(dts.copy(codecProfile = "DTS-HD HRA")).fidelity)
        assertEquals(AudioFidelity.UNKNOWN,
            AudioQualityRanking.describe(dts.copy(codec = "dts-hd")).fidelity)
    }

    @Test fun incompleteProfileAndConflictingLabelRemainConservative() {
        val hint = audio("ma", "eng", "dts", 6, "DTS-HD MA")
        assertEquals(AudioCodecFamily.DTS_MA, AudioQualityRanking.describe(hint).family)
        assertEquals(AudioFidelity.UNKNOWN, AudioQualityRanking.describe(hint).fidelity)
        val mislabeled = audio("aac", "eng", "aac", 2, "TrueHD Atmos")
        assertEquals(AudioFidelity.LOSSY, AudioQualityRanking.describe(mislabeled).fidelity)
        assertEquals(AudioSpatial.NONE, AudioQualityRanking.describe(mislabeled).spatial)
        assertEquals(AudioCodecFamily.MP3, AudioQualityRanking.describe(audio("mp3", "eng", "mp4a.6b")).family)
        assertEquals(AudioCodecFamily.AAC_LC, AudioQualityRanking.describe(
            audio("lc", "eng", "aac").copy(codecProfile = "LC")).family)
    }

    @Test fun routeSelectsStereoOrMatchingSurroundAndPreservesLanguage() {
        val thd = audio("thd", "eng", "truehd", 8, "TrueHD Atmos")
        val ma = audio("ma", "eng", "dts", 6).copy(codecProfile = "DTS-HD MA")
        val stereo = audio("flac", "eng", "flac")
        val dub = audio("dub", "chi", "truehd", 8)
        val all = listOf(thd, ma, stereo, dub)
        fun choose(out: AudioOutputProfile) = AudioTrackPolicy.choose(all, "", "", "英语", output = out)
        assertEquals(stereo, choose(AudioOutputProfile(maxChannels = 2)))
        assertEquals(ma, choose(AudioOutputProfile(maxChannels = 6)))
        assertEquals(thd, choose(AudioOutputProfile(maxChannels = 8,
            passthroughCodecs = setOf(AudioCodecFamily.TRUEHD))))
    }

    @Test fun unknownBitrateDoesNotLoseToUnrelatedHighBitrate() {
        val flac = audio("f", "eng", "flac")
        val aac = audio("a", "eng", "aac").copy(bitrateBps = 900000)
        assertEquals(flac, AudioTrackPolicy.choose(listOf(aac, flac), "", "", "英语",
            output = AudioOutputProfile(maxChannels = 2)))
    }

    @Test fun rememberedLanguageFallbackRespectsOutput() {
        val old = audio("old", "eng", "ac3", 6, "old")
        val surround = audio("thd", "eng", "truehd", 8)
        val stereo = audio("f", "eng", "flac")
        assertEquals(stereo, AudioTrackPolicy.choose(listOf(surround, stereo),
            AudioTrackPolicy.remember(old), "", "国语", output = AudioOutputProfile(maxChannels = 2)))
        val legacy = AudioTrackPolicy.remember(old).substringBeforeLast('\u241f')
        assertEquals(old, AudioTrackPolicy.choose(listOf(surround, old), legacy, "", "英语"))
    }
}
