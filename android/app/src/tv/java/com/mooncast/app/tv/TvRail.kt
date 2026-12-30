package com.mooncast.app.tv

import android.app.Activity
import android.content.Intent
import android.view.KeyEvent
import android.view.View
import com.mooncast.app.R

/**
 * 顶部导航栏（历史 / 发现 / 影库 / 搜索 / 设置）。
 *
 * 主界面自己管理 Fragment 切换，所以 main 里只复用布局；
 * 搜索页 / 设置页是独立 Activity，用 [bind] 挂上高亮和跨页跳转。
 */
object TvRail {
    // 统一搜索键盘和设置菜单的列宽，给右侧列表至少留出 56%。
    fun sidePanelWidth(width: Int, height: Int, designWidth: Int): Int =
        (height / 1.36f).toInt().coerceAtLeast((designWidth * 0.8f).toInt())
            .coerceAtMost((width * 0.44f).toInt())

    const val TAB_HOME = 0
    const val TAB_LIBRARY = 1
    const val TAB_HISTORY = 2
    const val TAB_SEARCH = 3
    const val TAB_SETTINGS = 4

    // Stable tab IDs are intentionally independent from the visual order.
    private val displayOrder = listOf(TAB_HISTORY, TAB_HOME, TAB_LIBRARY, TAB_SEARCH, TAB_SETTINGS)

    fun adjacentTab(tab: Int, direction: Int): Int {
        val index = displayOrder.indexOf(tab).coerceAtLeast(0)
        return displayOrder[(index + direction + displayOrder.size) % displayOrder.size]
    }

    /** 高亮当前页；导航焦点移动时直接切页，确认或下键进入当前内容。 */
    fun bind(activity: Activity, activeIndex: Int, onEnterContent: (() -> Unit)? = null) {
        val items = listOf(
            R.id.rail_home,
            R.id.rail_library,
            R.id.rail_history,
            R.id.rail_search,
            R.id.rail_settings
        ).map { activity.findViewById<View>(it) }

        var switching = false
        fun switchTo(index: Int) {
            if (switching || index == activeIndex || activity.isFinishing || activity.isDestroyed) return
            switching = true
            open(activity, index)
        }
        items.forEachIndexed { index, item ->
            item.isSelected = index == activeIndex
            item.setOnFocusChangeListener { view, focused ->
                if (focused && index != activeIndex) {
                    // Wait for focus dispatch to finish; ignore obsolete or background focus.
                    view.post {
                        if (view.hasFocus() && activity.hasWindowFocus()) switchTo(index)
                    }
                }
            }
            item.setOnClickListener { if (index == activeIndex) onEnterContent?.invoke() else switchTo(index) }
            item.setOnKeyListener { _, keyCode, event ->
                if (event.action != KeyEvent.ACTION_DOWN) return@setOnKeyListener false
                when (keyCode) {
                    KeyEvent.KEYCODE_DPAD_LEFT -> {
                        items[adjacentTab(index, -1)].requestFocus()
                        true
                    }
                    KeyEvent.KEYCODE_DPAD_RIGHT -> {
                        items[adjacentTab(index, 1)].requestFocus()
                        true
                    }
                    KeyEvent.KEYCODE_DPAD_CENTER, KeyEvent.KEYCODE_ENTER -> {
                        if (event.repeatCount == 0) item.performClick()
                        true
                    }
                    KeyEvent.KEYCODE_DPAD_DOWN -> {
                        if (index == activeIndex && onEnterContent == null) false else {
                            if (event.repeatCount == 0) item.performClick()
                            true
                        }
                    }
                    else -> false
                }
            }
        }
    }

    fun focusCurrent(activity: Activity, id: Int): Boolean {
        val target = activity.findViewById<View>(id) ?: return false
        if (!target.isShown || target.hasFocus()) return false
        return target.requestFocus()
    }

    /** 跳到目标页；目标就是当前页时什么都不做。 */
    fun open(activity: Activity, index: Int) {
        when (index) {
            TAB_SEARCH -> if (activity !is TvSearchActivity) {
                TvSearchActivity.start(activity)
                activity.finish()
            }
            TAB_SETTINGS -> if (activity !is TvSettingsActivity) {
                TvSettingsActivity.start(activity, focusRail = true)
                activity.finish()
            }
            else -> {
                activity.startActivity(
                    Intent(activity, TvMainActivity::class.java)
                        .putExtra(TvMainActivity.EXTRA_TAB, index)
                        .addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_SINGLE_TOP)
                )
                activity.finish()
            }
        }
    }
}
