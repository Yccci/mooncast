package com.mooncast.player.danmaku

import android.content.Context
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.Paint
import android.util.AttributeSet
import android.view.View
import kotlin.math.max
import kotlin.math.min
import kotlin.random.Random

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
    val opacity: Float = 0.9f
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

    private data class Live(
        val text: String,
        val color: Int,
        val mode: Int,
        var x: Float,
        var y: Float,
        val width: Float,
        val baseSpeed: Float,
        val expireAtMs: Long
    )

    init {
        setWillNotDraw(false)
        isClickable = false
        isFocusable = false
    }

    fun setComments(items: List<DanmakuComment>) {
        comments = items.sortedBy { it.time }
        cursor = 0
        live.clear()
        lastTime = playbackTime
        invalidate()
    }

    fun setPlayback(timeSec: Double, isPaused: Boolean) {
        playbackTime = timeSec
        paused = isPaused
        invalidate()
    }

    fun setOverlayEnabled(on: Boolean) {
        overlayEnabled = on
        if (!on) live.clear()
        invalidate()
    }

    fun setStyle(fontScale: Float, area: Float, speed: Float, opacity: Float) {
        style = DanmakuStyle(
            fontScale = fontScale.coerceIn(0.6f, 2f),
            area = area.coerceIn(0.25f, 1f),
            speed = speed.coerceIn(0.5f, 2f),
            opacity = opacity.coerceIn(0.2f, 1f)
        )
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

    override fun onDraw(canvas: Canvas) {
        super.onDraw(canvas)
        if (!overlayEnabled || width <= 0 || height <= 0) return
        val nowNs = System.nanoTime()
        val dt = if (lastFrameNs == 0L) 0.016f else min(0.05f, (nowNs - lastFrameNs) / 1_000_000_000f)
        lastFrameNs = nowNs
        spawn()
        val nowMs = System.currentTimeMillis()
        val rowH = rowH()
        val band = max(rowH * 2f, height * style.area)
        if (!paused) {
            val iter = live.iterator()
            while (iter.hasNext()) {
                val it = iter.next()
                if (it.mode == 1 || it.mode == 2 || it.mode == 3 || it.mode == 6) {
                    it.x -= it.baseSpeed * style.speed * dt
                    if (it.x + it.width < -8f) iter.remove()
                } else if (nowMs > it.expireAtMs) {
                    iter.remove()
                }
            }
        }
        applyPaintStyle()
        for (it in live) {
            if ((it.mode == 1 || it.mode == 2 || it.mode == 3 || it.mode == 6) && it.y > band - 4f) {
                continue
            }
            textPaint.color = it.color or Color.BLACK
            textPaint.alpha = (style.opacity * 255f).toInt().coerceIn(50, 255)
            strokePaint.textSize = textPaint.textSize
            canvas.drawText(it.text, it.x, it.y + rowH, strokePaint)
            canvas.drawText(it.text, it.x, it.y + rowH, textPaint)
        }
        if (!paused || live.isNotEmpty()) {
            postInvalidateOnAnimation()
        }
        lastTime = playbackTime
    }

    private fun spawn() {
        if (comments.isEmpty()) return
        if (playbackTime + 0.08 < lastTime) {
            cursor = 0
            live.clear()
        }
        val rowH = rowH()
        val band = max(rowH * 3f, height * style.area)
        val rows = max(3, (band / rowH).toInt())
        while (cursor < comments.size && comments[cursor].time <= playbackTime) {
            val c = comments[cursor++]
            if (c.time < lastTime - 0.2) continue
            val textW = textPaint.measureText(c.text)
            val row = Random.nextInt(rows)
            val mode = c.mode
            val item = Live(
                text = c.text,
                color = rgb(c.color),
                mode = mode,
                x = width.toFloat() + 8f,
                y = 8f + row * rowH,
                width = textW,
                baseSpeed = 180f + min(240f, textW * 0.15f),
                expireAtMs = System.currentTimeMillis() + 4200L
            )
            if (mode == 4) {
                item.y = height - 24f - ((row % min(4, rows)) + 1) * rowH
                item.x = (width - textW) / 2f
            } else if (mode == 5) {
                item.y = 8f + (row % min(4, rows)) * rowH
                item.x = (width - textW) / 2f
            }
            live.add(item)
        }
    }

    private fun rgb(color: Int): Int {
        val c = color and 0xffffff
        return Color.rgb((c shr 16) and 0xff, (c shr 8) and 0xff, c and 0xff)
    }
}
