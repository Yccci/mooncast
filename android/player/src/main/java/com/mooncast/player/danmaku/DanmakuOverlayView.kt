package com.mooncast.player.danmaku

import android.content.Context
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.Paint
import android.util.AttributeSet
import android.view.View
import kotlin.math.max
import kotlin.math.min
import kotlin.math.abs
import android.os.SystemClock

data class DanmakuComment(
    val time: Double,
    val mode: Int,
    val color: Int,
    val text: String
)

data class DanmakuStyle(
    val fontScale: Float = 1f,
    val area: Float = 0.5f,
    val speed: Float = 1f,
    val opacity: Float = 0.9f,
    val density: Int = 1
)

/**
 * Canvas overlay drawn above the video surface. Not a subtitle track.
 */
class DanmakuOverlayView @JvmOverloads constructor(
    context: Context,
    attrs: AttributeSet? = null
) : View(context, attrs) {

    private val textPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        textSize = 36f
        isFakeBoldText = true
        color = Color.WHITE
    }
    private val strokePaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        textSize = 36f
        isFakeBoldText = true
        style = Paint.Style.STROKE
        strokeWidth = 5f
        color = Color.argb(170, 0, 0, 0)
    }

    private var comments: List<DanmakuComment> = emptyList()
    private var cursor = 0
    private var lastTime = 0.0
    private var playbackTime = 0.0
    private var paused = true
    private var overlayEnabled = true
    private var style = DanmakuStyle()
    private val live = ArrayList<Live>()
    private var lastFrameNs = 0L
    private var resetPending = true
    private var openingText: String? = null
    private var openingX = Float.NaN
    private var openingWidth = 0f
    private var nextSpawnMs = 0L
    private val recent = HashMap<String, Double>()
    private val densityMax = intArrayOf(5, 12, 20, 40, Int.MAX_VALUE)
    private val densityRate = intArrayOf(1, 3, 5, 10, Int.MAX_VALUE)

    private data class Live(
        val text: String,
        val color: Int,
        val mode: Int,
        var x: Float,
        var y: Float,
        val width: Float,
        val baseSpeed: Float,
        var remaining: Float
    )

    init {
        setWillNotDraw(false)
        isClickable = false
        isFocusable = false
    }

    fun setComments(items: List<DanmakuComment>, alreadySorted: Boolean = false) {
        comments = if (alreadySorted) items else items.sortedBy { it.time }
        resetPending = true
        live.clear()
        invalidate()
    }

    /** Not part of the timed comment list, so seeks never replay the announcement. */
    fun showOpeningNotice(message: String) {
        openingText = message
        openingX = Float.NaN
        openingWidth = 0f
        invalidate()
    }

    fun clearOpeningNotice() {
        openingText = null
        openingX = Float.NaN
        openingWidth = 0f
        invalidate()
    }

    fun hasContent(): Boolean = comments.isNotEmpty() || openingText != null || live.isNotEmpty()

    fun hasPendingComments(): Boolean = live.isNotEmpty() || openingText != null ||
        (cursor < comments.size && comments[cursor].time <= playbackTime + 1.5)

    private var buffering = false

    fun setPlayback(timeSec: Double, isPaused: Boolean, isBuffering: Boolean = false) {
        val changed = paused != isPaused || buffering != isBuffering
        buffering = isBuffering
        if (!changed && playbackTime == timeSec) return
        playbackTime = timeSec
        paused = isPaused
        if (overlayEnabled && hasContent() && (changed || resetPending || live.isNotEmpty() || openingText != null ||
                timeSec + 0.08 < lastTime || (cursor < comments.size && comments[cursor].time <= timeSec))) invalidate()
    }

    fun setOverlayEnabled(on: Boolean) {
        if (overlayEnabled != on) resetPending = true
        overlayEnabled = on
        if (!on) {
            live.clear()
            clearOpeningNotice()
        }
        invalidate()
    }

    fun setStyle(fontScale: Float, area: Float, speed: Float, opacity: Float, density: Int = 1) {
        val next = DanmakuStyle(
            fontScale = fontScale.coerceIn(0.6f, 2f),
            area = area.coerceIn(0.25f, 1f),
            speed = speed.coerceIn(0.5f, 2f),
            opacity = opacity.coerceIn(0.2f, 1f),
            density = density.coerceIn(0, 4)
        )
        if (style.fontScale != next.fontScale || style.area != next.area || style.density != next.density) resetPending = true
        style = next
        applyPaintStyle()
        invalidate()
    }

    private fun applyPaintStyle() {
        val px = 36f * style.fontScale
        textPaint.textSize = px
        strokePaint.textSize = px
        strokePaint.strokeWidth = max(3f, px * 0.12f)
        val alpha = (style.opacity * 255f).toInt().coerceIn(50, 255)
        textPaint.alpha = alpha
        strokePaint.alpha = (alpha * 0.7f).toInt().coerceIn(30, 255)
    }

    private fun rowH(): Float = 42f * style.fontScale

    override fun onSizeChanged(w: Int, h: Int, oldw: Int, oldh: Int) {
        super.onSizeChanged(w, h, oldw, oldh)
        resetPending = true
    }

    private fun resetAt(now: Double) {
        var lo = 0
        var hi = comments.size
        while (lo < hi) {
            val mid = (lo + hi) ushr 1
            if (comments[mid].time < now - 0.2) lo = mid + 1 else hi = mid
        }
        cursor = lo
        live.clear()
        nextSpawnMs = 0L
        recent.clear()
        lastTime = now
        resetPending = false
    }

    private fun scroll(mode: Int): Boolean = mode != 4 && mode != 5

    override fun onDraw(canvas: Canvas) {
        super.onDraw(canvas)
        if (!overlayEnabled || (comments.isEmpty() && openingText == null) || width <= 0 || height <= 0) return
        val nowNs = System.nanoTime()
        val dt = if (lastFrameNs == 0L) 0.016f else min(0.05f, (nowNs - lastFrameNs) / 1_000_000_000f)
        lastFrameNs = nowNs
        if (resetPending || playbackTime + 0.08 < lastTime || playbackTime - lastTime > 1.5) resetAt(playbackTime)
        val rowH = rowH()
        applyPaintStyle()
        val notice = openingText
        if (notice != null && !paused) {
            openingWidth = textPaint.measureText(notice) + 8f
            if (openingX.isNaN()) openingX = width.toFloat()
            // A complete crossing takes roughly seven seconds, independent of resolution.
            openingX -= (width + openingWidth) / 7f * dt
            if (openingX + openingWidth < 0f) clearOpeningNotice()
        }
        if (!paused) {
            val iter = live.iterator()
            while (iter.hasNext()) {
                val it = iter.next()
                if (scroll(it.mode)) {
                    it.x -= it.baseSpeed * style.speed * dt
                    if (it.x + it.width < -8f) iter.remove()
                } else {
                    it.remaining -= dt
                    if (it.remaining <= 0f) iter.remove()
                }
            }
            // Let the notice enter first; other lanes can then carry normal comments.
            if (!buffering && (openingText == null || (!openingX.isNaN() && openingX < width - 24f))) {
                spawn(SystemClock.elapsedRealtime())
            } else if (!buffering) {
                // Drop elapsed comments rather than releasing them in a burst later.
                while (cursor < comments.size && comments[cursor].time <= playbackTime) cursor++
            }
        }
        applyPaintStyle()
        for (it in live) {
            textPaint.color = it.color or Color.BLACK
            textPaint.alpha = (style.opacity * 255f).toInt().coerceIn(50, 255)
            strokePaint.textSize = textPaint.textSize
            canvas.drawText(it.text, it.x, it.y + rowH, strokePaint)
            canvas.drawText(it.text, it.x, it.y + rowH, textPaint)
        }
        openingText?.let { message ->
            if (!openingX.isNaN()) {
                textPaint.color = Color.rgb(255, 221, 112)
                textPaint.alpha = 255
                canvas.drawText(message, openingX, 8f + rowH, strokePaint)
                canvas.drawText(message, openingX, 8f + rowH, textPaint)
            }
        }
        if (!paused && (live.isNotEmpty() || openingText != null)) {
            postInvalidateOnAnimation()
        }
        lastTime = playbackTime
    }

    private fun spawn(nowMs: Long) {
        if (comments.isEmpty()) return
        val rowH = rowH()
        val rows = max(0, ((height * style.area - 8f) / rowH).toInt())
        val allRows = max(0, ((height - 16f) / rowH).toInt())
        val cap = densityMax[style.density]
        val rate = densityRate[style.density]
        // Smooth pacing: both the per-second rate and the live cap constrain the interval.
        // The cursor is also a bounded-time pending queue; never replay a large backlog.
        val intervalMs = if (rate == Int.MAX_VALUE) 50L else
            max((1000.0 / rate).toLong(), (7500.0 / cap).toLong())
        while (cursor < comments.size && comments[cursor].time < playbackTime - 1.5) cursor++
        if (nowMs < nextSpawnMs || live.size >= cap) return
        recent.entries.removeAll { it.value < playbackTime - 3.0 }
        var attempts = 0
        while (cursor < comments.size && comments[cursor].time <= playbackTime && attempts++ < 64) {
            val c = comments[cursor]
            if (c.text.isBlank()) { cursor++; continue }
            val key = c.text.trim().replace(Regex("\\s+"), " ")
            if (recent.containsKey(key)) { cursor++; continue }
            val textW = textPaint.measureText(c.text) + 8f
            // Constant screen-relative speed prevents a synchronized wave of long-lived tracks on 4K.
            val speed = max(60f, width / 7f)
            val count = if (scroll(c.mode)) rows else min(4, allRows)
            var y: Float? = null
            if (scroll(c.mode)) {
                val row = pickScrollRow(count, rowH, speed)
                if (row != null) y = 8f + row * rowH
            } else {
                for (row in 0 until count) {
                    val candidate = if (c.mode == 4) height - 8f - (row + 1) * rowH else 8f + row * rowH
                    if (openingText != null && abs(candidate - 8f) < rowH) continue
                    if (!laneBlocked(candidate, rowH, c.mode, speed)) {
                        y = candidate
                        break
                    }
                }
            }
            if (count == 0) { cursor++; continue }
            val targetY = y ?: return
            cursor++
            live.add(Live(c.text, rgb(c.color), c.mode,
                if (scroll(c.mode)) width + 8f else (width - textW) / 2f,
                targetY, textW, speed, 4.2f))
            nextSpawnMs = nowMs + intervalMs
            recent[key] = playbackTime
            return
        }
    }

    private fun laneBlocked(candidate: Float, rowH: Float, mode: Int, speed: Float): Boolean {
        return live.any { item ->
            if (abs(item.y - candidate) >= rowH) false
            else if (!scroll(mode) || !scroll(item.mode)) true
            else {
                val gap = width + 8f - (item.x + item.width)
                val remaining = max(0f, item.x + item.width + 20f)
                gap < 16f || (speed > item.baseSpeed && gap - (speed - item.baseSpeed) * remaining / item.baseSpeed < 16f)
            }
        }
    }

    private fun occupiedScrollRows(rowCount: Int, rowH: Float): List<Int> {
        val rows = ArrayList<Int>()
        for (row in 0 until rowCount) {
            val y = 8f + row * rowH
            if (live.any { scroll(it.mode) && abs(it.y - y) < rowH }) rows.add(row)
        }
        return rows
    }

    private fun minDistToOccupied(row: Int, occupied: List<Int>): Int {
        var dist = Int.MAX_VALUE
        for (other in occupied) dist = min(dist, abs(row - other))
        return dist
    }

    private fun laneEntryGap(candidate: Float, rowH: Float): Float {
        var gap = Float.POSITIVE_INFINITY
        var any = false
        for (item in live) {
            if (abs(item.y - candidate) >= rowH) continue
            any = true
            gap = min(gap, width + 8f - (item.x + item.width))
        }
        return if (any) gap else Float.POSITIVE_INFINITY
    }

    /** Spread scrolling comments: farthest empty lane, otherwise the lane with the largest entry gap. */
    private fun pickScrollRow(rowCount: Int, rowH: Float, speed: Float): Int? {
        val occupied = occupiedScrollRows(rowCount, rowH)
        val emptyFree = ArrayList<Int>()
        val busyFree = ArrayList<Int>()
        for (row in 0 until rowCount) {
            val candidate = 8f + row * rowH
            if (openingText != null && abs(candidate - 8f) < rowH) continue
            if (laneBlocked(candidate, rowH, 1, speed)) continue
            if (occupied.contains(row)) busyFree.add(row) else emptyFree.add(row)
        }
        val pool = if (emptyFree.isNotEmpty()) emptyFree else busyFree
        if (pool.isEmpty()) return null
        val center = (rowCount - 1) / 2f
        if (emptyFree.isNotEmpty()) {
            var best = pool[0]
            var bestScore = Float.NEGATIVE_INFINITY
            for (row in pool) {
                val dist = if (occupied.isNotEmpty()) minDistToOccupied(row, occupied).toFloat() else 0f
                val score = if (occupied.isNotEmpty()) dist * 1000f - abs(row - center) else -abs(row - center)
                if (score > bestScore) {
                    bestScore = score
                    best = row
                }
            }
            return best
        }
        var best = pool[0]
        var bestGap = Float.NEGATIVE_INFINITY
        for (row in pool) {
            val gap = laneEntryGap(8f + row * rowH, rowH)
            if (gap > bestGap) {
                bestGap = gap
                best = row
            }
        }
        return best
    }

    private fun rgb(color: Int): Int {
        val c = color and 0xffffff
        return Color.rgb((c shr 16) and 0xff, (c shr 8) and 0xff, c and 0xff)
    }
}
