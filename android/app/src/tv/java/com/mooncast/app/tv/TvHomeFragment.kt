package com.mooncast.app.tv

import android.animation.Animator
import android.animation.AnimatorListenerAdapter
import android.animation.ValueAnimator
import android.os.Bundle
import android.view.animation.DecelerateInterpolator
import android.view.Gravity
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.HorizontalScrollView
import android.widget.LinearLayout
import android.widget.TextView
import androidx.fragment.app.Fragment
import androidx.leanback.widget.VerticalGridView
import androidx.lifecycle.lifecycleScope
import androidx.recyclerview.widget.RecyclerView
import com.mooncast.app.R
import com.mooncast.app.api.DoubanItem
import com.mooncast.app.api.DoubanTab
import com.mooncast.app.tv.adapter.TvPosterAdapter
import com.mooncast.app.tv.widget.HomeFocusHost
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch

/** TV discovery: inline horizontal filters, remote-friendly navigation, expanding poster grid. */
class TvHomeFragment : Fragment() {
    private val host: TvHost get() = requireActivity() as TvHost
    private lateinit var modes: LinearLayout
    private lateinit var media: LinearLayout
    private lateinit var options: LinearLayout
    private lateinit var header: View
    private lateinit var root: HomeFocusHost
    private var headerCollapsed = false
    private var headerFullHeight = 0
    private var headerAnimator: ValueAnimator? = null
    private lateinit var grid: VerticalGridView
    private lateinit var status: TextView
    private var tabs: List<DoubanTab> = emptyList()
    private var group = "tv"
    private var filtering = false
    private val filters = mutableMapOf<String, TvDiscoveryFilter>()
    private val boards = mutableMapOf<String, String>()
    private val results = mutableListOf<DoubanItem>()
    private var generation = 0
    private var page = 0
    private var hasMore = false
    private var loading = false
    private var request: Job? = null
    private val adapter = TvPosterAdapter(R.layout.item_tv_discovery_poster, ratingPrefix = "豆 ") { card ->
        (card.payload as? DoubanItem)?.let { TvSearchActivity.start(requireContext(), it.title, it.posterUrl) }
    }

    override fun onCreateView(inflater: LayoutInflater, container: ViewGroup?, savedInstanceState: Bundle?): View =
        inflater.inflate(R.layout.fragment_tv_home, container, false)

    override fun onViewCreated(view: View, savedInstanceState: Bundle?) {
        super.onViewCreated(view, savedInstanceState)
        root = view as HomeFocusHost
        header = view.findViewById(R.id.home_header)
        headerCollapsed = false
        headerFullHeight = 0
        root.onVerticalKey = { down -> handleVertical(down) }
        modes = view.findViewById(R.id.home_modes)
        media = view.findViewById(R.id.home_media)
        options = view.findViewById(R.id.home_options)
        grid = view.findViewById(R.id.home_grid)
        status = view.findViewById(R.id.home_status)
        TvFocus.setupLeanbackGridFit(grid,
            resources.getDimensionPixelSize(R.dimen.tv_home_poster_width),
            resources.getDimensionPixelSize(R.dimen.tv_grid_gap),
            resources.getInteger(R.integer.tv_library_columns), clipOverflow = true)
        grid.setHasFixedSize(false)
        grid.adapter = adapter
        grid.addOnScrollListener(object : RecyclerView.OnScrollListener() {
            override fun onScrolled(recyclerView: RecyclerView, dx: Int, dy: Int) {
                if (dy > 0 && grid.hasFocus() && grid.selectedPosition >= TvFocus.columnCount(grid, 1)) setHeaderCollapsed(true)
                if (dy > 0 && !loading && hasMore && grid.selectedPosition >= adapter.itemCount - 8) loadPage(false)
            }
        })
        // Do not allow switching before the first chart catalog arrives.
        reload()
    }

    private fun currentFilter() = filters[group] ?: TvDiscovery.default(group)
    private fun groupBoards() = TvDiscovery.boards[group].orEmpty().mapNotNull { id -> tabs.find { it.id == id } }
    private fun currentBoard() = boards[group]?.takeIf { id -> groupBoards().any { it.id == id } } ?: groupBoards().firstOrNull()?.id
    private fun queryId(): String? = if (filtering) currentFilter().queryId() else currentBoard()

    private fun chipRow(row: LinearLayout, values: List<Pair<String, String>>, selected: String?, onSelect: (String) -> Unit) {
        row.removeAllViews()
        val buttons = values.map { (value, label) ->
            TextView(requireContext()).apply {
                text = label
                tag = value
                setTextColor(androidx.core.content.ContextCompat.getColorStateList(context, R.color.tv_chip_text))
                setTextSize(android.util.TypedValue.COMPLEX_UNIT_PX, resources.getDimension(R.dimen.tv_discovery_filter_text_size))
                isSingleLine = true
                includeFontPadding = false
                gravity = Gravity.CENTER
                setBackgroundResource(R.drawable.bg_tv_category_chip)
                val pad = (resources.getDimension(R.dimen.tv_chip_padding_h) * 0.62f).toInt()
                setPadding(pad, 0, pad, 0)
                isFocusable = true
                isClickable = true
                isSelected = value == selected
                layoutParams = LinearLayout.LayoutParams(ViewGroup.LayoutParams.WRAP_CONTENT,
                    resources.getDimensionPixelSize(R.dimen.tv_discovery_filter_height)).apply {
                    marginEnd = resources.getDimensionPixelSize(R.dimen.tv_small_gap)
                }
                setOnClickListener { onSelect(value) }
                row.addView(this)
            }
        }
        TvFocus.bindCyclicButtons(buttons)
    }

    private fun filterRows(): List<LinearLayout> =
        (0 until options.childCount).mapNotNull { options.getChildAt(it).findViewWithTag<LinearLayout>("choices") }

    private fun renderControls(focusRow: String? = null, focusValue: String? = null) {
        chipRow(modes, listOf("board" to "热门榜单", "filter" to "分类筛选"), if (filtering) "filter" else "board") { value ->
            if (filtering != (value == "filter")) {
                filtering = value == "filter"
                renderControls("mode", value)
                loadPage(true)
            }
        }
        chipRow(media, TvDiscovery.groups.toList(), group) { value ->
            if (group != value) {
                group = value
                renderControls("media", value)
                loadPage(true)
            }
        }
        options.removeAllViews()
        fun addRow(key: String, label: String, values: List<Pair<String, String>>, selected: String?, onSelect: (String) -> Unit) {
            val line = LinearLayout(requireContext()).apply {
                orientation = LinearLayout.HORIZONTAL
                gravity = Gravity.CENTER_VERTICAL
                tag = key
                layoutParams = LinearLayout.LayoutParams(-1, -2).apply { topMargin = resources.getDimensionPixelSize(R.dimen.tv_discovery_filter_gap) }
                setPadding(resources.getDimensionPixelSize(R.dimen.tv_content_padding_start), 0,
                    resources.getDimensionPixelSize(R.dimen.tv_content_padding_end), 0)
            }
            val name = TextView(requireContext()).apply {
                text = label
                gravity = Gravity.CENTER_VERTICAL
                setTextColor(androidx.core.content.ContextCompat.getColor(context, R.color.tv_text_secondary))
                setTextSize(android.util.TypedValue.COMPLEX_UNIT_PX, resources.getDimension(R.dimen.tv_discovery_filter_text_size))
                layoutParams = LinearLayout.LayoutParams(resources.getDimensionPixelSize(R.dimen.tv_discovery_filter_label_width), -2)
            }
            val scroll = HorizontalScrollView(requireContext()).apply {
                isHorizontalScrollBarEnabled = false
                isFocusable = false
                layoutParams = LinearLayout.LayoutParams(0, -2, 1f)
            }
            val choices = LinearLayout(requireContext()).apply { orientation = LinearLayout.HORIZONTAL; tag = "choices" }
            scroll.addView(choices, ViewGroup.LayoutParams(-2, -2))
            line.addView(name)
            line.addView(scroll)
            options.addView(line)
            chipRow(choices, values, selected, onSelect)
        }
        if (filtering) {
            val f = currentFilter()
            fun all(v: List<String>) = listOf("" to "全部") + v.map { it to it }
            if (group == "animation") addRow("form", "形式", listOf("anime_tv" to "番剧", "anime_movie" to "动画电影"), f.mode) {
                updateFilter(f.copy(mode = it, genre = "", platform = ""), "form", it)
            }
            if (group == "documentary") addRow("form", "形式", listOf("doc_tv" to "纪录剧集", "doc_movie" to "纪录电影"), f.mode) {
                updateFilter(f.copy(mode = it, genre = "", platform = ""), "form", it)
            }
            val genres = TvDiscovery.genres(f.mode)
            if (genres.isNotEmpty()) addRow("genre", "类型", all(genres), f.genre) { updateFilter(f.copy(genre = it), "genre", it) }
            addRow("region", "地区", all(TvDiscovery.regions), f.region) { updateFilter(f.copy(region = it), "region", it) }
            addRow("year", "年代", all(TvDiscovery.years), f.year) { updateFilter(f.copy(year = it), "year", it) }
            if (!f.movie) addRow("platform", "平台", all(TvDiscovery.platforms), f.platform) { updateFilter(f.copy(platform = it), "platform", it) }
            addRow("sort", "排序", TvDiscovery.sorts.toList() + ("reset" to "重置"), f.sort) {
                if (it == "reset") updateFilter(TvDiscovery.default(group), "sort", "recommend")
                else updateFilter(f.copy(sort = it), "sort", it)
            }
        } else {
            addRow("board", "榜单", groupBoards().map { it.id to it.name }, currentBoard()) { value ->
                if (currentBoard() != value) {
                    boards[group] = value
                    renderControls("board", value)
                    loadPage(true)
                }
            }
        }
        // Restore the chosen chip and scroll every row to its selected value,
        // even after switching media types or rebuilding the controls.
        for (row in filterRows()) {
            val selected = (0 until row.childCount).map { row.getChildAt(it) }.firstOrNull { it.isSelected }
            val scroll = row.parent as? HorizontalScrollView
            if (selected != null) scroll?.post { scroll.scrollTo(selected.left, 0) }
        }
        val row = when (focusRow) {
            "mode" -> modes
            "media" -> media
            null -> null
            else -> options.findViewWithTag<View>(focusRow)?.findViewWithTag<LinearLayout>("choices")
        }
        row?.let { focusChip(it, focusValue) }
    }

    private fun focusChip(row: LinearLayout, value: String? = null): Boolean {
        val children = (0 until row.childCount).map { row.getChildAt(it) }
        val target = children.firstOrNull { value != null && it.tag == value }
            ?: children.firstOrNull { it.isSelected } ?: children.firstOrNull()
        return target?.requestFocus() == true
    }

    private fun cancelHeaderAnimation() {
        headerAnimator?.removeAllListeners()
        headerAnimator?.removeAllUpdateListeners()
        headerAnimator?.cancel()
        headerAnimator = null
    }

    private fun finishHeaderLayout(collapsed: Boolean) {
        header.layoutParams = header.layoutParams.apply { height = ViewGroup.LayoutParams.WRAP_CONTENT }
        header.visibility = if (collapsed) View.GONE else View.VISIBLE
        header.alpha = 1f
    }

    private fun setHeaderCollapsed(collapsed: Boolean, animate: Boolean = true) {
        if (headerCollapsed == collapsed && (animate || headerAnimator == null)) return
        val from = when {
            header.visibility != View.VISIBLE -> 0
            header.layoutParams.height >= 0 -> header.layoutParams.height
            else -> header.height
        }
        if (header.visibility == View.VISIBLE && header.layoutParams.height == ViewGroup.LayoutParams.WRAP_CONTENT && from > 0) {
            headerFullHeight = from
        }
        cancelHeaderAnimation()
        headerCollapsed = collapsed
        if (!animate || headerFullHeight <= 0) {
            finishHeaderLayout(collapsed)
            return
        }
        val to = if (collapsed) 0 else headerFullHeight
        if (from == to) {
            finishHeaderLayout(collapsed)
            return
        }
        // Animate only when crossing the header/grid boundary. Ordinary row
        // navigation is handled by Leanback's selection-aware smooth scroller.
        header.layoutParams = header.layoutParams.apply { height = from }
        header.visibility = View.VISIBLE
        headerAnimator = ValueAnimator.ofInt(from, to).apply {
            duration = 180L
            interpolator = DecelerateInterpolator(1.5f)
            addUpdateListener { animation ->
                val height = animation.animatedValue as Int
                header.layoutParams = header.layoutParams.apply { this.height = height }
                header.alpha = (height.toFloat() / headerFullHeight).coerceIn(0f, 1f)
            }
            addListener(object : AnimatorListenerAdapter() {
                override fun onAnimationEnd(animation: Animator) {
                    headerAnimator = null
                    finishHeaderLayout(collapsed)
                }
            })
            start()
        }
    }

    fun focusTop(): Boolean {
        if (view == null || !::grid.isInitialized) return false
        grid.stopScroll()
        setHeaderCollapsed(false, animate = false)
        if (adapter.itemCount > 0) grid.setSelectedPosition(0)
        return focusChip(modes)
    }

    fun returnToTop(): Boolean {
        if (view == null || !::grid.isInitialized) return false
        if (!headerCollapsed && (!root.hasFocus() || modes.hasFocus())) return false
        return focusTop()
    }

    private fun handleVertical(down: Boolean): Boolean {
        val cols = TvFocus.columnCount(grid, 1)
        val rows = listOf(modes, media) + filterRows().filter { it.childCount > 0 }
        if (grid.hasFocus()) {
            val focused = grid.focusedChild?.let { grid.getChildAdapterPosition(it) } ?: RecyclerView.NO_POSITION
            val pos = if (grid.scrollState != RecyclerView.SCROLL_STATE_IDLE && grid.selectedPosition in 0 until adapter.itemCount) {
                grid.selectedPosition
            } else if (focused >= 0) focused else grid.selectedPosition
            if (pos < 0) return true
            if (!down && pos < cols) {
                grid.stopScroll()
                setHeaderCollapsed(false)
                if (!focusChip(rows.last())) {
                    setHeaderCollapsed(false, animate = false)
                    focusChip(rows.last())
                }
                return true
            }
            val last = adapter.itemCount - 1
            val target = if (down) {
                if (pos / cols < last / cols) (pos + cols).coerceAtMost(last) else pos
            } else (pos - cols).coerceAtLeast(0)
            if (target != pos) {
                if (down) setHeaderCollapsed(true)
                // Update the Leanback selection itself, instead of jumping
                // RecyclerView and polling for the next ViewHolder.
                grid.setSelectedPositionSmooth(target)
                if (down && hasMore && !loading && target >= last - cols) loadPage(false)
                return true
            }
            if (down && hasMore && !loading) loadPage(false)
            return true
        }
        val index = rows.indexOfFirst { it.hasFocus() }
        if (index < 0) return false
        if (!down && index == 0) return activity?.findViewById<View>(R.id.rail_home)?.requestFocus() == true
        val next = index + if (down) 1 else -1
        if (next in rows.indices) return focusChip(rows[next])
        if (down && adapter.itemCount > 0) {
            // On low-resolution TVs the complete filter panel can leave
            // less than a poster of viewport; expand the wall on entry.
            if (grid.height < resources.getDimensionPixelSize(R.dimen.tv_home_poster_height)) setHeaderCollapsed(true, animate = false)
            grid.setSelectedPosition(0)
            grid.requestFocus()
            grid.post { grid.findViewHolderForAdapterPosition(0)?.itemView?.requestFocus() }
            return true
        }
        return false
    }

    private fun updateFilter(value: TvDiscoveryFilter, row: String, choice: String) {
        if (currentFilter() == value) return
        filters[group] = value
        renderControls(row, choice)
        loadPage(true)
    }

    fun reload() {
        if (!isAdded || view == null) return
        if (tabs.isNotEmpty()) {
            if (modes.childCount == 0) renderControls()
            loadPage(true)
            return
        }
        val gen = ++generation
        request?.cancel()
        showStatus("正在加载影视…", false)
        request = viewLifecycleOwner.lifecycleScope.launch {
            try {
                val home = host.services.api.doubanHome()
                if (gen != generation || view == null) return@launch
                tabs = home.tabs
                renderControls()
                loadPage(true)
            } catch (e: kotlinx.coroutines.CancellationException) { throw e }
            catch (e: Exception) { if (gen == generation && view != null) showStatus(e.message ?: "加载失败", true) }
        }
    }

    private fun loadPage(reset: Boolean) {
        if (!isAdded || view == null) return
        val id = queryId() ?: run { showStatus("暂无可用榜单", false); return }
        if (!reset && (loading || !hasMore)) return
        if (reset) {
            grid.stopScroll()
            setHeaderCollapsed(false, animate = false)
            generation++
            request?.cancel()
            page = 0
            hasMore = false
            results.clear()
            adapter.submit(emptyList())
        }
        val gen = generation
        val targetPage = page + 1
        loading = true
        // Do not insert a new status row during pagination: it shifts the
        // viewport while a remote-control smooth scroll is still in progress.
        if (reset) showStatus("正在加载影视…", false)
        request = viewLifecycleOwner.lifecycleScope.launch {
            try {
                val response = host.services.api.doubanCategoryPage(id, targetPage)
                if (gen != generation || view == null) return@launch
                val seen = results.mapTo(mutableSetOf()) { it.id }
                results.addAll(response.items.filter { seen.add(it.id) })
                page = response.page.coerceAtLeast(targetPage)
                hasMore = response.hasMore
                adapter.submitList(results.map { item ->
                    TvPoster(id = item.id, title = item.title, imageUrl = item.posterUrl,
                        subtitle = item.year, rating = item.rating, badge = item.remarks, payload = item)
                }) {
                    if (reset && gen == generation && view != null) grid.setSelectedPosition(0)
                }
                if (results.isEmpty()) showStatus("暂无影片，请更换筛选条件", false)
                else status.visibility = View.GONE
            } catch (e: kotlinx.coroutines.CancellationException) { throw e }
            catch (e: Exception) {
                if (gen == generation && view != null) {
                    if (reset) showStatus(e.message ?: "加载失败", true)
                    else requireContext().tvToast(e.message ?: "加载更多失败，请按下键重试")
                }
            } finally { if (gen == generation) loading = false }
        }
    }

    private fun showStatus(message: String, retry: Boolean) {
        status.visibility = View.VISIBLE
        status.text = if (retry) "$message · 确认键重试" else message
        status.isFocusable = retry
        status.isClickable = retry
        status.setOnClickListener(if (retry) View.OnClickListener { if (tabs.isEmpty()) reload() else loadPage(true) } else null)
    }

    override fun onDestroyView() {
        generation++
        request?.cancel()
        cancelHeaderAnimation()
        grid.stopScroll()
        root.onVerticalKey = null
        grid.adapter = null
        super.onDestroyView()
    }
}
