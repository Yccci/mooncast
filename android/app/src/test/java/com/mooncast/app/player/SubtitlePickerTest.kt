package com.mooncast.app.player

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class SubtitlePickerTest {

    private fun sub(fid: String, name: String) =
        SubtitlePicker.Candidate(id = fid, label = name, fid = fid)

    @Test
    fun prefersRememberedFidThenName() {
        val subs = listOf(
            sub("a", "Show.S01E02.cht.srt"),
            sub("b", "Show.S01E02.chs.ass")
        )
        assertEquals(
            "a",
            SubtitlePicker.pickBestSubtitle(
                subs,
                "Show.S01E02.mkv",
                SubtitlePicker.Options(preferredFid = "a")
            )?.fid
        )
        assertEquals(
            "b",
            SubtitlePicker.pickBestSubtitle(
                subs,
                "Show.S01E02.mkv",
                SubtitlePicker.Options(preferredName = "Show.S01E02.chs.ass")
            )?.fid
        )
    }

    @Test
    fun episodeMatchPrefersBilingualAssOverLastSidecar() {
        val subs = listOf(
            sub("1", "Show.S01E01.cht.srt"),
            sub("2", "Show.S01E02.cht.srt"),
            sub("3", "Show.S01E02.简英.ass"),
            sub("4", "Show.S01E03.chs.srt")
        )
        val picked = SubtitlePicker.pickBestSubtitle(
            subs,
            "Show.S01E02.1080p.mkv",
            SubtitlePicker.Options(isSingleMovie = false)
        )
        assertEquals("3", picked?.fid)
    }

    @Test
    fun unmatchedMultiEpisodeStaysClosed() {
        val subs = listOf(
            sub("1", "Show.S01E01.chs.srt"),
            sub("2", "Show.S01E03.chs.srt")
        )
        assertNull(
            SubtitlePicker.pickBestSubtitle(
                subs,
                "Show.S01E02.mkv",
                SubtitlePicker.Options(isSingleMovie = false)
            )
        )
    }

    @Test
    fun movieFallsBackToQualityScore() {
        val subs = listOf(
            sub("vtt", "Movie.cht.vtt"),
            sub("ass", "Movie.chs.ass"),
            sub("srt", "Movie.chs.srt")
        )
        val picked = SubtitlePicker.pickBestSubtitle(
            subs,
            "Movie.mkv",
            SubtitlePicker.Options(isSingleMovie = true)
        )
        assertEquals("ass", picked?.fid)
    }

    @Test
    fun qualityScoreRanksBilingualSimplifiedTraditionalAndFormat() {
        assertEquals(48, SubtitlePicker.subtitleQualityScore("片名.简英.ass"))
        assertEquals(35, SubtitlePicker.subtitleQualityScore("片名.chs.srt"))
        assertEquals(22, SubtitlePicker.subtitleQualityScore("片名.cht.vtt"))
    }
}
