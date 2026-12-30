package com.mooncast.app.tv

import android.view.View
import android.view.ViewGroup
import android.view.ViewStub
import android.widget.FrameLayout
import android.widget.TextView
import androidx.appcompat.app.AlertDialog
import androidx.core.view.doOnPreDraw
import androidx.core.widget.doAfterTextChanged
import androidx.leanback.widget.OnChildViewHolderSelectedListener
import androidx.leanback.widget.VerticalGridView
import androidx.recyclerview.widget.RecyclerView
import com.mooncast.app.R

/** Fixed backdrop, independent of the Leanback grid's scroll position. */
internal class TvDiscoveryHero(
    stub: ViewStub,
    private val content: ViewGroup,
    private val results: VerticalGridView,
    private val columns: Int
) {
    private val layer = stub.inflate()
    private val panel = layer.findViewById<View>(R.id.search_discovery_panel)
    private val shade = layer.findViewById<View>(R.id.discovery_shade)
    private val intro = layer.findViewById<TextView>(R.id.search_discovery_intro)
    private val more = layer.findViewById<TextView>(R.id.discovery_all)
    private val copy = layer.findViewById<View>(R.id.discovery_copy)
    var collapsed = false
        private set
    private var offset = 0f

    fun focusOverview() = !collapsed && more.isShown && more.requestFocus()
    fun overviewFocused() = more.hasFocus()

    init {
        more.setOnClickListener {
            AlertDialog.Builder(layer.context)
                .setTitle(layer.findViewById<TextView>(R.id.search_discovery_title).text)
                .setMessage(intro.text)
                .setPositiveButton("关闭", null)
                .show()
        }
        // Recheck after both phases of the metadata request, even if the
        // replacement synopsis has exactly the same measured height.
        fun alignOverviewButton() {
            val layout = intro.layout ?: return
            // A paragraph break can truncate the preview without an ellipsis.
            val last = minOf(layout.lineCount, intro.maxLines) - 1
            if (last >= 0 && (layout.getEllipsisCount(last) > 0 || layout.getLineEnd(last) < intro.text.length)) {
                more.translationX = layout.getLineRight(last) - intro.width
                more.translationY = (intro.top + intro.totalPaddingTop +
                    layout.getLineBaseline(last) - more.baseline).toFloat()
                more.visibility = View.VISIBLE
            } else {
                more.visibility = View.INVISIBLE
            }
        }
        intro.doAfterTextChanged { intro.doOnPreDraw { alignOverviewButton() } }
        panel.addOnLayoutChangeListener { _, _, _, _, _, _, _, _, _ -> alignOverviewButton() }
        // Measure the grid once at full height. Translating its parent avoids a
        // Leanback relayout and focus jump on every frame of the transition.
        content.addOnLayoutChangeListener { _, l, t, r, b, _, _, _, _ ->
            val height = b - t
            val width = r - l
            val params = panel.layoutParams as FrameLayout.LayoutParams
            params.leftMargin = l
            val scale = (height / (510f * panel.resources.displayMetrics.density)).coerceIn(0.65f, 1.5f)
            panel.pivotX = 0f
            panel.pivotY = 0f
            panel.scaleX = scale
            panel.scaleY = scale
            val density = panel.resources.displayMetrics.density
            val topSpace = (height * 0.065f).toInt()
            params.topMargin = t + topSpace
            offset = height * 0.46f + topSpace
            params.width = (width / scale).toInt()
            params.height = ((offset - topSpace) / scale - 14 * density).toInt()
            panel.layoutParams = params
            val copyWidth = (params.width * 0.50f).toInt()
            copy.layoutParams = copy.layoutParams.apply { this.width = copyWidth }
            val button = more.layoutParams as FrameLayout.LayoutParams
            button.leftMargin = copyWidth + (5 * density).toInt()
            button.gravity = android.view.Gravity.TOP
            more.layoutParams = button
            content.translationY = if (collapsed) 0f else offset
        }
        results.addOnChildViewHolderSelectedListener(object : OnChildViewHolderSelectedListener() {
            override fun onChildViewHolderSelected(
                parent: RecyclerView, child: RecyclerView.ViewHolder?, position: Int, subposition: Int
            ) {
                if (position >= 0 && !results.isInTouchMode) setCollapsed(position >= columns)
            }
        })
        results.addOnScrollListener(object : RecyclerView.OnScrollListener() {
            override fun onScrolled(recyclerView: RecyclerView, dx: Int, dy: Int) {
                if (!results.isInTouchMode || dy == 0) return
                if (dy > 0) setCollapsed(true)
                else if (!results.canScrollVertically(-1) ||
                    (results.findViewHolderForAdapterPosition(0)?.itemView?.top ?: -1) >= results.paddingTop
                ) setCollapsed(false)
            }
        })
    }

    fun setCollapsed(hide: Boolean) {
        if (collapsed == hide) return
        collapsed = hide
        more.isFocusable = !hide
        panel.importantForAccessibility = if (hide) View.IMPORTANT_FOR_ACCESSIBILITY_NO_HIDE_DESCENDANTS
            else View.IMPORTANT_FOR_ACCESSIBILITY_AUTO
        panel.animate().alpha(if (hide) 0f else 1f)
            .translationY(if (hide) -offset * 0.24f else 0f).setDuration(200).start()
        shade.animate().alpha(if (hide) 1f else 0f).setDuration(230).start()
        content.animate().translationY(if (hide) 0f else offset).setDuration(240).start()
    }
}
