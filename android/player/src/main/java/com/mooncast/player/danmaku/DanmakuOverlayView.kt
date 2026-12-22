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
    private val live = ArrayList<Live>()
    private var lastFrameNs = 0L

    private data class Live(
        val text: String,
        val color: Int,
        val mode: Int,
        var x: Float,
        var y: Float,
        val width: Float,
        val speed: Float,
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

    override fun onDraw(canvas: Canvas) {
        super.onDraw(canvas)
        if (!overlayEnabled || width <= 0 || height <= 0) return
        val nowNs = System.nanoTime()
        val dt = if (lastFrameNs == 0L) 0.016f else min(0.05f, (nowNs - lastFrameNs) / 1_000_000_000f)
        lastFrameNs = nowNs
        spawn()
        val nowMs = System.currentTimeMillis()
        val rowH = 42f
        if (!paused) {
            val iter = live.iterator()
            while (iter.hasNext()) {
                val it = iter.next()
                if (it.mode == 1 || it.mode == 2 || it.mode == 3 || it.mode == 6) {
                    it.x -= it.speed * dt
                    if (it.x + it.width < -8f) iter.remove()
                } else if (nowMs > it.expireAtMs) {
                    iter.remove()
                }
            }
        }
        for (it in live) {
            textPaint.color = it.color or Color.BLACK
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
        val rows = max(3, (height * 0.7f / 42f).toInt())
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
                y = 8f + row * 42f,
                width = textW,
                speed = 180f + min(240f, textW * 0.15f),
                expireAtMs = System.currentTimeMillis() + 4200L
            )
            if (mode == 4) {
                item.y = height - 24f - ((row % min(4, rows)) + 1) * 42f
                item.x = (width - textW) / 2f
            } else if (mode == 5) {
                item.y = 8f + (row % min(4, rows)) * 42f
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
