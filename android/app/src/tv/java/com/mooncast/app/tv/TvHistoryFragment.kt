package com.mooncast.app.tv

import android.os.Bundle
import android.view.LayoutInflater
import android.view.KeyEvent
import android.view.View
import android.view.ViewGroup
import android.widget.Button
import android.widget.TextView
import androidx.fragment.app.Fragment
import androidx.leanback.widget.VerticalGridView
import androidx.lifecycle.lifecycleScope
import com.mooncast.app.R
import com.mooncast.app.tv.widget.TvWallFocus
import com.mooncast.app.api.WatchHistoryItem
import com.mooncast.app.api.ApiException
import com.mooncast.app.tv.adapter.TvContinueAdapter
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch

/** 观看历史：按最近播放排列，确认即通过 /history/resume 续播对应集数与进度。 */
class TvHistoryFragment : Fragment() {

    private val host: TvHost get() = requireActivity() as TvHost

    private lateinit var refreshButton: Button
    private lateinit var grid: VerticalGridView
    private lateinit var status: TextView

    private lateinit var countView: TextView
    private lateinit var continueButton: Button
    private var reloadJob: kotlinx.coroutines.Job? = null

    private fun updateHeader() {
        countView.text = when {
            resuming -> getString(R.string.tv_preparing)
            pageLoading && historyItems.isEmpty() -> ""
            pageLoading -> "正在更新…"
            historyItems.isEmpty() -> ""
            hasMore -> "已加载 ${historyItems.size} 部"
            else -> "共 ${historyItems.size} 部"
        }
        val latest = historyItems.firstOrNull()
        continueButton.visibility = if (latest == null) View.GONE else View.VISIBLE
        if (latest != null) {
            val name = TvHistoryTitles.display(latest)
            continueButton.text = "继续观看 · " + if (name.length > 10) name.take(10) + "…" else name
            continueButton.contentDescription = "继续观看 $name"
        }
    }

    private var hasLoaded = false
    private var reloadGeneration = 0
    private var resuming = false
    private var pageLoading = false
    private var hasMore = false
    private var historyItems = emptyList<WatchHistoryItem>()

    private val adapter = TvContinueAdapter(R.layout.item_tv_history_poster) { item ->
        onHistoryClicked(item)
    }

    override fun onCreateView(
        inflater: LayoutInflater,
        container: ViewGroup?,
        savedInstanceState: Bundle?
    ): View = inflater.inflate(R.layout.fragment_tv_history, container, false)

    override fun onViewCreated(view: View, savedInstanceState: Bundle?) {
        super.onViewCreated(view, savedInstanceState)
        refreshButton = view.findViewById(R.id.history_refresh)
        grid = view.findViewById(R.id.history_grid)
        status = view.findViewById(R.id.history_status)

        continueButton = view.findViewById(R.id.history_continue)
        countView = view.findViewById(R.id.history_count)
        continueButton.setOnClickListener { historyItems.firstOrNull()?.let(::onHistoryClicked) }
        refreshButton.setOnClickListener { if (!pageLoading) reload(force = true) }
        updateHeader()

        TvFocus.setupLeanbackGridFit(
            grid,
            itemWidthPx = resources.getDimensionPixelSize(R.dimen.tv_history_poster_width),
            spacingPx = resources.getDimensionPixelSize(R.dimen.tv_wall_gap),
            maxColumns = MAX_COLUMNS,
            clipOverflow = true
        )
        grid.itemAnimator = null
        TvWallFocus(grid)
        grid.adapter = adapter
    }

    override fun onDestroyView() {
        reloadGeneration++
        reloadJob?.cancel()
        reloadJob = null
        pageLoading = false
        grid.adapter = null
        super.onDestroyView()
    }

    fun focusTop(): Boolean {
        if (view == null || !::grid.isInitialized) return false
        grid.stopScroll()
        if (status.isShown && status.isFocusable) return status.requestFocus()
        if (grid.isShown && grid.selectedPosition in 0 until adapter.itemCount) return grid.requestFocus()
        return refreshButton.requestFocus()
    }

    fun handleVerticalKey(keyCode: Int): Boolean {
        if (view == null || !::grid.isInitialized || !grid.hasFocus()) return false
        if (keyCode != KeyEvent.KEYCODE_DPAD_UP && keyCode != KeyEvent.KEYCODE_DPAD_DOWN) return false
        val pos = grid.focusedChild?.let { grid.getChildAdapterPosition(it) } ?: grid.selectedPosition
        if (pos < 0) return false
        val cols = TvFocus.columnCount(grid, 1)
        if (keyCode == KeyEvent.KEYCODE_DPAD_UP && pos < cols) return if (continueButton.isShown) continueButton.requestFocus() else refreshButton.requestFocus()
        val delta = if (keyCode == KeyEvent.KEYCODE_DPAD_DOWN) 1 else -1
        if (delta > 0 && pos >= adapter.itemCount - cols * 2) loadNextPage()
        if (TvFocus.stepRow(grid, cols, delta)) return true
        val last = adapter.itemCount - 1
        if (delta > 0 && last / cols > pos / cols) {
            grid.setSelectedPosition(last)
            grid.post { grid.findViewHolderForAdapterPosition(last)?.itemView?.requestFocus() }
        }
        return true
    }

    fun reload(force: Boolean = false) {
        if (!isAdded || view == null) return
        if (!force && hasLoaded && adapter.itemCount > 0) return
        val generation = ++reloadGeneration
        pageLoading = true
        reloadJob?.cancel()
        updateHeader()
        if (adapter.itemCount == 0) {
            grid.visibility = View.GONE
            showStatus(getString(R.string.tv_history_loading))
        }
        reloadJob = viewLifecycleOwner.lifecycleScope.launch {
            runCatching { host.services.api.listHistory() }
                .onSuccess { list ->
                    if (!isAdded || generation != reloadGeneration) return@onSuccess
                    hasLoaded = true
                    pageLoading = false
                    hasMore = list.size == 50
                    val previous = grid.selectedPosition
                    val anchor = adapter.currentList.getOrNull(previous)
                    historyItems = list
                    updateHeader()
                    adapter.submitList(list) {
                        if (view != null && generation == reloadGeneration && list.isNotEmpty() && anchor != null) {
                            val index = list.indexOfFirst {
                                if (anchor.id == 0L) it.id == 0L && it.mediaKey == anchor.mediaKey else it.id == anchor.id
                            }
                            grid.setSelectedPosition(if (index >= 0) index else previous.coerceIn(list.indices))
                        }
                    }
                    if (list.isEmpty()) {
                        grid.visibility = View.GONE
                        showStatus(getString(R.string.tv_history_empty), retryable = false)
                    } else {
                        grid.visibility = View.VISIBLE
                        hideStatus()
                    }
                }
                .onFailure { err ->
                    if (err is CancellationException) throw err
                    if (!isAdded || generation != reloadGeneration) return@onFailure
                    pageLoading = false
                    updateHeader()
                    if (adapter.itemCount == 0) {
                        grid.visibility = View.GONE
                        showStatus(err.message ?: getString(R.string.tv_retry), retryable = true)
                    } else {
                        requireContext().tvToast(err.message ?: getString(R.string.tv_retry))
                    }
                }
        }
    }

    private fun loadNextPage() {
        if (pageLoading || !hasMore || view == null) return
        pageLoading = true
        updateHeader()
        val generation = reloadGeneration
        val offset = historyItems.size
        viewLifecycleOwner.lifecycleScope.launch {
            try {
                val list = host.services.api.listHistory(50, offset)
                if (generation != reloadGeneration || view == null) return@launch
                // 与历史卡片的 DiffUtil 使用相同身份规则，保留 id 为零的不同影片。
                fun key(item: WatchHistoryItem) = if (item.id == 0L) "media:${item.mediaKey}" else "id:${item.id}"
                val seen = historyItems.mapTo(hashSetOf()) { key(it) }
                val added = list.filter { seen.add(key(it)) }
                historyItems = historyItems + added
                hasMore = list.size == 50 && added.isNotEmpty()
                adapter.submit(historyItems)
            } catch (err: CancellationException) {
                throw err
            } catch (err: Exception) {
                if (generation == reloadGeneration && isAdded) requireContext().tvToast(err.message ?: "加载更多失败")
            } finally {
                if (generation == reloadGeneration && view != null) {
                    pageLoading = false
                    updateHeader()
                }
            }
        }
    }

    private fun onHistoryClicked(item: WatchHistoryItem, cachedOnly: Boolean = false) {
        if (!isAdded) return
        if (resuming) {
            requireContext().tvToast(getString(R.string.tv_preparing))
            return
        }
        resuming = true
        updateHeader()
        viewLifecycleOwner.lifecycleScope.launch {
            try {
                resumeHistory(requireContext(), host.services.api, item, cachedOnly)
            } catch (err: Throwable) {
                if (err is CancellationException) throw err
                if (isAdded) {
                    if (!cachedOnly && err is ApiException && err.statusCode == 410) {
                        androidx.appcompat.app.AlertDialog.Builder(requireContext())
                            .setTitle("原片源不可用")
                            .setMessage(err.message ?: "原分享链接已失效，请重新选择片源")
                            .setNegativeButton("取消", null)
                            .setNeutralButton("播放已转存") { _, _ -> onHistoryClicked(item, true) }
                            .setPositiveButton("重新搜片") { _, _ ->
                                TvSearchActivity.start(requireContext(), TvHistoryTitles.display(item), item.posterPath)
                            }.show()
                    } else {
                        requireContext().tvToast(err.message ?: "继续播放失败")
                    }
                }
            } finally {
                resuming = false
                if (view != null) updateHeader()
            }
        }
    }

    private fun showStatus(msg: String, retryable: Boolean = false) {
        status.visibility = View.VISIBLE
        status.text = if (retryable) "$msg · 确认重试" else msg
        status.setBackgroundResource(if (retryable) R.drawable.tv_section_action else R.drawable.tv_section_surface)
        status.setTextColor(androidx.core.content.ContextCompat.getColorStateList(requireContext(), R.color.tv_section_text))
        status.isFocusable = retryable
        status.isClickable = retryable
        if (retryable) {
            status.setOnClickListener { reload(force = true) }
        } else {
            status.setOnClickListener(null)
        }
    }

    private fun hideStatus() {
        status.visibility = View.GONE
        status.isFocusable = false
        status.isClickable = false
        status.setOnClickListener(null)
    }

    private companion object {
        const val MAX_COLUMNS = 7
    }
}
