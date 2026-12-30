package com.mooncast.app.tv.adapter

import coil.dispose
import android.view.LayoutInflater
import android.graphics.Color
import java.util.Locale
import android.view.View
import android.view.ViewGroup
import android.widget.TextView
import androidx.core.content.ContextCompat
import androidx.recyclerview.widget.DiffUtil
import androidx.recyclerview.widget.ListAdapter
import androidx.recyclerview.widget.RecyclerView
import com.mooncast.app.R
import com.mooncast.app.api.SearchItem
import com.mooncast.app.tv.loadTvPoster
import com.mooncast.app.tv.widget.TvFocusCard
import com.mooncast.app.tv.widget.TvRatioImageView

/**
 * 搜索结果 / 热门推荐共用的海报卡。
 * 搜索结果是分享链接、没有封面，[SearchCard.poster] 由片名池按片名回查豆瓣补上。
 */
data class SearchCard(
    val id: String,
    val title: String,
    val meta: String,
    val poster: String?,
    val badge: String = "",
    /** 「热门推荐」里的卡片没有片源，点击时按片名直接搜 */
    val item: SearchItem? = null
)

class TvSearchPosterAdapter(
    private val onClick: (SearchCard) -> Unit
) : ListAdapter<SearchCard, RecyclerView.ViewHolder>(Diff) {

    private object Diff : DiffUtil.ItemCallback<SearchCard>() {
        override fun areItemsTheSame(oldItem: SearchCard, newItem: SearchCard): Boolean =
            oldItem.id == newItem.id

        override fun areContentsTheSame(oldItem: SearchCard, newItem: SearchCard): Boolean =
            oldItem == newItem
    }

    fun submit(list: List<SearchCard>) = submitList(list)

    var discoveryLayout = false
    private var cardWidth = 0
    fun resizeCards(width: Int) {
        if (width <= 0 || cardWidth == width) return
        cardWidth = width
        notifyDataSetChanged()
    }

    override fun getItemViewType(position: Int): Int = if (getItem(position).item == null) 0 else 1

    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): RecyclerView.ViewHolder {
        if (viewType == 1) {
            val layout = if (discoveryLayout) R.layout.item_tv_discovery_resource else R.layout.item_tv_search_resource
            val view = LayoutInflater.from(parent.context).inflate(layout, parent, false)
            val holder = ResourceHolder(view, discoveryLayout)
            (view as? TvFocusCard)?.apply {
                focusScaleX = 1f
                focusScaleY = 1.02f
                rimRadiusDp = 10f
                contentInsetDp = 2f
            }
            if (cardWidth > 0) view.layoutParams.width = cardWidth
            view.setOnClickListener {
                val pos = holder.bindingAdapterPosition
                if (pos != RecyclerView.NO_POSITION) onClick(getItem(pos))
            }
            return holder
        }
        val view = LayoutInflater.from(parent.context)
            .inflate(R.layout.item_tv_search_poster, parent, false)
        // 网格开了裁剪：内容先内缩，聚焦时放大回满，描边才不会被边缘切掉
        val holder = Holder(view)
        (view as? TvFocusCard)?.let {
            it.enablePosterGlow()
            it.onFocusProgress = { p ->
                holder.meta.alpha = 0.82f + 0.18f * p
                holder.title.alpha = 0.9f + 0.1f * p
            }
            it.focusScaleX = 1.03f
            it.focusScaleY = 1.03f
            it.contentInsetDp = 3f
            it.rimRadiusDp = 10f
        }
        if (cardWidth > 0) view.layoutParams.width = cardWidth
        view.setOnClickListener {
            val pos = holder.bindingAdapterPosition
            if (pos != RecyclerView.NO_POSITION) onClick(getItem(pos))
        }
        return holder
    }

    override fun onViewRecycled(holder: RecyclerView.ViewHolder) {
        if (holder is Holder) {
            holder.cover.dispose()
            holder.cover.setImageDrawable(null)
        }
        super.onViewRecycled(holder)
    }

    override fun onBindViewHolder(holder: RecyclerView.ViewHolder, position: Int) {
        if (cardWidth > 0 && holder.itemView.layoutParams.width != cardWidth) {
            holder.itemView.layoutParams = holder.itemView.layoutParams.apply { width = cardWidth }
        }
        val card = getItem(position)
        if (holder is ResourceHolder) {
            val item = card.item ?: return
            holder.bind(item, card.meta, card.badge)
            (holder.itemView as? TvFocusCard)?.refreshFocusProgress()
            return
        }
        if (holder !is Holder) return
        holder.title.text = card.title
        holder.meta.text = card.meta
        holder.cover.clipToOutline = true
        holder.cover.loadTvPoster(card.poster)
        val hasPoster = !card.poster.isNullOrBlank()
        holder.letter.visibility = if (hasPoster) View.GONE else View.VISIBLE
        holder.letter.text = card.title.take(2)

        val badge = card.badge.trim()
        if (badge.isEmpty()) {
            holder.source.visibility = View.GONE
        } else {
            holder.source.visibility = View.VISIBLE
            holder.source.text = badge
            holder.source.backgroundTintList = ContextCompat.getColorStateList(
                holder.itemView.context,
                badgeColor(badge)
            )
        }

        (holder.itemView as? TvFocusCard)?.refreshFocusProgress()
    }

    /** 来源角标固定配色，同一个来源每次都是同一种颜色 */
    private fun badgeColor(source: String): Int {
        val palette = intArrayOf(
            R.color.tv_badge_blue, R.color.tv_badge_mint, R.color.tv_badge_amber,
            R.color.tv_badge_pink, R.color.tv_badge_violet
        )
        return palette[(source.hashCode() and 0x7fffffff) % palette.size]
    }

    class ResourceHolder(view: View, private val compact: Boolean) : RecyclerView.ViewHolder(view) {
        private val title: TextView = view.findViewById(R.id.resource_title)
        private val platform: TextView = view.findViewById(R.id.resource_platform)
        private val date: TextView = view.findViewById(R.id.resource_date)
        private val detail: TextView = view.findViewById(R.id.resource_detail)
        private val source: TextView = view.findViewById(R.id.resource_source)
        private val quality: TextView = view.findViewById(R.id.resource_quality)
        private val episode: TextView = view.findViewById(R.id.resource_episode)
        private val size: TextView = view.findViewById(R.id.resource_size)

        fun bind(item: SearchItem, sourceLabel: String, badge: String) {
            title.text = item.displayTitle.ifBlank { item.title }
            platform.text = badge
            val orange = badge == "115"
            platform.backgroundTintList = android.content.res.ColorStateList.valueOf(
                Color.parseColor(if (orange) "#55381E" else "#233B65"))
            platform.setTextColor(Color.parseColor(if (orange) "#FFD79A" else "#8FC7FF"))
            val timestamp = item.datetime.replace(Regex("""^\d{4}-(?=\d{2}-\d{2})"""), "")
            date.text = if (compact) timestamp.substringBefore(" ").substringBefore("T") else timestamp
            val tags = item.displayTags
            val resolution = tags.firstOrNull { it.matches(Regex("(?i)^(4K|1080P|720P|8K)$")) }
            val q = listOfNotNull(resolution, "HDR".takeIf { it in tags }).joinToString(" ").ifBlank { "—" }
            val ep = item.episodeLabel.ifBlank { if (item.seasonSpan >= 2) "全${item.seasonSpan}季" else "—" }
            quality.text = q
            episode.text = ep
            size.text = compactSize(item.shareSize)
            detail.text = item.displayDetail.ifBlank {
                tags.filter { it != resolution && it != ep }.joinToString(" · ").ifBlank { "—" }
            }
            source.text = (if (compact) sourceLabel.removePrefix("tg:") else sourceLabel).ifBlank { "未知来源" }
            itemView.contentDescription = listOf(badge, item.title, item.datetime, sourceLabel, "画质 $q", "集数 $ep", "文件大小 ${size.text}", "查看片源").filter { it.isNotBlank() }.joinToString("，")
        }

        private fun compactSize(bytes: Long): String {
            if (bytes <= 0L) return "—"
            val units = arrayOf("B", "KB", "MB", "GB", "TB")
            var value = bytes.toDouble()
            var index = 0
            while (value >= 1024 && index < units.lastIndex) { value /= 1024; index++ }
            return String.format(Locale.ROOT, if (index >= 3 && value < 10) "%.2f %s" else if (index >= 2) "%.1f %s" else "%.0f %s", value, units[index])
        }
    }

    class Holder(view: View) : RecyclerView.ViewHolder(view) {
        val cover: TvRatioImageView = view.findViewById(R.id.poster_cover)
        val title: TextView = view.findViewById(R.id.poster_title)
        val meta: TextView = view.findViewById(R.id.poster_meta)
        val source: TextView = view.findViewById(R.id.poster_source)
        val letter: TextView = view.findViewById(R.id.poster_letter)
    }
}
