package com.mooncast.app.player

import kotlin.math.abs
import kotlin.math.roundToInt

internal class PlaybackProgressCheck {
    private var lastPosition = -1L
    private var changedAt = 0L
    fun reset() { lastPosition = -1L }
    fun stalled(now: Long, position: Long): Boolean {
        if (position < 0) {
            reset()
            return false
        }
        if (position != lastPosition) {
            lastPosition = position
            changedAt = now
        }
        return now - changedAt >= 30_000L
    }
}

internal object TvPlaybackPolicy {
    fun matchRate(fps: Float, current: Float, rates: List<Float>): Float? {
        if (!fps.isFinite() || fps !in 10f..120f) return null
        fun error(rate: Float): Float {
            val multiple = (rate / fps).roundToInt().coerceAtLeast(1)
            return abs(rate / multiple - fps)
        }
        val best = rates.filter { it.isFinite() && it in 20f..240f && error(it) <= 0.065f }
            .minWithOrNull(compareBy<Float> { if (error(it) < 0.01f) 0 else 1 }.thenBy { abs(it - current) })
            ?: return null
        return if (error(current) <= error(best) + 0.01f) null else best
    }
}
