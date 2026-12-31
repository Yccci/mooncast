package com.mooncast.player.danmaku

import android.content.Context
import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.Rect
import android.graphics.Color
import android.graphics.Paint
import android.util.AttributeSet
import android.view.View
import kotlin.math.max
import kotlin.math.min
import kotlin.math.abs
import kotlin.math.ceil
import kotlin.math.floor
import android.os.SystemClock
import android.os.Handler
import android.os.HandlerThread
import android.os.Looper

private val spaces = Regex("\\s+")

data class DanmakuComment(
    val time: Double,
    val mode: Int,
    val color: Int,
    val text: String
) {
    // Built on the decode worker, never in the drawing loop.
    internal val duplicateKey = text.trim().replace(spaces, " ")
}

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
    private var playbackTime = 0.0
    private val playbackClock = DanmakuPlaybackClock()
    private var timelineResets = 0L
    private var staleDrops = 0L
    private var lastResetReason = "-"
    // 1:1 位图贴图不需要双线性过滤，省掉每帧上百次采样开销。
    private val bitmapPaint = Paint()
    private val bitmaps = DanmakuBitmapQueue<TextBitmap> { it.bitmap.allocationByteCount }
    private val mainHandler = Handler(Looper.getMainLooper())
    private var rasterizer: Rasterizer? = null
    private var inFlight: DanmakuBitmapQueue.Entry<TextBitmap>? = null
    private var bitmapMode = false
    private var paused = true
    private var buffering = false
    private val lanes = ScrollLanes()
    private var pausedAt = 0L
    private var nextExpiry = Long.MAX_VALUE
    private var scheduledExpiry = Long.MAX_VALUE
    private val expireFixed = Runnable {
        scheduledExpiry = Long.MAX_VALUE
        if (!paused && overlayEnabled) invalidate()
    }

    private fun scheduleExpiry(deadline: Long) {
        if (deadline == scheduledExpiry) return
        removeCallbacks(expireFixed)
        scheduledExpiry = deadline
        if (deadline != Long.MAX_VALUE) {
            postDelayed(expireFixed, (deadline - SystemClock.elapsedRealtime()).coerceAtLeast(1L))
        }
    }

    private val targetFps = 60
    private val pacer = FramePacer()
    private var framePending = false
    private var sampleStart = 0L
    private var sampleFrames = 0
    private var measuredFps = 0
    private val animation = object : android.view.Choreographer.FrameCallback {
        override fun doFrame(frameTimeNanos: Long) {
            if (pacer.due(frameTimeNanos, targetFps)) {
                framePending = false
                invalidate()
            } else {
                android.view.Choreographer.getInstance().postFrameCallback(this)
            }
        }
    }

    private fun stopAnimation() {
        if (framePending) android.view.Choreographer.getInstance().removeFrameCallback(animation)
        framePending = false
        pacer.reset()
        lastFrameNs = 0L
        sampleStart = 0L
        measuredFps = 0
    }

    override fun onDetachedFromWindow() {
        scheduleExpiry(Long.MAX_VALUE)
        lastFrameNs = 0L
        stopAnimation()
        clearLive()
        releaseRasterizer()
        super.onDetachedFromWindow()
    }

    private var lastMeasured: String? = null
    private var measuredWidth = 0f
    private var renderCount = 0L
    private var renderNanos = 0L
    private var longestNanos = 0L

    fun diagnostics(): String {
        val avg = renderNanos / renderCount.coerceAtLeast(1L) / 1000
        val renderer = if (android.os.Build.VERSION.SDK_INT >= 29 && isHardwareAccelerated) "RenderNode" else "Bitmap"
        return "弹幕：$measuredFps/$targetFps FPS · 在屏 ${live.size} 条 · 绘制均值 $avg μs · 峰值 ${longestNanos / 1000} μs" +
            " · $renderer · 时间轴重置 $timelineResets ($lastResetReason) · 过期丢弃 $staleDrops"
    }

    fun sampleDelayMs(speed: Float): Long =
        nextSampleMs(comments.getOrNull(cursor)?.time, playbackTime, speed)

    fun hasTimeline() = comments.isNotEmpty()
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
        var expiresAt: Long,
        val row: Int,
        val index: Int,
        var image: DanmakuBitmapQueue.Entry<TextBitmap>? = null,
        var cached: CachedText? = null
    )

    private data class TextBitmap(val bitmap: Bitmap, val left: Int, val top: Int)

    private fun cancelBitmaps() {
        rasterizer?.handler?.removeCallbacksAndMessages(null)
        inFlight = null
        // Submitted hardware frames may still hold bitmap references. Never recycle them here.
        bitmaps.clear()
    }

    private fun clearLive() {
        live.clear()
        cancelBitmaps()
    }

    private fun clearTextCaches() {
        for (item in live) {
            item.cached = null
            item.image = null
        }
        cancelBitmaps()
    }

    private fun prefetch() {
        if (!bitmapMode || !isAttachedToWindow || !overlayEnabled || paused || buffering ||
            resetPending || awaitingSeek() || bitmaps.full) return
        val comment = comments.getOrNull(cursor) ?: return
        // Moving items start offscreen. Wait until a lane is assigned instead of
        // rasterizing the backlog that the rate limiter will eventually discard.
        if (!shouldPrefetchBitmap(comment.mode, comment.time - playbackTime,
                live.size, densityMax[style.density])) return
        if (comment.text.isBlank() || comment.duplicateKey in recent) return
        bitmaps.request(cursor, comment.text, rgb(comment.color), false)
        pumpBitmaps()
    }

    private fun releaseRasterizer() {
        rasterizer?.thread?.quit()
        rasterizer = null
    }

    // Each worker owns its paints and scratch storage, even across detach/reattach.
    private class Rasterizer {
        val thread = HandlerThread("DanmakuBitmap").apply { start() }
        val handler = Handler(thread.looper)
        val fill = Paint(Paint.ANTI_ALIAS_FLAG).apply { isFakeBoldText = true }
        val outline = Paint(Paint.ANTI_ALIAS_FLAG).apply {
            isFakeBoldText = true
            style = Paint.Style.STROKE
            color = Color.BLACK
        }
        val bounds = Rect()
        val target = Canvas()
    }

    // One outstanding allocation per view. Only the UI thread owns the queue.
    private fun pumpBitmaps() {
        if (inFlight != null || !isAttachedToWindow) return
        val entry = bitmaps.next() ?: return
        val worker = rasterizer ?: Rasterizer().also { rasterizer = it }
        val budget = bitmaps.available
        val baseline = rowH()
        val size = textPaint.textSize
        val stroke = strokePaint.strokeWidth
        val strokeAlpha = strokePaint.alpha
        val opacity = if (entry.index == -1) 255 else (style.opacity * 255f).toInt().coerceIn(50, 255)
        inFlight = entry
        worker.handler.post {
            worker.fill.textSize = size
            worker.fill.color = entry.color
            worker.fill.alpha = opacity
            worker.outline.textSize = size
            worker.outline.strokeWidth = stroke
            worker.outline.alpha = strokeAlpha
            val width = entry.measuredWidth ?: worker.fill.measureText(entry.text)
            val result = worker.buildTextBitmap(entry.text, baseline, width, budget)
            mainHandler.post deliver@{
                if (inFlight !== entry) return@deliver
                inFlight = null
                bitmaps.complete(entry, result, width)
                if (result != null && entry.visible && !framePending && bitmaps[entry.index] === entry) invalidate()
                pumpBitmaps()
            }
        }
    }

    private fun Rasterizer.buildTextBitmap(
        text: String, baseline: Float, width: Float, budget: Int
    ): TextBitmap? {
        val textBounds = bounds
        val textPaint = fill
        val strokePaint = outline
        textPaint.getTextBounds(text, 0, text.length, textBounds)
        val pad = ceil(strokePaint.strokeWidth / 2f + 2f).toInt()
        val left = min(0, textBounds.left) - pad
        // Keep the ink and stroke padding, without uploading empty font line spacing.
        val top = floor(baseline + textBounds.top).toInt() - pad
        val right = ceil(max(width, textBounds.right.toFloat())).toInt() + pad
        val bottom = ceil(baseline + textBounds.bottom).toInt() + pad
        val w = right - left
        val h = bottom - top
        if (w !in 1..4096 || h !in 1..512) return null
        val bytes = w.toLong() * h * 4
        if (bytes > 1024L * 1024 || bytes > budget) return null
        return try {
            val bitmap = Bitmap.createBitmap(w, h, Bitmap.Config.ARGB_8888)
            bitmap.density = Bitmap.DENSITY_NONE
            target.setBitmap(bitmap)
            target.drawText(text, -left.toFloat(), baseline - top, strokePaint)
            target.drawText(text, -left.toFloat(), baseline - top, textPaint)
            TextBitmap(bitmap, left, top)
        } catch (_: OutOfMemoryError) {
            null
        } catch (_: IllegalArgumentException) {
            null
        } finally {
            target.setBitmap(null)
        }
    }

    // Android 10+ keeps the existing hardware display-list path.
    @android.annotation.TargetApi(29)
    private class CachedText {
        val node = android.graphics.RenderNode("Danmaku").apply { clipToBounds = false }
    }

    private fun drawComment(canvas: Canvas, item: Live, baseline: Float, opacity: Int) {
        if (android.os.Build.VERSION.SDK_INT >= 29 && !bitmapMode) {
            val node = (item.cached ?: CachedText().also { item.cached = it }).node
            if (!node.hasDisplayList()) {
                node.setPosition(0, 0, item.width.toInt() + 1, baseline.toInt() + 1)
                val recording = node.beginRecording()
                try {
                    textPaint.color = item.color or Color.BLACK
                    textPaint.alpha = opacity
                    recording.drawText(item.text, 0f, baseline, strokePaint)
                    recording.drawText(item.text, 0f, baseline, textPaint)
                } finally {
                    node.endRecording()
                }
            }
            node.translationX = item.x
            node.translationY = item.y
            canvas.drawRenderNode(node)
        } else {
            var image = item.image
            if (image == null) {
                image = bitmaps.request(item.index, item.text, item.color, true, item.width - 8f)
                item.image = image
                if (item.x >= width + 8f) return
            }
            val cached = image.value
            if (cached != null) {
                canvas.drawBitmap(cached.bitmap, item.x + cached.left, item.y + cached.top, bitmapPaint)
            } else {
                textPaint.color = item.color or Color.BLACK
                textPaint.alpha = opacity
                canvas.drawText(item.text, item.x, item.y + baseline, strokePaint)
                canvas.drawText(item.text, item.x, item.y + baseline, textPaint)
            }
        }
    }

    init {
        applyPaintStyle()
        setWillNotDraw(false)
        isClickable = false
        isFocusable = false
    }

    fun setComments(items: List<DanmakuComment>, alreadySorted: Boolean = false) {
        scheduleExpiry(Long.MAX_VALUE)
        renderCount = 0L
        renderNanos = 0L
        longestNanos = 0L
        timelineResets = 0L
        staleDrops = 0L
        lastResetReason = "-"
        if (items.isEmpty()) playbackClock.reset()
        cursor = 0
        lastMeasured = null
        nextExpiry = Long.MAX_VALUE
        recent.clear()
        comments = if (alreadySorted) items else items.sortedBy { it.time }
        resetPending = true
        clearLive()
        invalidate()
    }

    /** Not part of the timed comment list, so seeks never replay the announcement. */
    fun showOpeningNotice(message: String) {
        openingText = message
        bitmaps.remove(-1)
        openingX = Float.NaN
        openingWidth = 0f
        invalidate()
    }

    fun clearOpeningNotice() {
        openingText = null
        bitmaps.remove(-1)
        openingX = Float.NaN
        openingWidth = 0f
        invalidate()
    }

    fun awaitingSeek(): Boolean = playbackClock.awaitingSeek()

    fun notifySeek(targetSec: Double) {
        playbackClock.seek(targetSec, SystemClock.elapsedRealtime())
        clearLive()
        recent.clear()
        nextSpawnMs = 0L
        lastFrameNs = 0L
        stopAnimation()
        invalidate()
    }

    fun setPlayback(timeSec: Double, isPaused: Boolean, isBuffering: Boolean = false, speed: Float = 1f) {
        val changed = paused != isPaused || buffering != isBuffering
        val now = SystemClock.elapsedRealtime()
        val sample = playbackClock.sample(timeSec, now, !isPaused && !isBuffering, speed)
        if (sample.reason != null) {
            resetPending = true
            timelineResets++
            lastResetReason = sample.reason
            android.util.Log.d("MoonCastDanmaku", "timeline reset: ${sample.reason}, from=$playbackTime to=${sample.positionSec}")
        }
        if (isPaused != paused) {
            lastFrameNs = 0L
            if (isPaused) pausedAt = now
            else if (pausedAt != 0L) {
                val delta = now - pausedAt
                for (i in live.indices) if (!scroll(live[i].mode)) live[i].expiresAt += delta
                pausedAt = 0L
            }
        }
        playbackTime = sample.positionSec
        if (isPaused) scheduleExpiry(Long.MAX_VALUE)
        paused = isPaused
        buffering = isBuffering
        if (!overlayEnabled || (comments.isEmpty() && openingText == null)) return
        val due = !paused && !buffering && !awaitingSeek() &&
            cursor < comments.size && comments[cursor].time <= playbackTime
        if (isPaused) stopAnimation()
        prefetch()
        if (changed || resetPending || (!framePending && (due || (!paused && now >= nextExpiry)))) invalidate()
    }

    fun setOverlayEnabled(on: Boolean) {
        if (overlayEnabled == on) return
        resetPending = true
        overlayEnabled = on
        if (!on) {
            scheduleExpiry(Long.MAX_VALUE)
            clearLive()
            stopAnimation()
            clearOpeningNotice()
            releaseRasterizer()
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
        if (style.fontScale != next.fontScale) {
            lastMeasured = null
            openingWidth = 0f
        }
        if (style.opacity != next.opacity || style.fontScale != next.fontScale) clearTextCaches()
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
        clearLive()
        nextSpawnMs = 0L
        recent.clear()
        resetPending = false
    }

    private fun scroll(mode: Int): Boolean = mode != 4 && mode != 5

    override fun onDraw(canvas: Canvas) {
        super.onDraw(canvas)
        if (!overlayEnabled || (comments.isEmpty() && openingText == null) || width <= 0 || height <= 0) return
        val nowNs = System.nanoTime()
        bitmapMode = android.os.Build.VERSION.SDK_INT < 29 || !canvas.isHardwareAccelerated
        val oldCursor = cursor
        val dt = if (lastFrameNs == 0L) 0f else min(0.10f, (nowNs - lastFrameNs) / 1_000_000_000f)
        lastFrameNs = nowNs
        if (resetPending) resetAt(playbackTime)
        val nowMs = SystemClock.elapsedRealtime()
        val rowH = rowH()
        val notice = openingText
        if (notice != null && !paused) {
            if (openingWidth == 0f) openingWidth = textPaint.measureText(notice) + 8f
            if (openingX.isNaN()) openingX = width.toFloat()
            // A complete crossing takes roughly seven seconds, independent of resolution.
            openingX -= (width + openingWidth) / 7f * dt
            if (openingX + openingWidth < 0f) clearOpeningNotice()
        }
        if (!paused) {
            var index = live.lastIndex
            while (index >= 0) {
                val item = live[index]
                val expired = if (scroll(item.mode)) {
                    item.x -= item.baseSpeed * style.speed * dt
                    item.x + item.width < -8f
                } else nowMs >= item.expiresAt
                if (expired) {
                    bitmaps.remove(item.index)
                    live.removeAt(index)
                }
                index--
            }
            // Let the notice enter first; other lanes can then carry normal comments.
            if (!buffering && !awaitingSeek() && (openingText == null || (!openingX.isNaN() && openingX < width - 24f))) {
                spawn(nowMs)
            } else if (!buffering && !awaitingSeek()) {
                // Drop elapsed comments rather than releasing them in a burst later.
                while (cursor < comments.size && comments[cursor].time <= playbackTime) cursor++
            }
        }
        nextExpiry = Long.MAX_VALUE
        var moving = openingText != null
        val opacity = (style.opacity * 255f).toInt().coerceIn(50, 255)
        for (index in live.indices) {
            val it = live[index]
            if (scroll(it.mode)) moving = true else nextExpiry = min(nextExpiry, it.expiresAt)
            drawComment(canvas, it, rowH, opacity)
        }
        openingText?.let { message ->
            if (!openingX.isNaN()) {
                val color = Color.rgb(255, 221, 112)
                val cached = if (bitmapMode) bitmaps.request(-1, message, color, true).value else null
                if (cached != null) {
                    canvas.drawBitmap(cached.bitmap, openingX + cached.left, 8f + cached.top, bitmapPaint)
                } else {
                    textPaint.color = color
                    textPaint.alpha = 255
                    canvas.drawText(message, openingX, 8f + rowH, strokePaint)
                    canvas.drawText(message, openingX, 8f + rowH, textPaint)
                }
            }
        }
        if (bitmapMode) {
            if (oldCursor != cursor) bitmaps.discardSkipped(cursor)
            if (bitmaps.hasPending) pumpBitmaps()
            if (oldCursor != cursor || renderCount == 0L) prefetch()
        }
        scheduleExpiry(if (paused || moving) Long.MAX_VALUE else nextExpiry)
        if (!paused && moving) {
            if (sampleStart == 0L) {
                sampleStart = nowNs
                sampleFrames = 0
            } else {
                sampleFrames++
                val elapsed = nowNs - sampleStart
                if (elapsed >= 1_000_000_000L) {
                    measuredFps = ((sampleFrames * 1_000_000_000L + elapsed / 2) / elapsed).toInt()
                    sampleStart = nowNs
                    sampleFrames = 0
                }
            }
            if (!framePending) {
                framePending = true
                android.view.Choreographer.getInstance().postFrameCallback(animation)
            }
        } else stopAnimation()
        val cost = System.nanoTime() - nowNs
        renderCount++
        renderNanos += cost
        longestNanos = max(longestNanos, cost)
    }

    private fun spawn(nowMs: Long) {
        if (cursor >= comments.size || comments[cursor].time > playbackTime) return
        val cap = densityMax[style.density]
        if (nowMs < nextSpawnMs || live.size >= cap) return
        val rowH = rowH()
        val rows = max(0, ((height * style.area - 8f) / rowH).toInt())
        val allRows = max(0, ((height - 16f) / rowH).toInt())
        val rate = densityRate[style.density]
        // Smooth pacing: both the per-second rate and the live cap constrain the interval.
        // The cursor is also a bounded-time pending queue; never replay a large backlog.
        val intervalMs = if (rate == Int.MAX_VALUE) 50L else
            max((1000.0 / rate).toLong(), (7500.0 / cap).toLong())
        val oldest = playbackTime - pendingWindowSec(style.density)
        val previousCursor = cursor
        // Binary search keeps a large clock gap from causing a long main-thread scan.
        var lo = cursor
        var hi = if (comments[cursor].time < oldest) comments.size else cursor
        while (lo < hi) {
            val mid = (lo + hi) ushr 1
            if (comments[mid].time < oldest) lo = mid + 1 else hi = mid
        }
        cursor = lo
        staleDrops += (cursor - previousCursor).toLong()
        recent.entries.removeAll { it.value < playbackTime - 3.0 }
        var attempts = 0
        while (cursor < comments.size && comments[cursor].time <= playbackTime && attempts++ < 64) {
            val c = comments[cursor]
            if (c.text.isBlank()) { cursor++; continue }
            val key = c.duplicateKey
            if (recent.containsKey(key)) { cursor++; continue }
            // Constant screen-relative speed prevents a synchronized wave of long-lived tracks on 4K.
            val speed = max(60f, width / 7f)
            val count = if (scroll(c.mode)) rows else min(4, allRows)
            var scrollRow = -1
            var y: Float? = null
            if (scroll(c.mode)) {
                val row = pickScrollRow(count, rowH, speed)
                if (row != null) {
                    scrollRow = row
                    y = 8f + row * rowH
                }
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
            if (lastMeasured != c.text) {
                lastMeasured = c.text
                measuredWidth = (bitmaps[cursor]?.width ?: textPaint.measureText(c.text)) + 8f
            }
            val textW = measuredWidth
            cursor++
            live.add(Live(c.text, rgb(c.color), c.mode,
                if (scroll(c.mode)) width + 8f else (width - textW) / 2f,
                targetY, textW, speed, nowMs + 4200L, scrollRow, cursor - 1))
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

    private fun pickScrollRow(rowCount: Int, rowH: Float, speed: Float): Int? {
        lanes.reset(rowCount)
        if (openingText != null) lanes.block(0)
        for (i in live.indices) {
            val item = live[i]
            if (item.row >= 0) {
                val edge = item.x + item.width
                val closing = max(0f, speed - item.baseSpeed) * max(0f, edge + 20f) / item.baseSpeed
                lanes.record(item.row, width + 8f - edge - closing)
                continue
            }
            val row = kotlin.math.floor((item.y - 8f) / rowH).toInt()
            // Bottom-aligned fixed comments may intersect two scrolling lanes.
            for (r in row - 1..row + 1) {
                if (r !in 0 until rowCount || abs(item.y - (8f + r * rowH)) >= rowH) continue
                lanes.block(r)
            }
        }
        return lanes.pick().takeIf { it >= 0 }
    }

    private fun rgb(color: Int): Int {
        val c = color and 0xffffff
        return Color.rgb((c shr 16) and 0xff, (c shr 8) and 0xff, c and 0xff)
    }
}
