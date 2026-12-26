package com.mooncast.player.engine

import android.media.AudioFormat
import org.junit.Assert.assertEquals
import org.junit.Test

class HdmiFormatsTest {
    @Test fun noAdvertisedFormatsMeansPcm() {
        assertEquals("", spdifFormats(emptySet()))
        assertEquals("", spdifFormats(setOf(AudioFormat.ENCODING_PCM_16BIT)))
    }

    @Test fun onlyAdvertisedFormatsAreEnabled() {
        assertEquals("ac3,dts", spdifFormats(setOf(AudioFormat.ENCODING_DTS, AudioFormat.ENCODING_AC3)))
    }
}
