package com.mooncast.app.tv

import org.junit.Assert.assertEquals
import org.junit.Test

class TvDisplayScaleTest {
    @Test fun onlyAdjustNarrowLogicalScreens() {
        assertEquals(320, TvDisplayScale.targetDensityDpi(720, 320, 2f))
        assertEquals(320, TvDisplayScale.targetDensityDpi(1080, 320, 2f))
        assertEquals(320, TvDisplayScale.targetDensityDpi(720, 480, 3f))
        assertEquals(480, TvDisplayScale.targetDensityDpi(0, 480, 3f))
        assertEquals(120, TvDisplayScale.targetDensityDpi(240, 320, 2f))
    }
}
