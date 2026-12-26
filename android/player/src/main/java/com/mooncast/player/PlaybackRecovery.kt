package com.mooncast.player

/** One bounded recovery chain per source. Do not persist automatic choices. */
class PlaybackRecovery {
    enum class Step { RETRY_SOURCE, PCM, MPV, SOFTWARE, STOP }
    private val tried = mutableSetOf<Step>()

    fun next(
        fault: PlaybackFault, kernel: PlayerKernel, legacy: Boolean, hardware: Boolean,
        passthrough: Boolean
    ): Step {
        fun once(step: Step) = tried.add(step)
        return when {
            fault == PlaybackFault.SOURCE || fault == PlaybackFault.OTHER ->
                if (once(Step.RETRY_SOURCE)) Step.RETRY_SOURCE else Step.STOP
            fault == PlaybackFault.AUDIO && passthrough && once(Step.PCM) -> Step.PCM
            kernel == PlayerKernel.EXO && !legacy && once(Step.MPV) -> Step.MPV
            fault == PlaybackFault.VIDEO && hardware && once(Step.SOFTWARE) -> Step.SOFTWARE
            else -> Step.STOP
        }
    }
}
