package com.mooncast.player.ui

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class TvSeekTargetTest {
    private val seekTarget = TvSeekTarget()

    @Test fun repeatsAccumulateWithoutDependingOnDecoderProgress() {
        assertEquals(15_000L, seekTarget.advance(5_000L, 90_000L, 10_000L, 0, 0L))
        assertNull(seekTarget.advance(5_000L, 90_000L, 10_000L, 1, 50L))
        assertEquals(25_000L, seekTarget.advance(5_000L, 90_000L, 10_000L, 2, 100L))
        assertEquals(55_000L, seekTarget.advance(5_000L, 90_000L, 10_000L, 8, 500L))
        assertEquals(55_000L, seekTarget.finish(true))
        assertNull(seekTarget.finish(true))
    }

    @Test fun cancellationAndBounds() {
        assertEquals(0L, seekTarget.advance(2_000L, 0L, -10_000L, 0, 0L))
        assertNull(seekTarget.finish(false))
        assertNull(seekTarget.finish(true))
        assertEquals(90_000L, seekTarget.advance(89_000L, 90_000L, 10_000L, 0, 100L))
        assertEquals(90_000L, seekTarget.finish(true))
        assertEquals(12_000L, seekTarget.advance(2_000L, -1L, 10_000L, 0, 200L))
    }
}
