package com.mooncast.app.tv

import android.text.TextUtils
import android.view.Gravity
import android.view.View
import android.widget.Button
import android.widget.LinearLayout
import android.widget.TextView
import androidx.appcompat.app.AlertDialog
import androidx.core.content.ContextCompat
import com.mooncast.app.R
import com.mooncast.app.api.SearchItem

/** A single focus row; long or infrequent options stay in a chooser. */
internal class TvDiscoveryFilters(
    title: TextView,
    private val refresh: Button,
    private val platform: (SearchItem) -> String,
    private val source: (SearchItem) -> String,
    private val changed: () -> Unit
) {
    private val context = title.context
    private val chipHeight = context.resources.getDimensionPixelSize(R.dimen.tv_discovery_filter_height)
    private val group = LinearLayout(context)
    private val providers = listOf("全部", "夸克", "115")
    private val order = listOf("默认排序", "最新发布", "体积从小到大", "体积从大到小")
    private var items = emptyList<SearchItem>()
    private var pan = providers.first()
    private var quality = ""
    private var origin = ""
    private var sort = order.first()

    private val buttons = providers.map { label -> chip { pan = label; changed() } }
    private val resolution = Regex("(?i)^(8K|4K|1080P|720P)$")
    private fun qualityOf(item: SearchItem) =
        item.tags.firstOrNull { resolution.matches(it) }?.uppercase().orEmpty()

    init {
        val toolbar = title.parent as LinearLayout
        title.layoutParams = LinearLayout.LayoutParams(-2, -2)
        title.text = "可用资源"
        toolbar.addView(group, toolbar.indexOfChild(refresh), LinearLayout.LayoutParams(0, chipHeight, 1f))
        group.addView(View(context), LinearLayout.LayoutParams(0, 1, 1f))
        refresh.minWidth = 0
        refresh.minimumWidth = 0
        refresh.minHeight = 0
        refresh.minimumHeight = 0
        refresh.layoutParams.height = chipHeight
        refresh.setPadding(chipHeight / 2, 0, chipHeight / 2, 0)
        refresh.setTextSize(android.util.TypedValue.COMPLEX_UNIT_PX, chipHeight * 0.46f)
        refresh.text = "刷新"
        group.visibility = View.GONE
    }

    private val qualityButton = chip {
        choose("画质", items.map(::qualityOf), quality) { quality = it }
    }
    private val sourceButton = chip {
        choose("来源", items.map(source), origin) { origin = it }
    }
    private val sortButton = chip {
        choose("排序", order, sort, false) { sort = it }
    }

    private fun chip(click: () -> Unit) = TextView(context).apply {
        isFocusable = true
        gravity = Gravity.CENTER
        maxLines = 1
        ellipsize = TextUtils.TruncateAt.END
        maxWidth = chipHeight * 7 / 2
        setTextSize(android.util.TypedValue.COMPLEX_UNIT_PX, chipHeight * 0.44f)
        setPadding(chipHeight / 3, 0, chipHeight / 3, 0)
        setTextColor(ContextCompat.getColorStateList(context, R.color.tv_chip_text))
        setBackgroundResource(R.drawable.bg_tv_chip)
        setOnClickListener { click() }
        group.addView(this, LinearLayout.LayoutParams(-2, chipHeight).apply { marginStart = chipHeight / 5 })
    }

    private fun choose(label: String, choices: List<String>, current: String,
                       allowAll: Boolean = true, update: (String) -> Unit) {
        val options = choices.filter { it.isNotBlank() }.distinct().toMutableList()
        if (allowAll) options.add(0, "")
        AlertDialog.Builder(context).setTitle(label)
            .setSingleChoiceItems(options.map { it.ifBlank { "全部" } }.toTypedArray(), options.indexOf(current)) { dialog, index ->
                update(options[index])
                dialog.dismiss()
                changed()
            }.show()
    }

    fun reset() {
        group.visibility = View.GONE
        pan = providers.first()
        quality = ""
        origin = ""
        sort = order.first()
    }

    fun focus(): Boolean = group.isShown && buttons[providers.indexOf(pan)].requestFocus()
    fun hasFocus() = group.hasFocus()

    fun filter(all: List<SearchItem>): List<SearchItem> {
        items = all
        group.visibility = View.VISIBLE
        val matching = all.filter {
            (quality.isEmpty() || qualityOf(it) == quality) && (origin.isEmpty() || source(it) == origin)
        }
        buttons.forEachIndexed { i, button ->
            val label = providers[i]
            val count = if (i == 0) matching.size else matching.count { platform(it) == label }
            button.text = "$label $count"
            button.isSelected = pan == label
        }
        qualityButton.text = quality.ifBlank { "画质" } + " ﹀"
        sourceButton.text = origin.ifBlank { "来源" } + " ﹀"
        sortButton.text = sort + " ﹀"
        val filtered = if (pan == providers.first()) matching else matching.filter { platform(it) == pan }
        return when (sort) {
            order[1] -> filtered.sortedByDescending { it.datetime }
            order[2] -> filtered.sortedBy { if (it.shareSize > 0) it.shareSize else Long.MAX_VALUE }
            order[3] -> filtered.sortedByDescending { it.shareSize }
            else -> filtered
        }
    }
}
