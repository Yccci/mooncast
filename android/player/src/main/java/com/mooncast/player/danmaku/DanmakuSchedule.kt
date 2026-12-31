package com.mooncast.player.danmaku

import kotlin.math.abs
import kotlin.math.min

/** Poll the video clock near a cue. Keep a bounded delay in gaps so seeks still wake the overlay. */
internal fun nextSampleMs(nextSec: Double?, positionSec: Double, speed: Float): Long {
    val gap = nextSec?.minus(positionSec) ?: return 600L
    return (gap * 1000.0 / speed.coerceAtLeast(0.25f)).toLong().coerceIn(80L, 600L)
}

/** One pass over live comments, followed by two distance passes over reusable lane storage. */
internal class ScrollLanes {
    private var occupied = BooleanArray(0)
    private var gap = FloatArray(0)
    private var distance = IntArray(0)
    private var count = 0

    fun reset(rows: Int) {
        count = rows
        if (rows > gap.size) {
            occupied = BooleanArray(rows)
            gap = FloatArray(rows)
            distance = IntArray(rows)
        }
        occupied.fill(false, 0, rows)
        gap.fill(Float.POSITIVE_INFINITY, 0, rows)
    }

    fun block(row: Int) {
        if (row in 0 until count) gap[row] = Float.NEGATIVE_INFINITY
    }

    fun record(row: Int, entryGap: Float) {
        if (row !in 0 until count) return
        occupied[row] = true
        gap[row] = min(gap[row], entryGap)
    }

    fun pick(): Int {
        var previous = -count - 1
        for (i in 0 until count) {
            if (occupied[i]) previous = i
            distance[i] = if (previous < 0) count else i - previous
        }
        var next = count * 2
        var best = -1
        var bestScore = Float.NEGATIVE_INFINITY
        var fallback = -1
        var bestGap = Float.NEGATIVE_INFINITY
        val center = (count - 1) / 2f
        for (i in count - 1 downTo 0) {
            if (occupied[i]) next = i
            if (gap[i] < 16f) continue
            if (occupied[i]) {
                if (gap[i] >= bestGap) {
                    fallback = i
                    bestGap = gap[i]
                }
            } else {
                val score = min(distance[i], next - i) * 1000f - abs(i - center)
                if (score >= bestScore) {
                    best = i
                    bestScore = score
                }
            }
        }
        return if (best >= 0) best else fallback
    }
}

/** Use display timestamps to avoid accumulating rounding error on 59.94 Hz TVs. */
internal class FramePacer {
    private var deadline = 0L
    fun reset() { deadline = 0L }

    fun due(timeNs: Long, fps: Int): Boolean {
        val period = 1_000_000_000L / fps
        if (timeNs + 1_000_000L < deadline) return false
        deadline = if (deadline == 0L || timeNs - deadline >= period) timeNs + period else deadline + period
        return true
    }
}

/** The sparsest setting needs a slightly longer pending window, not a higher live cap. */
internal fun pendingWindowSec(density: Int): Double = if (density == 0) 3.0 else 1.5

internal data class ClockSample(val positionSec: Double, val reason: String? = null)

/**
 * Compare media progress with elapsed monotonic time. Normal scheduling delays and
 * small clock corrections must not clear live comments. Explicit seeks wait for the
 * engine to report its target instead of accepting a stale pre-seek position.
 */
internal class DanmakuPlaybackClock {
    private var initialized = false
    private var position = 0.0
    private var lastMs = 0L
    private var moving = false
    private var lastSpeed = 1f
    private var target: Double? = null
    private var seekAt = 0L

    fun reset() {
        initialized = false
        target = null
    }

    fun awaitingSeek() = target != null

    fun seek(targetSec: Double, nowMs: Long) {
        target = targetSec.coerceAtLeast(0.0)
        seekAt = nowMs
    }

    fun sample(rawSec: Double, nowMs: Long, playing: Boolean, speed: Float): ClockSample {
        if (!rawSec.isFinite() || rawSec < 0.0) return ClockSample(position)
        val pending = target
        if (pending != null) {
            val age = (nowMs - seekAt).coerceAtLeast(0L)
            // A short forward seek can legitimately report a slightly later position.
            val tolerance = 0.35 + if (playing) age / 1000.0 * speed.coerceAtLeast(0.25f) else 0.0
            if (abs(rawSec - pending) > tolerance && age < 2000L) return ClockSample(position)
            target = null
            return accept(rawSec, nowMs, playing, speed, if (age >= 2000L) "seek-timeout" else "seek")
        }
        if (!initialized) return accept(rawSec, nowMs, playing, speed)
        val elapsed = (nowMs - lastMs).coerceAtLeast(0L) / 1000.0
        val allowed = if (moving || playing) elapsed * maxOf(lastSpeed, speed, 0.25f) else 0.0
        val delta = rawSec - position
        val reason = when {
            delta < -0.75 -> "backward-discontinuity"
            delta > allowed + 1.5 -> "forward-discontinuity"
            else -> null
        }
        return accept(if (reason == null) maxOf(position, rawSec) else rawSec,
            nowMs, playing, speed, reason)
    }

    private fun accept(value: Double, nowMs: Long, playing: Boolean, speed: Float,
                       reason: String? = null): ClockSample {
        initialized = true
        position = value
        lastMs = nowMs
        moving = playing
        lastSpeed = speed
        return ClockSample(position, reason)
    }
}
