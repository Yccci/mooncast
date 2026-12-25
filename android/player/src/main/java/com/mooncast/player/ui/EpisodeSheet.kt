package com.mooncast.player.ui

import android.app.Activity
import android.app.Dialog
import android.graphics.Color
import android.graphics.drawable.ColorDrawable
import android.graphics.drawable.GradientDrawable
import android.view.Gravity
import android.view.Window
import android.widget.LinearLayout
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.TextView
import android.widget.Toast
import androidx.recyclerview.widget.GridLayoutManager
import androidx.recyclerview.widget.RecyclerView
import com.mooncast.player.R

data class EpisodeItem(
    val id: String,
    val title: String,
    val selected: Boolean = false
)

object EpisodeSheet {

    fun show(
        activity: Activity,
        episodes: List<EpisodeItem>,
        spanCount: Int = 5,
        tv: Boolean = false,
        onPicked: (EpisodeItem) -> Unit
    ) {
        if (episodes.isEmpty()) {
            Toast.makeText(activity, "没有可切换的选集", Toast.LENGTH_SHORT).show()
            return
        }
        if (tv) {
            showTvGrid(activity, episodes, spanCount, onPicked)
            return
        }
        val view = LayoutInflater.from(activity).inflate(R.layout.sheet_episode_picker, null)
        val recycler = view.findViewById<RecyclerView>(R.id.recycler_episodes)
        if (recycler == null) {
            Toast.makeText(activity, "选集列表加载失败", Toast.LENGTH_SHORT).show()
            return
        }
        lateinit var dialog: Dialog
        val cols = spanCount.coerceIn(1, 6)
        val layoutManager = GridLayoutManager(activity, cols)
        recycler.layoutManager = layoutManager
        recycler.adapter = Adapter(episodes) { item ->
            dialog.dismiss()
            onPicked(item)
        }
        dialog = activity.showPlayerCard(view)
        val selectedIdx = episodes.indexOfFirst { it.selected }
        if (selectedIdx > 0) {
            recycler.post {
                val child = layoutManager.findViewByPosition(selectedIdx)
                val scrollParent = view.parent as? androidx.core.widget.NestedScrollView
                if (child != null && scrollParent != null && scrollParent.height > 0) {
                    val targetY = (recycler.top + child.top - scrollParent.height / 3).coerceAtLeast(0)
                    scrollParent.scrollTo(0, targetY)
                } else {
                    val offset = (recycler.height / 3).coerceAtLeast(0)
                    layoutManager.scrollToPositionWithOffset(selectedIdx, offset)
                }
            }
        }
    }

    private fun showTvGrid(activity: Activity, episodes: List<EpisodeItem>, spanCount: Int, onPicked: (EpisodeItem) -> Unit) {
        val density = activity.resources.displayMetrics.density
        fun dp(n: Int) = (n * density).toInt()
        val screen = activity.resources.displayMetrics
        val width = (screen.widthPixels * 0.88f).toInt()
        val height = (screen.heightPixels * 0.78f).toInt()
        val dialog = Dialog(activity)
        dialog.requestWindowFeature(Window.FEATURE_NO_TITLE)
        val panel = LinearLayout(activity).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(dp(18), dp(14), dp(18), dp(14))
            background = GradientDrawable().apply { setColor(Color.parseColor("#161B25")); cornerRadius = dp(14).toFloat() }
        }
        panel.addView(TextView(activity).apply {
            text = "选集 · 共 ${episodes.size} 集"
            textSize = 22f
            setTextColor(Color.WHITE)
            setTypeface(typeface, android.graphics.Typeface.BOLD)
            setPadding(dp(4), 0, 0, dp(10))
        })
        val recycler = RecyclerView(activity).apply {
            clipToPadding = false
            itemAnimator = null
            descendantFocusability = ViewGroup.FOCUS_AFTER_DESCENDANTS
        }
        val cols = spanCount.coerceIn(2, 6).coerceAtMost(episodes.size.coerceAtLeast(1))
        val manager = GridLayoutManager(activity, cols)
        recycler.layoutManager = manager
        recycler.adapter = Adapter(episodes, tv = true) { item -> dialog.dismiss(); onPicked(item) }
        panel.addView(recycler, LinearLayout.LayoutParams(-1, 0, 1f))
        panel.addView(TextView(activity).apply {
            text = "方向键选择 · 确认播放 · 返回关闭"
            textSize = 14f
            setTextColor(Color.parseColor("#ADB6C6"))
            gravity = Gravity.CENTER
            setPadding(0, dp(8), 0, 0)
        })
        dialog.setContentView(panel)
        dialog.window?.setBackgroundDrawable(ColorDrawable(Color.TRANSPARENT))
        dialog.show()
        dialog.window?.setLayout(width, height)
        val selected = episodes.indexOfFirst { it.selected }.coerceAtLeast(0)
        manager.scrollToPositionWithOffset(selected, 0)
        fun focusSelected(attempt: Int) {
            recycler.post {
                val item = manager.findViewByPosition(selected)
                if (item != null) item.requestFocus()
                else if (attempt < 5) focusSelected(attempt + 1)
            }
        }
        focusSelected(0)
    }

    private class Adapter(
        private val items: List<EpisodeItem>,
        private val tv: Boolean = false,
        private val onClick: (EpisodeItem) -> Unit
    ) : RecyclerView.Adapter<Adapter.Holder>() {

        override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): Holder {
            val view = LayoutInflater.from(parent.context)
                .inflate(R.layout.player_item_episode, parent, false)
            if (tv) (view as TextView).apply {
                textSize = 16f
                minHeight = (60 * resources.displayMetrics.density).toInt()
                gravity = Gravity.CENTER
                maxLines = 3
                setBackgroundResource(R.drawable.bg_tv_episode_grid)
                setTextColor(Color.WHITE)
            }
            return Holder(view)
        }

        override fun getItemCount(): Int = items.size

        override fun onBindViewHolder(holder: Holder, position: Int) {
            holder.bind(items[position], onClick)
        }

        class Holder(view: View) : RecyclerView.ViewHolder(view) {
            private val txt: TextView? = view.findViewById(R.id.txt_episode)

            fun bind(item: EpisodeItem, onClick: (EpisodeItem) -> Unit) {
                val label = txt ?: return
                label.text = item.title
                label.isSelected = item.selected
                itemView.setOnClickListener { onClick(item) }
            }
        }
    }
}