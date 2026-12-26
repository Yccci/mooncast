package com.mooncast.app.tv.widget

import android.content.Context
import android.util.AttributeSet
import android.widget.FrameLayout

/** 用扣除焦点留白后的实际宽度计算高度，三种网格始终共用 2:3 封面。 */
class TvPosterSurface(context: Context, attrs: AttributeSet?) : FrameLayout(context, attrs) {
    init {
        clipToOutline = true
    }

    override fun onMeasure(widthMeasureSpec: Int, heightMeasureSpec: Int) {
        val width = MeasureSpec.getSize(widthMeasureSpec)
        if (width == 0 || MeasureSpec.getMode(widthMeasureSpec) == MeasureSpec.UNSPECIFIED) {
            super.onMeasure(widthMeasureSpec, heightMeasureSpec)
            return
        }
        val height = resolveSize((width * 3 + 1) / 2, heightMeasureSpec)
        super.onMeasure(widthMeasureSpec, MeasureSpec.makeMeasureSpec(height, MeasureSpec.EXACTLY))
    }
}
