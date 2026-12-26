package com.mooncast.player

import com.mooncast.player.PlaybackRecovery.Step
import org.junit.Assert.assertEquals
import org.junit.Test

class PlaybackRecoveryTest {
    private val recovery = PlaybackRecovery()
    private fun next(fault: PlaybackFault, legacy: Boolean = false, mpv: Boolean = false,
                     hardware: Boolean = true) =
        recovery.next(fault, if (mpv) PlayerKernel.MPV else PlayerKernel.EXO,
            legacy, hardware, true)

    @Test fun networkRetryIsBoundedAndDoesNotConsumeDecoderRecovery() {
        assertEquals(Step.RETRY_SOURCE, next(PlaybackFault.SOURCE))
        assertEquals(Step.STOP, next(PlaybackFault.SOURCE))
        assertEquals(Step.MPV, next(PlaybackFault.VIDEO))
    }

    @Test fun audioNeverTogglesVideoDecoding() {
        assertEquals(Step.PCM, next(PlaybackFault.AUDIO))
        assertEquals(Step.MPV, next(PlaybackFault.AUDIO))
        assertEquals(Step.STOP, next(PlaybackFault.AUDIO, mpv = true))
    }

    @Test fun legacyNeverSelectsMpv() {
        assertEquals(Step.SOFTWARE, next(PlaybackFault.VIDEO, legacy = true))
        assertEquals(Step.STOP, next(PlaybackFault.VIDEO, legacy = true))
    }

    @Test fun noAlternativeStopsImmediately() {
        assertEquals(Step.STOP, next(PlaybackFault.VIDEO, mpv = true, hardware = false))
    }
}
