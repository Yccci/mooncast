package com.mooncast.app.tv

import android.content.Context
import android.content.Intent
import android.os.Bundle
import android.util.TypedValue
import android.view.KeyEvent
import android.view.View
import android.view.ViewGroup
import android.widget.Button
import android.widget.TextView
import androidx.appcompat.app.AppCompatActivity
import androidx.leanback.widget.HorizontalGridView
import androidx.leanback.widget.VerticalGridView
import androidx.lifecycle.lifecycleScope
import com.mooncast.app.R
import com.mooncast.app.api.ApiException
import com.mooncast.app.api.DoubanItem
import com.mooncast.app.api.DiscoveryDetail
import com.mooncast.app.api.DiscoveryCastMember
import com.mooncast.app.api.SearchItem
import com.mooncast.app.api.ShareFileItem
import com.mooncast.app.tv.adapter.SearchCard
import com.mooncast.app.tv.adapter.TvDirAdapter
import com.mooncast.app.tv.adapter.SourceChip
import com.mooncast.app.tv.adapter.TvSearchPosterAdapter
import com.mooncast.app.tv.adapter.TvSourceChipAdapter
import kotlinx.coroutines.Job
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlin.math.abs

/**
 * 遥控搜片：左侧内置键盘（拼音首字母 / 字母 / QWERTY / 123），
 * 右侧全源结果（大标题 + 计数胶囊 + 来源筛选 + 横向片源卡片）。
 *
 * 键盘不弹系统输入法，直接敲拼音首字母，例如 dxyjr → 《多喜一家人》。
 */
class TvSearchActivity : AppCompatActivity() {

    private val services by lazy { tvServices() }

    private lateinit var screen: View
    private lateinit var root: View
    private lateinit var content: ViewGroup
    private lateinit var leftPanel: View
    private lateinit var rightPanel: View
    private lateinit var field: View
    private lateinit var input: TextView
    private lateinit var keypadButton: View
    private lateinit var candidate: TextView
    private lateinit var segments: View
    private lateinit var tabs: List<TextView>
    private lateinit var bar: View
    private lateinit var barTag: TextView
    private lateinit var barHint: TextView
    private lateinit var keyboard: TvSearchKeyboard
    private lateinit var refreshButton: Button
    private var resultsOnly = false
    private var initialPoster = ""
    private var discoveryFilters: TvDiscoveryFilters? = null
    private var discoveryHero: TvDiscoveryHero? = null
    private var effectiveKeyword = ""
    private var searchJob: Job? = null
    private var resultColumns = 2
    private var dirColumns = 3
    private var preparing = false
    private var searching = false
    private lateinit var resultTitle: TextView
    private lateinit var resultCount: TextView
    private lateinit var chips: HorizontalGridView
    private lateinit var statusLine: TextView
    private lateinit var progressRow: View
    private lateinit var progressSteps: List<TextView>
    private lateinit var progressBar: android.widget.ProgressBar
    private var searchPhase = 0
    // Real server counters for the active search only.
    private var lastSearchCounts: String? = null
    private lateinit var results: VerticalGridView
    private lateinit var empty: TextView
    private lateinit var toast: TextView

    private lateinit var dirOverlay: View
    private lateinit var dirTitle: TextView
    private lateinit var dirStatus: TextView
    private lateinit var dirGrid: VerticalGridView
    private lateinit var dirActions: View
    private lateinit var dirRetry: Button
    private lateinit var collectButton: Button
    private var collecting = false
    private lateinit var dirPlay: Button
    private var dirJob: Job? = null

    private val dirAdapter = TvDirAdapter { file ->
        val item = dirItem ?: return@TvDirAdapter
        startFromDirectory(file, item)
    }

    private val chipAdapter = TvSourceChipAdapter { chip -> selectSource(chip.key.takeIf { it.isNotEmpty() }) }
    private val cardAdapter = TvSearchPosterAdapter { card ->
        val item = card.item
        if (item != null) showDirectory(item) else searchFor(card.title)
    }

    private var query = ""
    private var candidateTitle: String? = null
    private var allResults: List<SearchItem> = emptyList()
    private var selectedSource: String? = null
    private val sourcePositions = mutableMapOf<String, Int>()
    private var directoryOrigin = 0
    private var keyboardOrigin: View? = null
    private var rootFocusMode = ViewGroup.FOCUS_BEFORE_DESCENDANTS
    private var hasSearched = false
    private var mode = TvSearchKeyboard.Mode.PINYIN

    private var baseMetrics: BaseMetrics? = null
    private var appliedPanelWidth = 0

    private var suggestJob: Job? = null
    private var toastJob: Job? = null

    /** 从首页/详情带入的片名：进入搜索页后立即按片名搜索，而不是停在空键盘。 */
    private var initialKeyword = ""
    /** 首次搜索完成后把焦点交给结果墙，方便遥控器直接选片。 */
    private var pendingAutoFocusResults = false

    override fun attachBaseContext(newBase: android.content.Context) {
        super.attachBaseContext(TvDisplayScale.wrap(newBase))
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_tv_search)
        fadeInContent()
        initialKeyword = savedInstanceState?.getString(EXTRA_KEYWORD)
            ?: intent.getStringExtra(EXTRA_KEYWORD)?.trim().orEmpty()
        initialPoster = intent.getStringExtra(EXTRA_POSTER).orEmpty()
        resultsOnly = intent.getStringExtra(EXTRA_KEYWORD)?.isNotBlank() == true

        screen = findViewById(R.id.search_screen)
        root = findViewById(R.id.search_root)
        if (resultsOnly) {
            val top = resources.getDimensionPixelSize(R.dimen.tv_search_page_padding_top) +
                resources.getDimensionPixelSize(R.dimen.tv_search_header_gap)
            root.setPaddingRelative(root.paddingStart, top, root.paddingEnd, root.paddingBottom)
        }
        applyTvInsets(root)
        content = findViewById(R.id.search_content)
        leftPanel = findViewById(R.id.search_left_panel)
        rightPanel = findViewById(R.id.search_right_panel)
        field = findViewById(R.id.search_field)
        input = findViewById(R.id.search_input)
        keypadButton = findViewById(R.id.search_keypad_button)
        candidate = findViewById(R.id.search_candidate)
        segments = findViewById(R.id.search_segments)
        bar = findViewById(R.id.search_bar)
        barTag = findViewById(R.id.search_bar_tag)
        barHint = findViewById(R.id.search_bar_hint)
        keyboard = findViewById(R.id.search_keyboard)
        resultTitle = findViewById(R.id.search_result_title)
        refreshButton = findViewById(R.id.search_refresh)
        refreshButton.setOnClickListener {
            if (!hasSearched && !resultsOnly) {
                if (query.isBlank()) keyboard.focusFirstKey() else submit()
                return@setOnClickListener
            }
            val kw = effectiveKeyword.ifBlank { query.trim() }
            if (kw.isNotEmpty() && !searching) {
                // Check authorization before discarding the existing list.
                searching = true
                val request = generation
                refreshButton.text = "检查权限…"
                lifecycleScope.launch {
                    val allowed = runCatching { services.api.me().authenticated }
                    if (request != generation || isDestroyed) return@launch
                    searching = false
                    refreshButton.text = if (discoveryHero != null) "刷新" else "刷新结果"
                    if (allowed.getOrDefault(false)) {
                        pendingAutoFocusResults = false
                        doSearch(kw, force = true)
                    } else showToast(allowed.exceptionOrNull()?.message ?: "请先登录后强制刷新")
                }
            }
        }
        if (resultsOnly) {
            leftPanel.visibility = View.GONE
            (rightPanel.layoutParams as? ViewGroup.MarginLayoutParams)?.let {
                it.marginStart = 0
                rightPanel.layoutParams = it
            }
            findViewById<View>(R.id.search_page_heading).visibility = View.GONE
        } else {
            TvRail.bind(this, TvRail.TAB_SEARCH) { keyboard.focusFirstKey() }
        }
        resultCount = findViewById(R.id.search_result_count)
        chips = findViewById(R.id.search_source_chips)
        statusLine = findViewById(R.id.search_status_line)
        progressRow = findViewById(R.id.search_progress_row)
        progressSteps = listOf(findViewById(R.id.search_step_search), findViewById(R.id.search_step_check), findViewById(R.id.search_step_organize))
        progressBar = findViewById(R.id.search_stage_progress)
        results = findViewById(R.id.search_results)
        empty = findViewById(R.id.search_empty)
        toast = findViewById(R.id.search_toast)

        tabs = listOf(
            findViewById(R.id.search_tab_keyboard),
            findViewById(R.id.search_tab_pinyin),
            findViewById(R.id.search_tab_letter),
            findViewById(R.id.search_tab_number)
        )
        tabs.forEachIndexed { index, tab ->
            tab.setOnClickListener { switchMode(TAB_MODES[index]) }
        }
        selectTab(1)

        dirOverlay = findViewById(R.id.search_dir_overlay)
        dirTitle = findViewById(R.id.search_dir_title)
        dirStatus = findViewById(R.id.search_dir_status)
        dirGrid = findViewById(R.id.search_dir_grid)
        dirActions = findViewById(R.id.search_dir_actions)
        dirRetry = findViewById(R.id.search_dir_retry)
        collectButton = findViewById(R.id.search_dir_collect)
        collectButton.setOnClickListener { dirItem?.let(::confirmCollection) }
        dirPlay = findViewById(R.id.search_dir_play)
        dirRetry.setOnClickListener { dirItem?.let(::showDirectory) }
        dirPlay.setOnClickListener { dirItem?.let { startFromDirectory(null, it) } }
        TvFocus.setupLeanbackGrid(dirGrid, dirColumns)
        dirGrid.setHasFixedSize(false)
        dirGrid.horizontalSpacing = resources.getDimensionPixelSize(R.dimen.tv_discovery_filter_gap)
        dirGrid.verticalSpacing = dirGrid.horizontalSpacing
        dirGrid.addOnLayoutChangeListener { _, _, _, _, _, _, _, _, _ -> dirGrid.post { resizeDirectoryGrid() } }
        dirGrid.adapter = dirAdapter

        TvFocus.setupLeanbackRow(
            chips,
            resources.getDimensionPixelSize(R.dimen.tv_discovery_filter_height)
        )
        chips.adapter = chipAdapter

        showDiscoveryDetails()
        TvFocus.setupLeanbackGrid(results, resultColumns, clipOverflow = true)
        // 卡片高度由封面宽度推算（wrap_content），行高不是定值：
        // 用 hasFixedSize=true 时 Leanback 会拿第一行的高度当总高，算出来的可滚动范围偏小，
        // 结果就是按↓到第二行就滚不动了。这里关掉。
        results.setHasFixedSize(false)
        results.horizontalSpacing = resources.getDimensionPixelSize(R.dimen.tv_search_poster_gap)
        results.verticalSpacing = if (discoveryHero != null) dp(8) else results.horizontalSpacing
        results.itemAnimator = null
        dirGrid.itemAnimator = null
        chips.itemAnimator = null
        com.mooncast.app.tv.widget.TvWallFocus(results)
        results.adapter = cardAdapter

        if (!resultsOnly) bindKeyboard()
        field.setOnClickListener { submit() }
        input.setOnClickListener { submit() }
        keypadButton.setOnClickListener { cycleMode() }
        candidate.setOnClickListener { candidateTitle?.let(::searchFor) }
        bar.setOnClickListener { submit() }

        barTag.visibility = View.GONE
        barHint.setText(R.string.tv_search_bar_idle)

        captureBaseMetrics()
        content.addOnLayoutChangeListener { _, l, t, r, b, ol, ot, or, ob ->
            if (b - t != ob - ot || r - l != or - ol) {
                // 布局过程中不能直接改尺寸，会触发二次布局；放到下一帧
                content.post {
                    resizePanel(content.width, content.height)
                    constrainResultsWidth()
                }
            }
        }

        // 片名池在后台预热（豆瓣榜单多页 + 影库 + 历史），敲字母就能直接联想
        if (!resultsOnly) {
            TvTitleIndex.onChanged = {
                runOnUiThread {
                    if (query.isNotBlank()) scheduleSuggest() else refreshHot()
                }
            }
            TvTitleIndex.warm(this, services)
            refreshHot()
        }

        content.post {
            resizePanel(content.width, content.height)
            // 容器定宽后再校准一次网格宽度，避免 Leanback 在 UNSPECIFIED 下按内容测量
            constrainResultsWidth()
            if (initialKeyword.isNotEmpty()) {
                // 首页海报/详情页带入片名：直接搜，命中结果后焦点落到结果墙
                pendingAutoFocusResults = true
                searchFor(initialKeyword)
            } else {
                if (resultsOnly) refreshButton.requestFocus() else findViewById<View>(R.id.rail_search).requestFocus()
            }
        }
    }

    private fun dp(value: Int) = (value * resources.displayMetrics.density + 0.5f).toInt()

    private fun showDiscoveryDetails() {
        val id = intent.getStringExtra(EXTRA_DISCOVERY_ID).orEmpty()
        val type = intent.getStringExtra(EXTRA_DISCOVERY_TYPE).orEmpty()
        if (id.isBlank() || type !in listOf("movie", "tv")) return
        resultColumns = 3
        cardAdapter.discoveryLayout = true
        discoveryHero = TvDiscoveryHero(findViewById(R.id.discovery_stub), content, results, resultColumns)
        discoveryFilters = TvDiscoveryFilters(
            resultTitle, refreshButton, { it.platformBadge() },
            { friendlySource(it.source).ifBlank { getString(R.string.tv_search_source_unknown) } }
        ) { applyFilter(null) }
        val poster = findViewById<android.widget.ImageView>(R.id.search_discovery_poster)
        val title = findViewById<TextView>(R.id.search_discovery_title)
        val meta = findViewById<TextView>(R.id.search_discovery_meta)
        val intro = findViewById<TextView>(R.id.search_discovery_intro)
        val castRow = findViewById<android.widget.LinearLayout>(R.id.search_discovery_cast_row)
        poster.loadTvBackdrop(initialPoster)
        var backgroundUrl = initialPoster
        title.text = initialKeyword
        val year = intent.getStringExtra(EXTRA_DISCOVERY_YEAR).orEmpty()
        val rating = intent.getDoubleExtra(EXTRA_DISCOVERY_RATING, 0.0)
        val subtitle = intent.getStringExtra(EXTRA_DISCOVERY_SUBTITLE).orEmpty()
        meta.text = listOf(year, if (rating > 0) "★ ${String.format(java.util.Locale.ROOT, "%.1f", rating)}" else "", subtitle)
            .filter { it.isNotBlank() }.joinToString(" · ")
        intro.text = "正在加载影视简介…"
        fun renderCast(people: List<DiscoveryCastMember>) {
            castRow.removeAllViews()
            castRow.visibility = if (people.isEmpty()) View.GONE else View.VISIBLE
            for (person in people.take(6)) {
                val column = android.widget.LinearLayout(this).apply {
                    orientation = android.widget.LinearLayout.VERTICAL
                    gravity = android.view.Gravity.CENTER_HORIZONTAL
                    layoutParams = android.widget.LinearLayout.LayoutParams(dp(62), ViewGroup.LayoutParams.WRAP_CONTENT)
                    setPadding(dp(2), 0, dp(2), 0)
                }
                val avatar = android.widget.ImageView(this).apply {
                    layoutParams = android.widget.LinearLayout.LayoutParams(dp(40), dp(40))
                    background = android.graphics.drawable.GradientDrawable().apply {
                        shape = android.graphics.drawable.GradientDrawable.OVAL
                        setColor(0xFF293545.toInt())
                    }
                    clipToOutline = true
                    scaleType = android.widget.ImageView.ScaleType.CENTER_CROP
                    contentDescription = person.name
                    if (person.avatarPath.isNotBlank()) loadTvPoster(person.avatarPath)
                    else setImageResource(android.R.drawable.ic_menu_myplaces)
                }
                val name = TextView(this).apply {
                    text = person.name
                    textSize = 12f
                    setTextColor(androidx.core.content.ContextCompat.getColor(this@TvSearchActivity, R.color.tv_text))
                    gravity = android.view.Gravity.CENTER
                    maxLines = 1
                    ellipsize = android.text.TextUtils.TruncateAt.END
                    includeFontPadding = false
                    layoutParams = android.widget.LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT).apply { topMargin = dp(4) }
                }
                column.addView(avatar)
                column.addView(name)
                castRow.addView(column)
            }
        }
        fun render(detail: DiscoveryDetail) {
            title.text = detail.title.ifBlank { initialKeyword }
            val image = detail.backdropPath.ifBlank { detail.posterPath }
            if (image.isNotBlank() && image != backgroundUrl) {
                backgroundUrl = image
                poster.loadTvBackdrop(image, 200)
            }
            val score = if (detail.rating > 0) detail.rating else rating
            meta.text = listOf(
                detail.year.ifBlank { year },
                detail.genres,
                if (score > 0) "★ ${String.format(java.util.Locale.ROOT, "%.1f", score)}" else "",
                detail.director.takeIf { it.isNotBlank() }?.let { "导演：$it" }.orEmpty()
            ).filter { it.isNotBlank() }.joinToString(" · ")
            val cast = detail.castMembers.ifEmpty {
                detail.cast.split('/').map { it.trim() }.filter { it.isNotBlank() }.map { DiscoveryCastMember(it) }
            }
            renderCast(cast)
            intro.text = if (detail.overview.isNotBlank()) detail.overview.trim() else
                if (detail.hasMoreSources) "正在补全剧情简介…" else "暂无剧情简介"
        }
        lifecycleScope.launch {
            val primary = runCatching { services.api.discoveryDetail(id, type, initialKeyword, year, true) }
            if (primary.exceptionOrNull() is CancellationException) return@launch
            val detail = primary.getOrNull()
            if (detail == null) {
                intro.text = "暂时无法获取完整简介，资源搜索不受影响。"
                return@launch
            }
            render(detail)
            if (detail.hasMoreSources) {
                val full = runCatching { services.api.discoveryDetail(id, type, initialKeyword, year, false) }
                if (full.exceptionOrNull() is CancellationException) return@launch
                full.getOrNull()?.let(::render) ?: run {
                    if (detail.overview.isBlank()) intro.text = "暂无剧情简介，补全失败不影响资源搜索。"
                }
            }
        }
    }

    // ---- 左卡片尺寸：宽高比照设计稿，内部尺寸随宽度等比放大 ----

    private class BaseMetrics(
        val designWidth: Int,
        val panelPadding: Int,
        val fieldHeight: Int,
        val candidateHeight: Int,
        val barHeight: Int,
        val segmentHeight: Int,
        val gap: Int,
        val fieldText: Float,
        val candidateText: Float,
        val barText: Float,
        val segmentText: Float,
        val fieldPadStart: Int,
        val fieldPadEnd: Int
    )

    private fun captureBaseMetrics() {
        if (baseMetrics != null) return
        baseMetrics = BaseMetrics(
            designWidth = resources.getDimensionPixelSize(R.dimen.tv_search_left_width),
            panelPadding = leftPanel.paddingStart,
            fieldHeight = field.layoutParams.height,
            candidateHeight = candidate.layoutParams.height,
            barHeight = bar.layoutParams.height,
            segmentHeight = segments.layoutParams.height,
            gap = (candidate.layoutParams as? ViewGroup.MarginLayoutParams)?.topMargin ?: 0,
            fieldText = input.textSize,
            candidateText = candidate.textSize,
            barText = barHint.textSize,
            segmentText = tabs.first().textSize,
            fieldPadStart = field.paddingStart,
            fieldPadEnd = field.paddingEnd
        )
    }

    private fun resizePanel(contentWidth: Int, contentHeight: Int) {
        if (resultsOnly) return
        val base = baseMetrics ?: return
        if (contentHeight <= 0 || contentWidth <= 0) return
        val width = TvRail.sidePanelWidth(contentWidth, contentHeight, base.designWidth)
        if (abs(width - appliedPanelWidth) <= 2) return
        appliedPanelWidth = width
        applyPanelMetrics(width, base)
        results.post { constrainResultsWidth() }
    }

    /**
     * 把结果网格宽度钉死为父容器给的确定像素值。
     *
     * VerticalGridView 在 match_parent 下，如果首次测量时父容器给的 measureSpec 是
     * UNSPECIFIED（weight 容器在首帧尚未定宽时会这样），Leanback 会按「所有列内容宽度
     * 之和」去测量，得到远超屏幕的宽度（实测 18110px / 5 列×3578）。之后容器定了宽，
     * 网格也不会回头收缩，于是只有第 0 列落在可见区——看起来就是「一张铺满的巨图」。
     *
     * 冷启动命中该时序时必现、Activity 复用时不现，正是用户说的「有概率」。
     * 这里在容器定宽后把网格宽度显式设为确定值，杜绝按内容测量。
     */
    private fun constrainResultsWidth() {
        val parentW = rightPanel.width
        if (parentW <= 0) return
        val lp = results.layoutParams
        if (lp.width != parentW) {
            lp.width = parentW
            results.layoutParams = lp
        }
        val available = parentW - results.paddingStart - results.paddingEnd
        val minWidth = if (hasSearched) (380 * resources.displayMetrics.density).toInt()
            else resources.getDimensionPixelSize(R.dimen.tv_result_min_card_width)
        val spacing = results.horizontalSpacing
        val cols = if (discoveryHero != null) 3 else
            ((available + spacing) / (minWidth + spacing)).coerceIn(1, if (resultsOnly && !hasSearched) 3 else 2)
        if (resultColumns != cols) {
            resultColumns = cols
            results.setNumColumns(cols)
            TvFocus.enableCyclicGrid(results, cols)
        }
        cardAdapter.resizeCards(((available - spacing * (cols - 1)) / cols).coerceAtLeast(1))
    }

    private fun resizeDirectoryGrid() {
        val available = dirGrid.width - dirGrid.paddingStart - dirGrid.paddingEnd
        if (available <= 0) return
        val spacing = dirGrid.horizontalSpacing
        val minWidth = resources.getDimensionPixelSize(R.dimen.tv_result_min_card_width)
        val cols = ((available + spacing) / (minWidth + spacing)).coerceIn(1, 4)
        if (cols != dirColumns) {
            dirColumns = cols
            dirGrid.setNumColumns(cols)
            TvFocus.enableCyclicGrid(dirGrid, cols)
        }
        dirAdapter.resizeCards(((available - spacing * (cols - 1)) / cols).coerceAtLeast(1))
    }

    private fun applyPanelMetrics(width: Int, base: BaseMetrics) {
        leftPanel.layoutParams = leftPanel.layoutParams.apply { this.width = width }
        val s = (width.toFloat() / base.designWidth).coerceIn(0.7f, 1.7f)
        val pad = (base.panelPadding * s).toInt()
        leftPanel.setPadding(pad, pad, pad, pad)

        setHeight(field, base.fieldHeight * s)
        setHeight(candidate, base.candidateHeight * s)
        setHeight(bar, base.barHeight * s)
        tabs.forEach { setHeight(it, base.segmentHeight * s) }
        setTopMargin(candidate, base.gap * s)
        setTopMargin(bar, base.gap * s)
        setTopMargin(segments, base.gap * s)

        input.setTextSize(TypedValue.COMPLEX_UNIT_PX, base.fieldText * s)
        candidate.setTextSize(TypedValue.COMPLEX_UNIT_PX, base.candidateText * s)
        barTag.setTextSize(TypedValue.COMPLEX_UNIT_PX, base.barText * s)
        barHint.setTextSize(TypedValue.COMPLEX_UNIT_PX, base.barText * s)
        tabs.forEach { it.setTextSize(TypedValue.COMPLEX_UNIT_PX, base.segmentText * s) }

        field.setPadding(
            (base.fieldPadStart * s).toInt(), 0,
            (base.fieldPadEnd * s).toInt(), 0
        )
        leftPanel.requestLayout()
    }

    private fun setHeight(view: View, px: Float) {
        val lp = view.layoutParams
        val target = px.toInt().coerceAtLeast(1)
        if (lp.height == target) return
        lp.height = target
        view.layoutParams = lp
    }

    private fun setTopMargin(view: View, px: Float) {
        val lp = view.layoutParams as? ViewGroup.MarginLayoutParams ?: return
        val target = px.toInt().coerceAtLeast(0)
        if (lp.topMargin == target) return
        lp.topMargin = target
        view.layoutParams = lp
    }

    // ---- 键盘 ----

    private fun bindKeyboard() {
        keyboard.onLetter = { ch ->
            val piece = when (mode) {
                TvSearchKeyboard.Mode.LETTER -> ch
                else -> ch.lowercase()
            }
            if (query.length < 40) {
                query += piece
                onQueryChanged()
            }
        }
        keyboard.onBackspace = {
            if (query.isNotEmpty()) {
                query = query.dropLast(1)
                onQueryChanged()
            }
        }
        keyboard.onClear = {
            query = ""
            onQueryChanged()
        }
        keyboard.onSubmit = { submit() }
    }

    private fun switchMode(next: TvSearchKeyboard.Mode) {
        if (mode == next) return
        mode = next
        keyboardOrigin = null
        keyboard.setMode(next)
        selectTab(TAB_MODES.indexOf(next).coerceAtLeast(0))
        updateFocusChain()
        keyboard.post { keyboard.focusFirstKey() }
    }

    private fun cycleMode() {
        val index = TAB_MODES.indexOf(mode).coerceAtLeast(0)
        switchMode(TAB_MODES[(index + 1) % TAB_MODES.size])
    }

    private fun selectTab(index: Int) {
        tabs.forEachIndexed { i, tab -> tab.isSelected = i == index }
    }

    // ---- 输入与联想 ----

    private fun onQueryChanged() {
        input.text = query
        val q = query.trim()
        barTag.visibility = if (q.isEmpty()) View.GONE else View.VISIBLE
        barTag.text = q
        candidateTitle = null
        candidate.visibility = View.GONE
        if (hasSearched || searching) {
            generation++
            searchJob?.cancel()
            searching = false
            hasSearched = false
            pendingAutoFocusResults = false
            effectiveKeyword = ""
            progressRow.visibility = View.GONE
            chips.visibility = View.GONE
            selectedSource = null
            allResults = emptyList()
            sourcePositions.clear()
            hideToast()
            if (q.isNotEmpty()) refreshHot()
        }
        refreshButton.text = if (q.isBlank()) "输入片名" else "搜索"
        updateFocusChain()
        if (q.isEmpty()) {
            hasSearched = false
            barHint.text = getString(R.string.tv_search_bar_idle)
            hideToast()
            refreshHot()
        }
        scheduleSuggest()
    }

    private fun scheduleSuggest() {
        suggestJob?.cancel()
        suggestJob = lifecycleScope.launch {
            delay(120L)
            val q = query.trim()
            if (q.isEmpty() || hasSearched) return@launch
            var hits = TvTitleIndex.suggest(q, 1)
            if (hits.isEmpty() && !TvTitleIndex.isPrimed) {
                barHint.text = getString(R.string.tv_search_pool_loading)
                TvTitleIndex.warm(this@TvSearchActivity, services)
                TvTitleIndex.awaitPrime()
            }
            if (TvTitleIndex.isPrimed && !TvTitleIndex.isDeep && q.length >= 2 && hits.isEmpty()) {
                barHint.text = getString(R.string.tv_search_pool_expanding)
                TvTitleIndex.expandInBackground(this@TvSearchActivity, services)
                TvTitleIndex.awaitExpand()
            }
            if (query.trim() != q) return@launch
            hits = TvTitleIndex.suggest(q, 1)
            val hit = hits.firstOrNull()
            candidateTitle = hit
            if (hit != null && hit != q) {
                candidate.text = hit
                candidate.visibility = View.VISIBLE
                barHint.text = getString(R.string.tv_search_bar_match)
            } else {
                candidate.visibility = View.GONE
                barHint.text = getString(R.string.tv_search_bar_ready)
            }
            updateFocusChain()
        }
    }

    private fun submit() {
        val kw = query.trim()
        if (kw.isEmpty()) {
            barHint.text = getString(R.string.tv_search_bar_idle)
            keyboard.focusFirstKey()
            return
        }
        suggestJob?.cancel()
        searchFor(candidateTitle?.takeIf { PinyinIndex.isLatinQuery(kw) } ?: kw)
    }

    private fun searchFor(raw: String) {
        val kw = raw.trim()
        if (kw.isEmpty()) return
        suggestJob?.cancel()
        setQueryText(kw)
        hasSearched = true
        constrainResultsWidth()
        candidatesClear()
        doSearch(kw)
    }

    private fun setQueryText(value: String) {
        query = value
        input.text = value
        barTag.text = value
        barTag.visibility = View.VISIBLE
    }

    private fun candidatesClear() {
        candidateTitle = null
        candidate.visibility = View.GONE
        barHint.text = getString(R.string.tv_search_bar_ready)
    }

    /** 拼音解析 + 服务端搜索都可能耗时；只展示最后一次搜索的结果。 */
    private var generation = 0

    private fun doSearch(raw: String, force: Boolean = false) {
        val kw = raw.trim()
        if (kw.isEmpty()) return
        val gen = ++generation
        searchJob?.cancel()
        searching = true
        refreshButton.text = if (force) "刷新中…" else "搜索中…"
        sourcePositions.clear()
        allResults = emptyList()
        selectedSource = null
        cardAdapter.submitList(null)
        empty.visibility = View.GONE
        chips.visibility = View.GONE
        if (discoveryHero == null) resultTitle.text = getString(R.string.tv_search_result_of, kw)
        discoveryHero?.setCollapsed(false)
        discoveryFilters?.reset()
        resultCount.text = getString(R.string.tv_search_counting)
        progressRow.visibility = View.VISIBLE
        statusLine.visibility = View.VISIBLE
        searchPhase = -1
        lastSearchCounts = null
        updateSearchPhase(0)
        hideToast()

        searchJob = lifecycleScope.launch {
            var effective = kw
            if (!resultsOnly && !force && PinyinIndex.isLatinQuery(kw)) {
                runCatching { resolvePinyin(kw) }.getOrNull()?.let { effective = it }
                if (gen != generation) return@launch
                if (effective != kw) {
                    resultTitle.text = getString(R.string.tv_search_result_of, effective)
                }
            }
            services.prefs.addSearchHistory(effective)
            effectiveKeyword = effective
            val result = runCatching {
                services.api.searchWithProgress(effective, limit = 60, refresh = force) { stage, total, checked, valid, invalid ->
                    runOnUiThread {
                        if (gen != generation || !searching || isDestroyed) return@runOnUiThread
                        when (stage) {
                            "search" -> updateSearchPhase(0)
                            "check" -> updateSearchPhase(1, total, checked, valid, invalid)
                            "organize" -> updateSearchPhase(2, total, checked, valid, invalid)
                        }
                    }
                }
            }
            if (gen != generation || result.exceptionOrNull() is CancellationException) return@launch
            progressRow.visibility = View.GONE
            statusLine.visibility = View.GONE
            statusLine.text = ""
            searching = false
            refreshButton.text = if (discoveryHero != null) "刷新" else "刷新结果"
            result.onFailure { err ->
                statusLine.visibility = View.VISIBLE
                statusLine.text = err.message ?: getString(R.string.tv_retry)
                resultCount.text = getString(R.string.tv_search_count_failed)
                empty.visibility = View.VISIBLE
                empty.text = getString(R.string.tv_retry)
            }
            val list = result.getOrNull() ?: emptyList()
            if (list.isEmpty()) {
                pendingAutoFocusResults = false
                if (resultsOnly) refreshButton.requestFocus()
                updateFocusChain()
                if (result.isSuccess) {
                    statusLine.visibility = View.VISIBLE
                    statusLine.text = getString(R.string.tv_search_status_empty, effective)
                    resultCount.text = getString(R.string.tv_search_count_none)
                    empty.visibility = View.VISIBLE
                    empty.text = getString(R.string.tv_no_result)
                }
                return@launch
            }
            allResults = list.sortedByDescending { it.verified }
            empty.visibility = View.GONE
            barHint.text = getString(R.string.tv_search_bar_ready)
            TvTitleIndex.remember(this@TvSearchActivity, list.map { it.title })
            if (discoveryFilters == null) buildSourceChips()
            applyFilter(null)

        }
    }

    private suspend fun resolvePinyin(raw: String): String? {
        val q = raw.trim()
        if (q.length < 2) return null
        TvTitleIndex.awaitPrime()
        var hit = TvTitleIndex.suggest(q, 1).firstOrNull()
        if (hit == null && !TvTitleIndex.isDeep) {
            TvTitleIndex.expandInBackground(this, services)
            TvTitleIndex.awaitExpand()
            hit = TvTitleIndex.suggest(q, 1).firstOrNull()
        }
        return hit
    }

    private fun updateSearchPhase(stage: Int, total: Int = 0, checked: Int = 0, valid: Int = 0, invalid: Int = 0) {
        if (searchPhase != stage) {
            searchPhase = stage
            val labels = listOf("搜索", "检查", "整理")
            val active = android.graphics.Color.rgb(96, 165, 250)
            val done = android.graphics.Color.rgb(52, 211, 153)
            val muted = androidx.core.content.ContextCompat.getColor(this, R.color.tv_search_muted)
            progressSteps.forEachIndexed { index, view ->
                view.text = when {
                    index < stage -> "✓ ${labels[index]}"
                    index == stage -> "● ${labels[index]}"
                    else -> "${index + 1}  ${labels[index]}"
                }
                view.setTextColor(when { index < stage -> done; index == stage -> active; else -> muted })
                view.alpha = if (index <= stage) 1f else 0.6f
            }
            progressBar.progress = stage
        }
        if (stage == 1 || stage == 2) {
            lastSearchCounts = "候选 $total · 已检查 $checked · 有效 $valid · 已过滤 $invalid"
        }
        statusLine.text = when (stage) {
            0 -> "正在搜索各资源来源…"
            1 -> "正在检查分享链接… · $lastSearchCounts"
            2 -> "正在整理搜索结果… · $lastSearchCounts"
            else -> ""
        }
    }

    private fun buildSourceChips() {
        chipAdapter.submit(currentChips(), "")
        chips.visibility = View.VISIBLE
        updateFocusChain()
    }

    private fun selectSource(key: String?) {
        if (key == selectedSource) {
            focusResults()
            return
        }
        sourcePositions[selectedSource.orEmpty()] = results.selectedPosition.coerceAtLeast(0)
        selectedSource = key
        applyFilter(key)
    }

    private fun applyFilter(key: String?) {
        val filtered = discoveryFilters?.filter(allResults) ?: if (key == null) allResults else allResults.filter {
            friendlySource(it.source).ifEmpty { getString(R.string.tv_search_source_unknown) } == key
        }
        val request = generation
        val target = sourcePositions[key.orEmpty()] ?: 0
        cardAdapter.submitList(filtered.map { it.toCard() }) {
            if (isDestroyed || request != generation || selectedSource != key) return@submitList
            if (filtered.isNotEmpty()) results.setSelectedPosition(target.coerceIn(filtered.indices))
            if (pendingAutoFocusResults) {
                pendingAutoFocusResults = false
                focusResults()
            }
        }
        chipAdapter.select(key.orEmpty())
        resultCount.text = "${filtered.size} 项"
        if (discoveryFilters != null) {
            empty.visibility = if (filtered.isEmpty()) View.VISIBLE else View.GONE
            empty.text = "没有匹配的资源，请调整筛选条件"
        }
    }

    private fun currentChips(): List<SourceChip> {
        if (allResults.isEmpty()) return emptyList()
        val grouped = allResults.groupBy { friendlySource(it.source).ifEmpty { getString(R.string.tv_search_source_unknown) } }
        return buildList {
            add(SourceChip("", getString(R.string.tv_search_chip_all, allResults.size)))
            grouped.entries.sortedByDescending { it.value.size }.forEach { (source, items) ->
                add(SourceChip(source, "$source ${items.size}"))
            }
        }
    }

    private fun SearchItem.toCard(): SearchCard = SearchCard(
        id = "$url|$password|$title",
        title = displayTitle.ifBlank { title.ifBlank { datetime } },
        meta = if (source.startsWith("tg:", ignoreCase = true)) source else friendlySource(source),
        poster = null,
        badge = platformBadge(),
        item = this
    )

    private fun SearchItem.platformBadge(): String = when {
        panType.equals("115", true) || url.contains("115.com") || url.contains("115cdn.com") || url.contains("anxia.com") -> "115"
        panType.equals("quark", true) || url.contains("quark.cn") -> "夸克"
        else -> badgeOf(source)
    }

    private fun badgeOf(source: String): String = friendlySource(source).take(2)

    /**
     * 服务端给的是插件 id（plugin.haitunsou），直接铺在筛选胶囊上太生硬，
     * 这里转成中文站名；没收录的就去掉 plugin. 前缀原样展示。
     */
    private fun friendlySource(raw: String): String {
        // 服务端格式是 plugin:haitunsou（也有 plugin.haitunsou 的写法），统一取最后一段
        val id = raw.trim().lowercase().substringAfterLast(':').substringAfterLast('.')
        if (id.isEmpty()) return ""
        SOURCE_NAMES[id]?.let { return it }
        return id.replaceFirstChar { it.uppercaseChar() }
    }

    // ---- 热门推荐（未搜索时的初始态） ----

    private fun refreshHot() {
        if (hasSearched) return
        constrainResultsWidth()
        refreshButton.text = if (query.isBlank()) "输入片名" else "搜索"
        val hot = TvTitleIndex.hotItems()
        resultTitle.text = getString(R.string.tv_search_hot_title)
        resultCount.text = if (hot.isEmpty()) {
            getString(R.string.tv_search_pool_loading)
        } else {
            getString(R.string.tv_search_count_hot, hot.size)
        }
        statusLine.visibility = View.VISIBLE
        statusLine.text = getString(R.string.tv_search_hot_line)
        if (hot.isEmpty()) {
            cardAdapter.submit(emptyList())
            empty.visibility = View.VISIBLE
            empty.text = getString(R.string.tv_search_pool_loading)
            return
        }
        empty.visibility = View.GONE
        cardAdapter.submit(
            hot.map {
                SearchCard(
                    id = "hot|${it.title}",
                    title = it.title,
                    meta = it.meta,
                    poster = it.poster.ifBlank { TvTitleIndex.posterFor(it.title).orEmpty() }
                )
            }
        )
    }

    // ---- 焦点 ----

    private fun isInside(view: View?, parent: View?): Boolean {
        if (view == null || parent == null) return false
        var cur: View? = view
        while (cur != null) {
            if (cur === parent) return true
            cur = cur.parent as? View
        }
        return false
    }

    private fun updateFocusChain() {
        if (resultsOnly) {
            chips.nextFocusUpId = refreshButton.id
            chips.nextFocusDownId = results.id
            refreshButton.nextFocusDownId = if (chips.visibility == View.VISIBLE) chips.id else results.id
            results.nextFocusUpId = if (chips.visibility == View.VISIBLE) chips.id else refreshButton.id
            return
        }
        val candidateVisible = candidate.visibility == View.VISIBLE
        val chipVisible = chips.visibility == View.VISIBLE
        val tab = tabs.getOrNull(1) ?: return
        val firstKey = keyboard.firstKeyId

        field.nextFocusDownId = if (candidateVisible) candidate.id else firstKey
        input.nextFocusDownId = if (candidateVisible) candidate.id else firstKey
        candidate.nextFocusUpId = field.id
        candidate.nextFocusDownId = firstKey
        tabs.forEach { it.nextFocusDownId = firstKey }
        tab.nextFocusUpId = if (candidateVisible) candidate.id else field.id
        chips.nextFocusUpId = View.NO_ID
        chips.nextFocusDownId = results.id
        results.nextFocusUpId = if (chipVisible) chips.id else firstKey
    }

    private fun focusTab(): Boolean {
        val index = TAB_MODES.indexOf(mode).coerceAtLeast(0)
        val tab = tabs.getOrNull(index) ?: return false
        return tab.requestFocus()
    }

    private fun focusResults(): Boolean {
        if (cardAdapter.itemCount == 0) return false
        val target = results.selectedPosition.coerceIn(0, cardAdapter.itemCount - 1)
        results.setSelectedPosition(target)
        return results.requestFocus()
    }

    private fun focusSources(): Boolean {
        discoveryFilters?.let { return it.focus() }
        if (!chips.isShown || chipAdapter.itemCount == 0) return false
        chips.setSelectedPosition(chipAdapter.indexOf(selectedSource.orEmpty()).coerceAtLeast(0))
        return chips.requestFocus()
    }

    private fun focusRight(): Boolean = focusSources() || focusResults() || refreshButton.requestFocus()

    override fun dispatchKeyEvent(event: KeyEvent): Boolean {
        if (dirOverlay.visibility == View.VISIBLE) {
            if (handleDirectoryKey(event)) return true
            return super.dispatchKeyEvent(event)
        }
        if (event.action == KeyEvent.ACTION_DOWN) {
            val cur = currentFocus
            when (event.keyCode) {
                KeyEvent.KEYCODE_DPAD_RIGHT -> {
                    if (cur != null && isInside(cur, leftPanel)) {
                        val inKeyboard = keyboard.rowIndexOf(cur) >= 0
                        val isTab = tabs.contains(cur)
                        // 只有键盘最右列 / 最后一个分段才跨栏，否则交给默认右移
                        val atEdge = when {
                            isTab -> cur === tabs.lastOrNull()
                            inKeyboard -> keyboard.atRightEdge(cur)
                            else -> true
                        }
                        if (atEdge && focusRight()) {
                            keyboardOrigin = cur
                            return true
                        }
                    }
                }
                KeyEvent.KEYCODE_DPAD_LEFT -> {
                    if (!resultsOnly && (isInside(cur, chips) || isInside(cur, results))) {
                        val edge = if (isInside(cur, chips)) chips.selectedPosition <= 0
                            else results.selectedPosition.coerceAtLeast(0) % resultColumns == 0
                        if (edge) {
                            if (keyboardOrigin?.takeIf { it.isShown }?.requestFocus() != true) keyboard.focusFirstKey()
                            return true
                        }
                    }
                }
                KeyEvent.KEYCODE_DPAD_UP -> {
                    // 焦点在结果网格里先按行跳：Leanback 在「焦点是程序设置」时会失步，
                    // 按↓只走一行就卡住、也不再滚动。
                    if (cur != null && isInside(cur, results) && stepResults(-1)) return true
                    if (moveUp(cur)) return true
                }
                KeyEvent.KEYCODE_DPAD_DOWN -> {
                    if (cur != null && isInside(cur, results) && stepResults(1)) return true
                    if (moveDown(cur)) return true
                }
            }
        }
        return super.dispatchKeyEvent(event)
    }

    private fun moveUp(cur: View?): Boolean {
        if (cur == null) return false
        if (discoveryFilters?.hasFocus() == true || (cur === refreshButton && discoveryHero != null)) {
            discoveryHero?.focusOverview()
            return true
        }
        if (isInside(cur, chips)) return refreshButton.requestFocus()
        if (resultsOnly && cur === refreshButton) {
            return true
        }
        val row = if (resultsOnly) -1 else keyboard.rowIndexOf(cur)
        if (row == 0) return focusTab()
        if (cur === candidate) {
            field.requestFocus()
            return true
        }
        if (tabs.contains(cur)) {
            if (candidate.visibility == View.VISIBLE) candidate.requestFocus() else field.requestFocus()
            return true
        }
        if (isInside(cur, results)) {
            val child = results.focusedChild
            val pos = if (child != null) results.getChildAdapterPosition(child) else -1
            if (pos >= 0 && pos < resultColumns) {
                if (focusSources()) return true
                return refreshButton.requestFocus()
            }
        }
        return false
    }

    private fun moveDown(cur: View?): Boolean {
        if (cur == null) return false
        if (discoveryHero?.overviewFocused() == true) return focusRight()
        if (discoveryFilters != null && (cur === refreshButton || discoveryFilters?.hasFocus() == true)) {
            focusResults()
            return true
        }
        if (cur === refreshButton) return focusRight()
        if (resultsOnly) return if (isInside(cur, chips)) focusResults() else false
        if (cur === field || cur === input) {
            if (candidate.visibility == View.VISIBLE) {
                candidate.requestFocus()
            } else {
                keyboard.focusFirstKey()
            }
            return true
        }
        if (cur === candidate) {
            keyboard.focusFirstKey()
            return true
        }
        if (tabs.contains(cur)) {
            keyboard.focusFirstKey()
            return true
        }
        if (keyboard.rowIndexOf(cur) == keyboard.lastRowIndex()) return false
        if (isInside(cur, chips)) return focusResults()
        return false
    }

    /** 结果网格按行上下移动；到边界返回 false，交给上层逻辑（回筛选行 / 回键盘）。 */
    private fun stepResults(deltaRows: Int): Boolean {
        if (TvFocus.stepRow(results, resultColumns, deltaRows)) return true
        if (deltaRows > 0) {
            val pos = results.focusedChild?.let { results.getChildAdapterPosition(it) } ?: -1
            val last = cardAdapter.itemCount - 1
            if (pos >= 0 && last / resultColumns > pos / resultColumns) {
                results.setSelectedPosition(last)
                results.post { results.findViewHolderForAdapterPosition(last)?.itemView?.requestFocus() }
                return true
            }
        }
        return false
    }

    private fun showKeyboardFocus() {
        keyboard.post { keyboard.focusFirstKey() }
    }

    // ---- 提示浮层 ----

    private fun showToast(text: String) {
        toastJob?.cancel()
        toast.text = text
        toast.visibility = View.VISIBLE
        toastJob = lifecycleScope.launch {
            delay(3600L)
            toast.visibility = View.GONE
        }
    }

    private fun hideToast() {
        toastJob?.cancel()
        toast.visibility = View.GONE
    }

    // ---- 目录浮层：先看目录，选文件再播 ----

    private var dirItem: SearchItem? = null
    private var dirFiles: List<ShareFileItem> = emptyList()

    private fun showDirectory(item: SearchItem) {
        if (preparing) return
        dirJob?.cancel()
        if (dirOverlay.visibility != View.VISIBLE) {
            directoryOrigin = results.selectedPosition.coerceAtLeast(0)
            rootFocusMode = (root as ViewGroup).descendantFocusability
            (root as ViewGroup).descendantFocusability = ViewGroup.FOCUS_BLOCK_DESCENDANTS
            root.importantForAccessibility = View.IMPORTANT_FOR_ACCESSIBILITY_NO_HIDE_DESCENDANTS
            val panel = (dirOverlay as ViewGroup).getChildAt(0)
            panel.translationY = resources.displayMetrics.density * 14f
            panel.animate().translationY(0f).setDuration(155L).start()
        }
        dirItem = item
        dirFiles = emptyList()
        dirAdapter.submit(emptyList())
        dirTitle.text = item.title.ifBlank { "目录" }
        dirStatus.text = "正在读取目录…"
        dirStatus.visibility = View.VISIBLE
        dirGrid.visibility = View.GONE
        dirActions.visibility = View.GONE
        collectButton.visibility = View.GONE
        (dirOverlay as ViewGroup).descendantFocusability = ViewGroup.FOCUS_BLOCK_DESCENDANTS
        dirOverlay.visibility = View.VISIBLE
        dirOverlay.requestFocus()
        dirJob = lifecycleScope.launch {
            var lastError: Throwable? = null
            var videos: List<ShareFileItem> = emptyList()
            for (attempt in 1..3) {
                try {
                    videos = pickShareVideos(
                        services.api.inspectShare(item.url, item.password, timeoutSeconds = 60L)
                    )
                    if (videos.isNotEmpty()) break
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Exception) {
                    lastError = e
                    val retryable = e !is ApiException ||
                        e.statusCode == 408 || e.statusCode == 429 || e.statusCode >= 500
                    if (!retryable) break
                }
                if (attempt < 3) delay(700L)
            }
            if (dirItem !== item || dirOverlay.visibility != View.VISIBLE) return@launch
            dirFiles = videos
            if (videos.isEmpty()) {
                val reason = lastError?.message?.takeIf { it.isNotBlank() }
                    ?: "分享中未找到可播放的视频文件"
                dirStatus.text = "目录读取失败：$reason\n可重试，或直接播放默认视频"
                dirActions.visibility = View.VISIBLE
                (dirOverlay as ViewGroup).descendantFocusability = ViewGroup.FOCUS_AFTER_DESCENDANTS
                dirRetry.requestFocus()
            } else {
                dirStatus.text = "共 ${videos.size} 个文件 · 按 ↓ 选集，首行按 ↑ 返回加入影库"
                collectButton.visibility = View.VISIBLE
                dirGrid.visibility = View.VISIBLE
                resizeDirectoryGrid()
                (dirOverlay as ViewGroup).descendantFocusability = ViewGroup.FOCUS_AFTER_DESCENDANTS
                collectButton.requestFocus()
                dirAdapter.submit(videos) {
                    if (dirItem === item && dirOverlay.isShown) dirGrid.setSelectedPosition(0)
                }
            }
        }
    }

    private fun focusDirFile(position: Int, attempt: Int = 0) {
        val count = dirAdapter.itemCount
        if (count <= 0 || dirGrid.visibility != View.VISIBLE) return
        val target = position.coerceIn(0, count - 1)
        dirGrid.setSelectedPosition(target)
        dirGrid.post {
            if (dirOverlay.visibility != View.VISIBLE || dirGrid.selectedPosition != target || isDestroyed) return@post
            val holder = dirGrid.findViewHolderForAdapterPosition(target)
            if (holder != null) {
                holder.itemView.requestFocus()
            } else {
                dirGrid.requestFocus()
                if (attempt < 5) dirGrid.post { focusDirFile(target, attempt + 1) }
            }
        }
    }

    private fun dirPosition(): Int {
        val child = dirGrid.focusedChild ?: return -1
        return dirGrid.getChildAdapterPosition(child).takeIf { it >= 0 } ?: -1
    }

    private fun confirmCollection(item: SearchItem) {
        if (collecting) return
        androidx.appcompat.app.AlertDialog.Builder(this)
            .setTitle("加入影库 · ${item.title}")
            .setItems(arrayOf("按剧集收藏整个分享", "按电影收藏整个分享")) { _, which ->
                if (collecting || dirItem !== item) return@setItems
                collecting = true
                collectButton.text = "正在加入…"
                lifecycleScope.launch {
                    try {
                        services.api.collectShare(item, which == 0)
                        if (dirItem === item && dirOverlay.visibility == View.VISIBLE) {
                            dirStatus.text = "已加入影库 · ${item.title}"
                        } else showToast("已加入影库 · ${item.title}")
                    } catch (err: CancellationException) {
                        throw err
                    } catch (err: Exception) {
                        val reason = err.message ?: "收藏失败，请检查登录状态"
                        if (dirItem === item && dirOverlay.visibility == View.VISIBLE) dirStatus.text = reason
                        else showToast(reason)
                    } finally {
                        collecting = false
                        collectButton.text = "加入影库"
                    }
                }
            }.setNegativeButton("取消", null).show()
    }

    private fun handleDirectoryKey(event: KeyEvent): Boolean {
        if (collectButton.hasFocus()) {
            when (event.keyCode) {
                KeyEvent.KEYCODE_DPAD_DOWN -> {
                    if (event.action == KeyEvent.ACTION_DOWN) {
                        focusDirFile(dirGrid.selectedPosition.coerceAtLeast(0))
                    }
                    return true
                }
                KeyEvent.KEYCODE_DPAD_UP, KeyEvent.KEYCODE_DPAD_LEFT, KeyEvent.KEYCODE_DPAD_RIGHT -> return true
            }
            return false
        }
        if (event.action == KeyEvent.ACTION_DOWN && dirAdapter.itemCount > 0 && dirGrid.visibility == View.VISIBLE) {
            val pos = dirPosition()
            when (event.keyCode) {
                KeyEvent.KEYCODE_DPAD_UP, KeyEvent.KEYCODE_DPAD_DOWN,
                KeyEvent.KEYCODE_DPAD_LEFT, KeyEvent.KEYCODE_DPAD_RIGHT -> {
                    val count = dirAdapter.itemCount
                    if (pos < 0) focusDirFile(0)
                    else {
                        val start = pos / dirColumns * dirColumns
                        if (event.keyCode == KeyEvent.KEYCODE_DPAD_UP && start == 0) {
                            collectButton.requestFocus()
                            return true
                        }
                        if (event.keyCode == KeyEvent.KEYCODE_DPAD_DOWN && start + dirColumns >= count) return true
                        val end = (start + dirColumns - 1).coerceAtMost(count - 1)
                        val next = when (event.keyCode) {
                            KeyEvent.KEYCODE_DPAD_UP -> pos - dirColumns
                            KeyEvent.KEYCODE_DPAD_DOWN -> (pos + dirColumns).coerceAtMost(count - 1)
                            KeyEvent.KEYCODE_DPAD_LEFT -> if (pos == start) end else pos - 1
                            else -> if (pos == end) start else pos + 1
                        }
                        focusDirFile(next)
                    }
                    return true
                }
                KeyEvent.KEYCODE_DPAD_CENTER, KeyEvent.KEYCODE_ENTER -> {
                    if (event.repeatCount != 0) return true
                    val target = if (pos >= 0) pos else 0
                    focusDirFile(target)
                    if (pos >= 0) {
                        dirAdapter.itemAt(target)?.let { file ->
                            dirItem?.let { startFromDirectory(file, it) }
                        }
                    }
                    return true
                }
            }
        }
        return false
    }

    private fun hideDirectory() {
        dirJob?.cancel()
        dirOverlay.visibility = View.GONE
        (root as ViewGroup).descendantFocusability = rootFocusMode
        root.importantForAccessibility = View.IMPORTANT_FOR_ACCESSIBILITY_AUTO
        dirItem = null
        dirFiles = emptyList()
        dirAdapter.submit(emptyList())
        if (cardAdapter.itemCount > 0) {
            results.setSelectedPosition(directoryOrigin.coerceIn(0, cardAdapter.itemCount - 1))
            results.requestFocus()
        } else if (resultsOnly) refreshButton.requestFocus() else showKeyboardFocus()
    }

    private fun startFromDirectory(chosen: ShareFileItem?, item: SearchItem) {
        if (preparing) return
        preparing = true
        val files = dirFiles
        hideDirectory()
        showToast(getString(R.string.tv_preparing))
        lifecycleScope.launch {
            runCatching {
                val known = if (resultsOnly) initialKeyword.ifBlank { effectiveKeyword } else TvHistoryTitles.clean(item.title, effectiveKeyword)
                val poster = if (resultsOnly) initialPoster.ifBlank { TvTitleIndex.posterFor(known).orEmpty() }
                    else TvTitleIndex.posterFor(known).orEmpty()
                if (chosen != null && files.isNotEmpty()) {
                    playSearchFile(this@TvSearchActivity, services.api, item, chosen, files, known, poster)
                } else {
                    playSearchItem(this@TvSearchActivity, services.api, item, known, poster)
                }
            }.onFailure { err ->
                if (err !is CancellationException) showToast("打开片源失败：${err.message}")
            }
            preparing = false
        }
    }

    override fun onBackPressed() {
        if (dirOverlay.visibility == View.VISIBLE) {
            hideDirectory()
            return
        }
        if (discoveryHero?.collapsed == true) {
            results.setSelectedPosition(0)
            discoveryHero?.setCollapsed(false)
            return
        }
        if (!resultsOnly && TvRail.focusCurrent(this, R.id.rail_search)) return
        super.onBackPressed()
    }

    override fun onSaveInstanceState(outState: Bundle) {
        outState.putString(EXTRA_KEYWORD, effectiveKeyword.ifBlank { query })
        super.onSaveInstanceState(outState)
    }

    override fun onDestroy() {
        generation++
        searchJob?.cancel()
        results.adapter = null
        chips.adapter = null
        dirGrid.adapter = null
        if (!resultsOnly) TvTitleIndex.onChanged = null
        suggestJob?.cancel()
        dirJob?.cancel()
        toastJob?.cancel()
        super.onDestroy()
    }

    companion object {
        private const val EXTRA_KEYWORD = "keyword"
        private const val EXTRA_POSTER = "poster"
        private const val EXTRA_DISCOVERY_ID = "discovery_id"
        private const val EXTRA_DISCOVERY_TYPE = "discovery_type"
        private const val EXTRA_DISCOVERY_YEAR = "discovery_year"
        private const val EXTRA_DISCOVERY_RATING = "discovery_rating"
        private const val EXTRA_DISCOVERY_SUBTITLE = "discovery_subtitle"


        /** 插件 id → 站名；只影响展示，不影响筛选用的原始值 */
        private val SOURCE_NAMES = mapOf(
            "haitunsou" to "海豚搜",
            "xiaokupan" to "小酷盘",
            "yingso" to "影搜",
            "wanou" to "玩偶哥哥",
            "meitizy" to "美剧资源",
            "ash" to "ASH",
            "488run" to "488盘",
            "feikuai" to "飞快盘",
            "btbtlb" to "BT之家"
        )

        private val TAB_MODES = listOf(
            TvSearchKeyboard.Mode.KEYBOARD,
            TvSearchKeyboard.Mode.PINYIN,
            TvSearchKeyboard.Mode.LETTER,
            TvSearchKeyboard.Mode.NUMBER
        )

        fun start(context: Context, keyword: String = "", poster: String = "", discovery: DoubanItem? = null) {
            val intent = Intent(context, TvSearchActivity::class.java).putExtra(EXTRA_KEYWORD, keyword)
                .putExtra(EXTRA_POSTER, poster)
            if (discovery != null) {
                intent.putExtra(EXTRA_DISCOVERY_ID, discovery.id)
                    .putExtra(EXTRA_DISCOVERY_TYPE, discovery.mediaType)
                    .putExtra(EXTRA_DISCOVERY_YEAR, discovery.year)
                    .putExtra(EXTRA_DISCOVERY_RATING, discovery.rating)
                    .putExtra(EXTRA_DISCOVERY_SUBTITLE, discovery.subtitle)
            }
            context.startActivity(intent)
        }
    }
}
