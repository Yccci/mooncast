package com.mooncast.app.tv.widget

import kotlin.math.abs

/** 弹簧只记录相对目标的偏移，滚动位移由网格中卡片的实时坐标提供。 */
internal class TvWallTravel {
    private val x = TvSpring(0f, 36f, 0.35f)
    private val y = TvSpring(0f, 36f, 0.35f)
    val offsetX get() = x.value - x.target
    val offsetY get() = y.value - y.target

    fun move(dx: Float, dy: Float, width: Int, height: Int): Boolean {
        // 首尾循环、整页跳转直接落位，避免光框横穿无关影片。
        if (width <= 0 || height <= 0 || abs(dx) > width * 1.8f || abs(dy) > height * 1.8f ||
            abs(offsetX - dx) > width * 2.4f || abs(offsetY - dy) > height * 2.4f) {
            reset()
            return false
        }
        x.target(x.target + dx)
        y.target(y.target + dy)
        return true
    }

    fun step(seconds: Float): Boolean {
        val horizontal = x.step(seconds)
        val vertical = y.step(seconds)
        if (!horizontal && !vertical) reset()
        return horizontal || vertical
    }

    fun reset() {
        x.snap(0f)
        y.snap(0f)
    }
}
