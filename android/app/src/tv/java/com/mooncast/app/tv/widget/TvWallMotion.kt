package com.mooncast.app.tv.widget

import android.view.View
import android.widget.TextView
import com.mooncast.app.R

/** 每个 ViewHolder 只绑定一次。标题和详情只做属性动画，焦点变化不改网格尺寸。 */
internal fun TvFocusCard.bindWallMotion(title: TextView) {
    val shade = findViewById<View>(R.id.wall_shade) ?: return
    val details = findViewById<View>(R.id.wall_details) ?: return
    val density = resources.displayMetrics.density
    val gap = 4f * density
    contentInsetDp = 4f
    focusScaleX = 1.034f
    focusScaleY = 1.034f
    rimRadiusDp = resources.getDimension(R.dimen.tv_card_radius) / density + 1f
    enablePosterGlow()
    var progress = 0f
    fun applyMotion(p: Float) {
        progress = p
        val idle = 1f - p
        shade.alpha = 0.14f * idle
        title.translationY = if (details.visibility == View.GONE) 0f else (details.height + gap) * idle
        details.alpha = p
        details.translationY = gap * idle
    }
    details.addOnLayoutChangeListener { _, _, top, _, bottom, _, oldTop, _, oldBottom ->
        if (bottom - top != oldBottom - oldTop) applyMotion(progress)
    }
    onFocusProgress = { applyMotion(it) }
}
