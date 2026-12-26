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
import com.mooncast.app.tv.adapter.TvContinueAdapter
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch

/** 观看历史：按最近播放排列，确认即通过 /history/resume 续播对应集数与进度。 */
class TvHistoryFragment : Fragment() {

    private val host: TvHost get() = requireActivity() as TvHost

    private lateinit var refreshButton: Button
    private lateinit var grid: VerticalGridView
    private lateinit var status: TextView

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

        refreshButton.setOnClickListener { reload(force = true) }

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
        pageLoading = false
        grid.adapter = null
        super.onDestroyView()
    }

    fun focusTop(): Boolean {
        if (view == null || !::grid.isInitialized) return false
        grid.stopScroll()
        if (grid.isShown && grid.selectedPosition in 0 until adapter.itemCount) return grid.requestFocus()
        return refreshButton.requestFocus()
    }

    fun handleVerticalKey(keyCode: Int): Boolean {
        if (view == null || !::grid.isInitialized || !grid.hasFocus()) return false
        if (keyCode != KeyEvent.KEYCODE_DPAD_UP && keyCode != KeyEvent.KEYCODE_DPAD_DOWN) return false
        val pos = grid.focusedChild?.let { grid.getChildAdapterPosition(it) } ?: grid.selectedPosition
        if (pos < 0) return false
        val cols = TvFocus.columnCount(grid, 1)
        if (keyCode == KeyEvent.KEYCODE_DPAD_UP && pos < cols) return refreshButton.requestFocus()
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
        hasMore = false
        if (adapter.itemCount == 0) {
            showStatus(getString(R.string.tv_history_loading))
        }
        viewLifecycleOwner.lifecycleScope.launch {
            runCatching { host.services.api.listHistory() }
                .onSuccess { list ->
                    if (!isAdded || generation != reloadGeneration) return@onSuccess
                    hasLoaded = true
                    pageLoading = false
                    hasMore = list.size == 50
                    historyItems = list
                    adapter.submit(list)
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
                if (generation == reloadGeneration) pageLoading = false
            }
        }
    }

    private fun onHistoryClicked(item: WatchHistoryItem) {
        if (!isAdded) return
        if (resuming) {
            requireContext().tvToast(getString(R.string.tv_preparing))
            return
        }
        resuming = true
        requireContext().tvToast(getString(R.string.tv_preparing))
        viewLifecycleOwner.lifecycleScope.launch {
            try {
                resumeHistory(requireContext(), host.services.api, item)
            } catch (err: Throwable) {
                if (err is CancellationException) throw err
                if (isAdded) {
                    requireContext().tvToast(err.message ?: "继续播放失败")
                }
            } finally {
                resuming = false
            }
        }
    }

    private fun showStatus(msg: String, retryable: Boolean = false) {
        status.visibility = View.VISIBLE
        status.text = msg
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
