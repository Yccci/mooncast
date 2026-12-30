package com.mooncast.player.danmaku

import org.junit.Assert.assertEquals
import org.junit.Test

class DanmakuScheduleTest {
    @Test fun frameRateFollowsDisplayClock() {
        for (hz in listOf(60, 90, 120)) {
            for (fps in listOf(30, 60)) {
                val clock = FramePacer()
                assertEquals(fps, (0 until hz).count { clock.due(it * 1_000_000_000L / hz, fps) })
                assertEquals(true, clock.due(3_000_000_000L, fps))
                assertEquals(false, clock.due(3_001_000_000L, fps))
                clock.reset()
                assertEquals(true, clock.due(3_002_000_000L, fps))
            }
        }
    }

    @Test fun sampleDelayTracksSpeedAndBoundsSeekLatency() {
        assertEquals(80L, nextSampleMs(1.0, 2.0, 1f))
        assertEquals(500L, nextSampleMs(1.5, 1.0, 1f))
        assertEquals(250L, nextSampleMs(1.5, 1.0, 2f))
        assertEquals(600L, nextSampleMs(30.0, 1.0, 1f))
        assertEquals(600L, nextSampleMs(null, 1.0, 1f))
    }

    @Test fun preferCenterThenSpreadAndReuseStorage() {
        val lanes = ScrollLanes()
        lanes.reset(5)
        assertEquals(2, lanes.pick())
        lanes.record(2, 32f)
        assertEquals(0, lanes.pick())
        lanes.block(0)
        assertEquals(4, lanes.pick())
        lanes.reset(2)
        assertEquals(0, lanes.pick())
        lanes.reset(0)
        assertEquals(-1, lanes.pick())
    }

    @Test fun tightestGapWinsWithinEachLane() {
        val lanes = ScrollLanes()
        lanes.reset(3)
        lanes.record(0, 200f)
        lanes.record(0, 8f)
        lanes.record(1, 16f)
        lanes.record(2, 17f)
        assertEquals(2, lanes.pick())
        lanes.block(2)
        assertEquals(1, lanes.pick())
        lanes.block(1)
        assertEquals(-1, lanes.pick())
    }
}
