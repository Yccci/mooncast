package com.mooncast.app.tv

import android.app.AlertDialog
import android.os.Bundle
import android.view.Gravity
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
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
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch

/** TV discovery: compact mode/media navigation, remote-friendly filter dialogs, vertical poster grid. */
class TvHomeFragment : Fragment() {
    private val host: TvHost get() = requireActivity() as TvHost
    private lateinit var modes: LinearLayout
    private lateinit var media: LinearLayout
    private lateinit var options: LinearLayout
    private lateinit var grid: VerticalGridView
    private lateinit var status: TextView
    private var tabs: List<DoubanTab> = emptyList()
    private var group = "tv"
    private var filtering = true
    private val filters = mutableMapOf<String, TvDiscoveryFilter>()
    private val boards = mutableMapOf<String, String>()
    private val results = mutableListOf<DoubanItem>()
    private var generation = 0
    private var page = 0
    private var hasMore = false
    private var loading = false
    private var request: Job? = null
    private var dialog: AlertDialog? = null
    private val adapter = TvPosterAdapter(ratingPrefix = "豆 ") { card ->
        (card.payload as? DoubanItem)?.let { host.openSearch(it.title) }
    }

    override fun onCreateView(inflater: LayoutInflater, container: ViewGroup?, savedInstanceState: Bundle?): View =
        inflater.inflate(R.layout.fragment_tv_home, container, false)

    override fun onViewCreated(view: View, savedInstanceState: Bundle?) {
        super.onViewCreated(view, savedInstanceState)
        modes = view.findViewById(R.id.home_modes)
        media = view.findViewById(R.id.home_media)
        options = view.findViewById(R.id.home_options)
        grid = view.findViewById(R.id.home_grid)
        status = view.findViewById(R.id.home_status)
        TvFocus.setupLeanbackGridFit(grid,
            resources.getDimensionPixelSize(R.dimen.tv_poster_width),
            resources.getDimensionPixelSize(R.dimen.tv_grid_gap),
            resources.getInteger(R.integer.tv_library_columns), clipOverflow = true)
        grid.adapter = adapter
        grid.addOnScrollListener(object : RecyclerView.OnScrollListener() {
            override fun onScrolled(recyclerView: RecyclerView, dx: Int, dy: Int) {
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
                setTextColor(androidx.core.content.ContextCompat.getColorStateList(context, R.color.tv_chip_text))
                setTextSize(android.util.TypedValue.COMPLEX_UNIT_PX, resources.getDimension(R.dimen.tv_chip_text_size))
                gravity = Gravity.CENTER
                setBackgroundResource(R.drawable.bg_tv_category_chip)
                val pad = (resources.getDimension(R.dimen.tv_chip_padding_h) * 0.62f).toInt()
                setPadding(pad, 0, pad, 0)
                isFocusable = true
                isClickable = true
                isSelected = value == selected
                layoutParams = LinearLayout.LayoutParams(ViewGroup.LayoutParams.WRAP_CONTENT,
                    resources.getDimensionPixelSize(R.dimen.tv_chip_min_height)).apply {
                    marginEnd = resources.getDimensionPixelSize(R.dimen.tv_small_gap)
                }
                setOnClickListener { onSelect(value) }
                row.addView(this)
            }
        }
        TvFocus.bindCyclicButtons(buttons)
    }

    private fun renderControls(focusRow: String? = null) {
        chipRow(modes, listOf("filter" to "分类筛选", "board" to "热门榜单"), if (filtering) "filter" else "board") { value ->
            if (filtering != (value == "filter")) {
                filtering = value == "filter"
                renderControls("mode")
                loadPage(true)
            }
        }
        chipRow(media, TvDiscovery.groups.toList(), group) { value ->
            if (group != value) {
                group = value
                renderControls("media")
                loadPage(true)
            }
        }
        if (filtering) {
            val f = currentFilter()
            val summary = listOf(f.genre, f.region, f.year, f.platform, TvDiscovery.sorts[f.sort].orEmpty()).filter { it.isNotBlank() }.joinToString(" · ")
            chipRow(options, listOf("filter" to "筛选条件", "sort" to (TvDiscovery.sorts[f.sort] ?: "近期热度"), "reset" to "重置"), null) { key ->
                when (key) {
                    "filter" -> showFilters()
                    "sort" -> choose("排序", TvDiscovery.sorts.toList(), f.sort) { updateFilter(f.copy(sort = it)) }
                    "reset" -> updateFilter(TvDiscovery.default(group))
                }
            }
            status.contentDescription = summary
            (options.getChildAt(0) as? TextView)?.contentDescription = "筛选条件：$summary"
            (options.getChildAt(0) as? TextView)?.text = if (listOf(f.genre, f.region, f.year, f.platform).any { it.isNotBlank() }) "筛选 · " + listOf(f.genre, f.region, f.year, f.platform).filter { it.isNotBlank() }.joinToString(" / ") else "筛选条件"
        } else {
            chipRow(options, groupBoards().map { it.id to it.name }, currentBoard()) { value ->
                if (currentBoard() != value) {
                    boards[group] = value
                    renderControls("options")
                    loadPage(true)
                }
            }
        }
        val row = when (focusRow) { "mode" -> modes; "media" -> media; "options" -> options; else -> null }
        row?.let { r -> (0 until r.childCount).map { r.getChildAt(it) }.firstOrNull { it.isSelected }?.requestFocus()
            ?: r.getChildAt(0)?.requestFocus() }
    }

    private fun updateFilter(value: TvDiscoveryFilter) {
        filters[group] = value
        renderControls("options")
        loadPage(true)
    }

    private fun choose(title: String, values: List<Pair<String, String>>, selected: String, apply: (String) -> Unit) {
        dialog?.dismiss()
        dialog = AlertDialog.Builder(requireContext()).setTitle(title)
            .setSingleChoiceItems(values.map { it.second }.toTypedArray(), values.indexOfFirst { it.first == selected }) { d, which ->
                d.dismiss()
                apply(values[which].first)
            }.setNegativeButton("返回", null).show()
    }

    private fun showFilters() {
        val f = currentFilter()
        val labels = mutableListOf<String>()
        val actions = mutableListOf<() -> Unit>()
        fun add(label: String, value: String, values: List<Pair<String, String>>, apply: (String) -> Unit) {
            labels += "$label：${values.find { it.first == value }?.second ?: "全部"}"
            actions += { choose(label, values, value, apply) }
        }
        fun all(values: List<String>) = listOf("" to "全部") + values.map { it to it }
        if (group == "animation") add("形式", f.mode, listOf("anime_tv" to "番剧", "anime_movie" to "动画电影")) { updateFilter(f.copy(mode = it, genre = "", platform = "")) }
        if (group == "documentary") add("形式", f.mode, listOf("doc_tv" to "纪录剧集", "doc_movie" to "纪录电影")) { updateFilter(f.copy(mode = it, genre = "", platform = "")) }
        val genres = TvDiscovery.genres(f.mode)
        if (genres.isNotEmpty()) add("类型", f.genre, all(genres)) { updateFilter(f.copy(genre = it)) }
        add("地区", f.region, all(TvDiscovery.regions)) { updateFilter(f.copy(region = it)) }
        add("年代", f.year, all(TvDiscovery.years)) { updateFilter(f.copy(year = it)) }
        if (!f.movie) add("平台", f.platform, all(TvDiscovery.platforms)) { updateFilter(f.copy(platform = it)) }
        add("排序", f.sort, TvDiscovery.sorts.toList()) { updateFilter(f.copy(sort = it)) }
        dialog?.dismiss()
        dialog = AlertDialog.Builder(requireContext()).setTitle("分类筛选")
            .setItems(labels.toTypedArray()) { d, which -> d.dismiss(); actions[which]() }
            .setNegativeButton("返回", null).show()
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
        showStatus(if (reset) "正在加载影视…" else "加载更多…", false)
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
                if (gen == generation && view != null) showStatus(e.message ?: "加载失败", true)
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
        dialog?.dismiss()
        dialog = null
        grid.adapter = null
        super.onDestroyView()
    }
}
