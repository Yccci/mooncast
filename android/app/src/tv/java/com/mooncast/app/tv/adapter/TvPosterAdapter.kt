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
import com.mooncast.app.tv.widget.bindWallMotion
import com.mooncast.app.tv.widget.TvFocusCard

/** 大屏海报墙：豆瓣发现 / 私人影库共用。layoutRes 可切换大卡/首页小卡。 */
class TvPosterAdapter(
    private val layoutRes: Int = R.layout.item_tv_poster,
    /** 评分前缀：首页横滑行用「豆 」标出豆瓣分，其它页面留空。 */
    private val ratingPrefix: String = "",
    private val shouldFade: () -> Boolean = { true },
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
        val holder = Holder(view)
        (view as? TvFocusCard)?.bindWallMotion(holder.title)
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
        holder.meta.visibility = if (item.subtitle.isBlank()) View.GONE else View.VISIBLE
        holder.image.loadTvPoster(item.imageUrl, fade = shouldFade())
        val rating = ratingText(item.rating)
        if (rating.isBlank()) {
            holder.rating.visibility = View.GONE
        } else {
            holder.rating.visibility = View.VISIBLE
            holder.rating.text = ratingPrefix + rating
        }
        val badge = item.badge.trim().takeUnless { it == item.subtitle || it == item.title }.orEmpty()
        holder.badge.text = badge
        holder.details?.visibility = if (badge.isBlank() && item.subtitle.isBlank()) View.GONE else View.VISIBLE
        if (badge.isBlank()) {
            holder.badge.visibility = View.INVISIBLE
        } else {
            holder.badge.visibility = View.VISIBLE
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
        val details: View? = view.findViewById(R.id.wall_details)
        val badge: TextView = view.findViewById(R.id.poster_badge)
    }

}
