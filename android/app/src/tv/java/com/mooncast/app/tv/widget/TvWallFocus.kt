package com.mooncast.app.tv.widget

import android.animation.ValueAnimator
import android.graphics.Canvas
import android.graphics.LinearGradient
import android.graphics.Matrix
import android.graphics.Paint
import android.graphics.Shader
import android.os.Build
import android.view.View
import android.view.ViewTreeObserver
import androidx.recyclerview.widget.RecyclerView
import com.mooncast.app.R

/** 网格只绘制一个移动光框，按键和真实焦点始终交给 Leanback。 */
internal class TvWallFocus(private val grid: RecyclerView) : RecyclerView.ItemDecoration(),
    View.OnAttachStateChangeListener, RecyclerView.OnChildAttachStateChangeListener, TvMotionLoop.Step {

    private val density = grid.resources.displayMetrics.density
    private val rim = TvFocusRim().apply {
        posterGlow = true
        strokeWidth = 2f * density
        radius = grid.resources.getDimension(R.dimen.tv_card_radius) + density
    }
    private val travel = TvWallTravel()
    private val shine = Paint(Paint.ANTI_ALIAS_FLAG)
    private val matrix = Matrix()
    private val gradient = LinearGradient(
        -0.26f, 0f, 0.26f, 0f, intArrayOf(0x00FFFFFF, 0x30FFFFFF, 0x00FFFFFF),
        null, Shader.TileMode.CLAMP
    )
    private var current: TvFocusCard? = null
    private var elapsed = 0f
    private var direction = 1f
    private var entering = false
    private val focusListener = ViewTreeObserver.OnGlobalFocusChangeListener { old, next ->
        if (old?.parent === grid || next?.parent === grid || current != null) {
            if (next !== grid && next?.parent !== grid) clearMotion()
            grid.invalidate()
        }
    }

    init {
        shine.shader = gradient
        grid.addItemDecoration(this)
        grid.addOnChildAttachStateChangeListener(this)
        grid.addOnAttachStateChangeListener(this)
        if (grid.isAttachedToWindow) onViewAttachedToWindow(grid)
    }

    override fun onViewAttachedToWindow(v: View) {
        grid.viewTreeObserver.addOnGlobalFocusChangeListener(focusListener)
    }

    override fun onViewDetachedFromWindow(v: View) {
        if (grid.viewTreeObserver.isAlive) grid.viewTreeObserver.removeOnGlobalFocusChangeListener(focusListener)
        clearMotion()
    }

    override fun onChildViewAttachedToWindow(view: View) {
        (view as? TvFocusCard)?.showFocusFrame = false
    }

    override fun onChildViewDetachedFromWindow(view: View) {
        if (current === view) clearMotion()
        (view as? TvFocusCard)?.showFocusFrame = true
    }

    private fun clearMotion() {
        TvMotionLoop.remove(this)
        current?.getChildAt(0)?.let {
            it.rotationX = 0f
            it.rotationY = 0f
        }
        current = null
        travel.reset()
    }

    private fun follow(card: TvFocusCard) {
        val old = current
        old?.getChildAt(0)?.let {
            it.rotationX = 0f
            it.rotationY = 0f
        }
        current = card
        val animate = Build.VERSION.SDK_INT < 26 || ValueAnimator.areAnimatorsEnabled()
        val dx = if (old != null) card.x - old.x else 0f
        val dy = if (old != null) card.y - old.y else 0f
        entering = !animate || old == null || old.parent !== grid ||
            !travel.move(dx, dy, card.width, card.height)
        if (entering) travel.reset()
        direction = if (dx < 0f || (dx == 0f && dy < 0f)) -1f else 1f
        elapsed = if (animate) 0f else DURATION
        if (animate) TvMotionLoop.add(this) else TvMotionLoop.remove(this)
    }

    override fun advance(seconds: Float): Boolean {
        val card = current ?: return false
        if (!grid.isAttachedToWindow || card.parent !== grid || !grid.hasFocus()) {
            clearMotion()
            grid.invalidate()
            return false
        }
        // 焦点变更可能先于下一次绘制。保留上一帧位置和速度，交给 follow 接续。
        if (!card.isFocused) {
            grid.invalidate()
            return false
        }
        elapsed = (elapsed + seconds).coerceAtMost(DURATION)
        val moving = travel.step(seconds)
        // 只倾斜画面，卡片本身的焦点搜索矩形和网格布局保持不变。
        card.getChildAt(0)?.let {
            it.rotationY = -2.4f * (travel.offsetX / card.width.coerceAtLeast(1)).coerceIn(-1f, 1f)
            it.rotationX = 1.8f * (travel.offsetY / card.height.coerceAtLeast(1)).coerceIn(-1f, 1f)
        }
        grid.invalidate()
        return moving || elapsed < DURATION
    }

    override fun onDrawOver(canvas: Canvas, parent: RecyclerView, state: RecyclerView.State) {
        val card = parent.focusedChild as? TvFocusCard
        if (card == null || !card.isFocused || card.width == 0 || card.height == 0) {
            if (current != null) clearMotion()
            return
        }
        if (card !== current) follow(card)
        val save = canvas.save()
        canvas.clipRect(0, 0, parent.width, parent.height)
        canvas.translate(card.x, card.y)
        // 连按时反复经过的卡片不闪光，停稳后才扫过一次。
        if (elapsed > 0.11f && elapsed < DURATION) {
            val t = (elapsed - 0.11f) / (DURATION - 0.11f)
            val w = card.width.toFloat()
            val h = card.height.toFloat()
            matrix.setScale(w, w)
            matrix.postRotate(16f * direction)
            matrix.postTranslate(w * (0.5f + direction * (t - 0.5f) * 2.2f), h / 2f)
            gradient.setLocalMatrix(matrix)
            val pad = card.paddingLeft.toFloat()
            canvas.drawRoundRect(pad, pad, w - pad, h - pad, rim.radius, rim.radius, shine)
        }
        canvas.translate(travel.offsetX, travel.offsetY)
        rim.progress = if (entering) (elapsed / 0.10f).coerceAtMost(1f) else 1f
        rim.setBounds(0, 0, card.width, card.height)
        rim.draw(canvas)
        canvas.restoreToCount(save)
    }

    private companion object {
        const val DURATION = 0.36f
    }
}
