package com.mooncast.app.tv.widget

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class TvWallTravelTest {
    private val travel = TvWallTravel()

    @Test fun consecutiveMovesKeepTheDisplayedPosition() {
        assertTrue(travel.move(210f, 0f, 200, 300))
        assertEquals(-210f, travel.offsetX, 0.001f)
        travel.step(0.04f)
        val previous = 210f + travel.offsetX
        assertTrue(previous in 1f..209f)
        assertTrue(travel.move(210f, 0f, 200, 300))
        assertEquals(previous, 420f + travel.offsetX, 0.001f)
        travel.step(0.016f)
        assertTrue(420f + travel.offsetX > previous)
        val beforeReverse = 420f + travel.offsetX
        assertTrue(travel.move(-210f, 0f, 200, 300))
        assertEquals(beforeReverse, 210f + travel.offsetX, 0.001f)
        repeat(60) { travel.step(1f / 60f) }
        assertEquals(0f, travel.offsetX, 0f)
    }

    @Test fun rowMovementSettlesAtDifferentFrameRates() {
        for (fps in listOf(24, 30, 60, 120)) {
            assertTrue(travel.move(0f, 312f, 200, 300))
            assertEquals(-312f, travel.offsetY, 0f)
            repeat(fps) { travel.step(1f / fps) }
            assertEquals(0f, travel.offsetY, 0f)
            assertFalse(travel.step(0.016f))
        }
    }

    @Test fun wrapAndDetachClearBothAxes() {
        travel.move(210f, 312f, 200, 300)
        travel.step(0.032f)
        assertFalse(travel.move(-840f, 0f, 200, 300))
        assertEquals(0f, travel.offsetX, 0f)
        assertEquals(0f, travel.offsetY, 0f)
        travel.move(0f, -312f, 200, 300)
        travel.reset()
        assertFalse(travel.step(0.016f))
    }
}
