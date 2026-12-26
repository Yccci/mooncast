package com.mooncast.app.tv.widget

import android.animation.ValueAnimator
import android.app.ActivityManager
import android.content.Context
import android.graphics.Bitmap
import android.graphics.BitmapShader
import android.graphics.Canvas
import android.graphics.LinearGradient
import android.graphics.Matrix
import android.graphics.Paint
import android.graphics.Shader
import android.graphics.drawable.BitmapDrawable
import android.util.AttributeSet
import android.view.View
import android.view.ViewTreeObserver
import android.widget.ImageView
import com.mooncast.app.R

/** 使用已经解码的封面局部给页面上沿着色。低内存设备、快速滚动时跳过。 */
class TvWallBackdrop(context: Context, attrs: AttributeSet?) : View(context, attrs) {
    private val enabledOnDevice = context.getSystemService(ActivityManager::class.java)?.isLowRamDevice == false
    private val wash = Paint(Paint.FILTER_BITMAP_FLAG)
    private val veil = Paint()
    private val transform = Matrix()
    private var poster: Bitmap? = null
    private var transition: ValueAnimator? = null
    private var retries = 0
    private val focusListener = ViewTreeObserver.OnGlobalFocusChangeListener { _, _ -> schedule() }
    private val resolve = object : Runnable {
        override fun run() {
            val card = rootView.findFocus() as? TvFocusCard
            if (card == null || !card.isShown || card.findViewById<View>(R.id.wall_shade) == null) {
                fadeTo(null)
                return
            }
            val image = card.findViewById<ImageView>(R.id.poster_image)
                ?: card.findViewById<ImageView>(R.id.continue_image)
            val bitmap = (image?.drawable as? BitmapDrawable)?.bitmap
            if (bitmap == null && retries++ < 6) {
                postDelayed(this, 160L)
                return
            }
            fadeTo(bitmap?.takeUnless { it.isRecycled })
        }
    }

    private fun schedule() {
        removeCallbacks(resolve)
        retries = 0
        if (enabledOnDevice && isShown && windowVisibility == VISIBLE) postDelayed(resolve, 240L)
    }

    private fun fadeTo(next: Bitmap?) {
        if (next === poster && transition == null) return
        transition?.cancel()
        val initialAlpha = wash.alpha
        var switched = false
        val animation = ValueAnimator.ofFloat(0f, 1f).apply {
            duration = 360L
            addUpdateListener {
                val t = it.animatedValue as Float
                if (!switched && t >= 0.4f) {
                    switched = true
                    poster = next
                    updateShader()
                }
                wash.alpha = if (t < 0.4f) (initialAlpha * (1f - t / 0.4f)).toInt()
                    else (54f * (t - 0.4f) / 0.6f).toInt()
                if (t >= 1f) transition = null
                invalidate()
            }
        }
        transition = animation
        animation.start()
    }

    private fun updateShader() {
        val image = poster
        if (image == null || image.isRecycled || width == 0) {
            wash.shader = null
            return
        }
        val scale = maxOf(width * 3f / image.width, height * 3f / image.height)
        transform.setScale(scale, scale)
        transform.postTranslate((width - image.width * scale) / 2f, (height - image.height * scale) / 2f)
        wash.shader = BitmapShader(image, Shader.TileMode.CLAMP, Shader.TileMode.CLAMP).apply {
            setLocalMatrix(transform)
        }
    }

    override fun onSizeChanged(w: Int, h: Int, oldw: Int, oldh: Int) {
        super.onSizeChanged(w, h, oldw, oldh)
        val base = context.getColor(R.color.tv_cinema_deep)
        veil.shader = LinearGradient(0f, 0f, 0f, h.coerceAtLeast(1).toFloat(),
            base and 0x00FFFFFF, base, Shader.TileMode.CLAMP)
        updateShader()
    }

    override fun onDraw(canvas: Canvas) {
        if (poster?.isRecycled != false || wash.shader == null) return
        canvas.drawRect(0f, 0f, width.toFloat(), height.toFloat(), wash)
        canvas.drawRect(0f, 0f, width.toFloat(), height.toFloat(), veil)
    }

    override fun onAttachedToWindow() {
        super.onAttachedToWindow()
        if (enabledOnDevice) {
            viewTreeObserver.addOnGlobalFocusChangeListener(focusListener)
            schedule()
        }
    }

    private fun resetBackdrop() {
        removeCallbacks(resolve)
        transition?.cancel()
        transition = null
        poster = null
        wash.shader = null
        invalidate()
    }

    override fun onWindowVisibilityChanged(visibility: Int) {
        super.onWindowVisibilityChanged(visibility)
        if (visibility == VISIBLE) schedule() else resetBackdrop()
    }

    override fun onDetachedFromWindow() {
        if (enabledOnDevice && viewTreeObserver.isAlive) {
            viewTreeObserver.removeOnGlobalFocusChangeListener(focusListener)
        }
        resetBackdrop()
        super.onDetachedFromWindow()
    }
}
