package com.mooncast.app.tv.adapter

import coil.dispose
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.ImageView
import android.widget.TextView
import androidx.recyclerview.widget.DiffUtil
import androidx.recyclerview.widget.ListAdapter
import androidx.recyclerview.widget.RecyclerView
import com.mooncast.app.R
import com.mooncast.app.tv.TvPoster
import com.mooncast.app.tv.loadTvPoster
import com.mooncast.app.tv.ratingText
import com.mooncast.app.tv.widget.TvColor
import com.mooncast.app.tv.widget.TvFocusCard

/** 大屏海报墙：豆瓣发现 / 私人影库共用。layoutRes 可切换大卡/首页小卡。 */
class TvPosterAdapter(
    private val layoutRes: Int = R.layout.item_tv_poster,
    /** 评分前缀：首页横滑行用「豆 」标出豆瓣分，其它页面留空。 */
    private val ratingPrefix: String = "",
    private val onClick: (TvPoster) -> Unit
) : ListAdapter<TvPoster, TvPosterAdapter.Holder>(Diff) {

    private object Diff : DiffUtil.ItemCallback<TvPoster>() {
        override fun areItemsTheSame(oldItem: TvPoster, newItem: TvPoster): Boolean =
            oldItem.id == newItem.id

        override fun areContentsTheSame(oldItem: TvPoster, newItem: TvPoster): Boolean =
            oldItem == newItem
    }

    fun submit(list: List<TvPoster>) {
        submitList(list)
    }

    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): Holder {
        val view = LayoutInflater.from(parent.context).inflate(layoutRes, parent, false)
        // 缩放限制在卡片内边距附近，避免遮挡相邻海报。
        (view as? TvFocusCard)?.let {
            it.focusScaleX = POSTER_FOCUS_SCALE
            it.focusScaleY = POSTER_FOCUS_SCALE
            // 内容先内缩 3dp，聚焦时放大回满：描边四条边都在卡片边界内，不会被网格裁掉
            it.contentInsetDp = 3f
        }
        val holder = Holder(view)
        // 封面圆角：低版本没有 XML 的 clipToOutline 属性，统一在代码里开启
        holder.image.clipToOutline = true
        val discovery = layoutRes == R.layout.item_tv_discovery_poster
        val lift = META_LIFT_DP * view.resources.displayMetrics.density
        (view as? TvFocusCard)?.onFocusProgress = { p ->
            holder.title.setTextColor(TvColor.lerp(TITLE_IDLE, TITLE_FOCUSED, p))
            holder.meta.alpha = if (discovery) p else 0.86f + 0.14f * p
            holder.meta.translationY = lift * (1f - p)
            holder.badge.alpha = 0.9f + 0.1f * p
        }
        view.setOnClickListener {
            val pos = holder.bindingAdapterPosition
            if (pos != RecyclerView.NO_POSITION) onClick(getItem(pos))
        }
        return holder
    }

    override fun onViewRecycled(holder: Holder) {
        holder.image.dispose()
        holder.image.setImageDrawable(null)
        super.onViewRecycled(holder)
    }

    override fun onBindViewHolder(holder: Holder, position: Int) {
        val item = getItem(position)
        holder.title.text = item.title
        holder.meta.text = item.subtitle
        if (layoutRes == R.layout.item_tv_discovery_poster) {
            holder.meta.visibility = if (item.subtitle.isBlank()) View.GONE else View.VISIBLE
        }
        holder.image.loadTvPoster(item.imageUrl)
        val rating = ratingText(item.rating)
        if (rating.isBlank()) {
            holder.rating.visibility = View.GONE
        } else {
            holder.rating.visibility = View.VISIBLE
            holder.rating.text = ratingPrefix + rating
        }
        val badge = item.badge.trim().takeUnless { it == item.subtitle || it == item.title }.orEmpty()
        if (badge.isBlank()) {
            holder.badge.visibility = View.GONE
        } else {
            holder.badge.visibility = View.VISIBLE
            holder.badge.text = badge
        }
        holder.itemView.contentDescription = listOf(item.title, item.subtitle, badge, rating.takeIf { it.isNotBlank() }?.let { "评分 $it" }.orEmpty())
            .filter { it.isNotBlank() }.joinToString("，")
        (holder.itemView as? TvFocusCard)?.refreshFocusProgress()
    }

    class Holder(view: View) : RecyclerView.ViewHolder(view) {
        val image: ImageView = view.findViewById(R.id.poster_image)
        val title: TextView = view.findViewById(R.id.poster_title)
        val meta: TextView = view.findViewById(R.id.poster_meta)
        val rating: TextView = view.findViewById(R.id.poster_rating)
        val badge: TextView = view.findViewById(R.id.poster_badge)
    }

    private companion object {
        /** 海报在网格里只放大 3%：再多就会被网格的裁剪切掉描边 */
        const val POSTER_FOCUS_SCALE = 1.03f
        const val TITLE_IDLE = 0xFFCBD3DF.toInt()
        const val TITLE_FOCUSED = 0xFFF5F5F7.toInt()
        const val META_LIFT_DP = 3f
    }
}
