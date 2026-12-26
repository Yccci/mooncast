package com.mooncast.app.player

import org.junit.Assert.*
import org.junit.Test

class TvPlaybackPolicyTest {
    @Test fun prefersExactCadenceIncludingFractionalRates() {
        val modes = listOf(23.976f, 24f, 50f, 60f)
        assertEquals(23.976f, TvPlaybackPolicy.matchRate(23.976f, 60f, modes))
        assertEquals(50f, TvPlaybackPolicy.matchRate(25f, 60f, modes))
        assertEquals(24f, TvPlaybackPolicy.matchRate(24f, 60f, modes))
    }

    @Test fun noSwitchWhenAlreadyMatchedOrUnsupported() {
        assertNull(TvPlaybackPolicy.matchRate(24f, 120f, listOf(24f, 60f, 120f)))
        assertNull(TvPlaybackPolicy.matchRate(30f, 60f, listOf(30f, 60f)))
        assertNull(TvPlaybackPolicy.matchRate(25f, 60f, listOf(24f, 60f)))
        assertNull(TvPlaybackPolicy.matchRate(Float.NaN, 60f, listOf(24f)))
    }

    @Test fun progressWatchdogResetsOnSeekAndPause() {
        val watch = PlaybackProgressCheck()
        assertFalse(watch.stalled(0, 5000))
        assertFalse(watch.stalled(29999, 5000))
        assertFalse(watch.stalled(30000, 1000))
        assertTrue(watch.stalled(60000, 1000))
        watch.reset()
        assertFalse(watch.stalled(150000, 1000))
        assertFalse(watch.stalled(180000, 1100))
    }
}
