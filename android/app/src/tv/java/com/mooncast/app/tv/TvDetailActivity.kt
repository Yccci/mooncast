package com.mooncast.app.tv

import android.content.Context
import android.content.Intent
import android.os.Bundle
import android.view.View
import android.widget.Button
import android.widget.ImageView
import android.widget.TextView
import androidx.appcompat.app.AppCompatActivity
import androidx.leanback.widget.VerticalGridView
import androidx.lifecycle.lifecycleScope
import com.mooncast.app.R
import com.mooncast.app.api.CloudSubtitle
import com.mooncast.app.api.MediaItem
import com.mooncast.app.tv.adapter.TvEpisodeAdapter
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.launch

/** 大屏详情：海报、评分简介、播放/续播、选集网格。播放走 MoonCastPlayerActivity。 */
class TvDetailActivity : AppCompatActivity() {

    private val services by lazy { tvServices() }

    private lateinit var poster: ImageView
    private lateinit var titleView: TextView
    private lateinit var metaView: TextView
    private lateinit var overviewView: TextView
    private lateinit var playBtn: Button
    private lateinit var backBtn: Button
    private lateinit var episodesLabel: TextView
    private lateinit var episodeGrid: VerticalGridView
    private lateinit var status: TextView

    private val episodeAdapter = TvEpisodeAdapter { _, index -> playAt(index, resume = false) }

    private var item: MediaItem? = null
    private var subtitles: List<CloudSubtitle> = emptyList()
    private var resumeSec = 0.0
    private var resumeIndex = 0

    override fun attachBaseContext(newBase: android.content.Context) {
        super.attachBaseContext(TvDisplayScale.wrap(newBase))
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_tv_detail)
        fadeInContent()
        applyTvInsets(findViewById(R.id.detail_root))

        poster = findViewById(R.id.detail_poster)
        titleView = findViewById(R.id.detail_title)
        metaView = findViewById(R.id.detail_meta)
        overviewView = findViewById(R.id.detail_overview)
        playBtn = findViewById(R.id.detail_play)
        backBtn = findViewById(R.id.detail_back)
        episodesLabel = findViewById(R.id.detail_episodes_label)
        episodeGrid = findViewById(R.id.detail_episodes)
        status = findViewById(R.id.detail_status)

        TvFocus.bindCyclicButtons(listOf(playBtn, backBtn))
        backBtn.setOnClickListener { finish() }
        playBtn.setOnClickListener { playAt(resumeIndex, resume = true) }

        TvFocus.setupLeanbackGridFit(
            episodeGrid,
            itemWidthPx = resources.getDimensionPixelSize(R.dimen.tv_detail_episode_width),
            spacingPx = resources.getDimensionPixelSize(R.dimen.tv_page_padding_bottom),
            maxColumns = resources.getInteger(R.integer.tv_episode_columns)
        )
        episodeGrid.itemAnimator = null
        episodeGrid.adapter = episodeAdapter

        val id = intent.getLongExtra(EXTRA_ID, 0L)
        if (id <= 0L) {
            tvToast("无效的影片")
            finish()
            return
        }
        load(id)
    }

    /** 重试或重复进入时，只认最后一次加载结果。 */
    private var loadGeneration = 0

    private fun load(id: Long) {
        val generation = ++loadGeneration
        status.setOnClickListener(null)
        status.isFocusable = false
        status.isClickable = false
        status.background = null
        playBtn.isEnabled = false
        playBtn.text = "加载中…"
        episodeGrid.visibility = View.GONE
        episodesLabel.visibility = View.GONE
        backBtn.requestFocus()
        showStatus("正在加载详情…")
        lifecycleScope.launch {
            runCatching {
                coroutineScope {
                    // 详情 / 字幕 / 观看记录互不依赖，并发拉取
                    val detailDeferred = async { services.api.getLibraryItem(id) }
                    val subsDeferred = async {
                        runCatching { services.api.getLibrarySubtitles(id) }.getOrNull().orEmpty()
                    }
                    val histDeferred = async {
                        runCatching { services.api.listHistory() }.getOrNull().orEmpty()
                            .firstOrNull { it.mediaKey == "lib:$id" || it.mediaKey == "library:$id" }
                    }
                    Triple(detailDeferred.await(), subsDeferred.await(), histDeferred.await())
                }
            }.onSuccess { (full, subs, hist) ->
                if (generation != loadGeneration) return@onSuccess
                item = full
                subtitles = subs
                if (hist != null) {
                    val index = full.episodes.indexOfFirst { it.quarkFid == hist.quarkFid }
                    if (index >= 0 || full.episodes.size == 1) {
                        resumeIndex = index.coerceAtLeast(0)
                        resumeSec = hist.positionSec
                    }
                }
                bind(full)
                hideStatus()
                if (playBtn.isEnabled) playBtn.requestFocus() else backBtn.requestFocus()
            }.onFailure { err ->
                if (err is kotlinx.coroutines.CancellationException) throw err
                if (generation != loadGeneration || isDestroyed) return@onFailure
                playBtn.setText(R.string.tv_play)
                status.isFocusable = true
                status.setBackgroundResource(R.drawable.tv_section_action)
                status.setTextColor(androidx.core.content.ContextCompat.getColorStateList(this@TvDetailActivity, R.color.tv_section_text))
                showStatus((err.message ?: "加载失败") + " · 确认重试")
                status.setOnClickListener { load(id) }
                status.requestFocus()
            }
        }
    }

    private fun bind(full: MediaItem) {
        titleView.text = full.title
        poster.loadTvPoster(full.posterPath)
        val rating = ratingText(full.rating)
        metaView.text = listOfNotNull(
            full.year.takeIf { it.isNotBlank() },
            full.genres.takeIf { it.isNotBlank() }?.replace(",", " / "),
            rating.takeIf { it.isNotBlank() }?.let { "★ $it" }
        ).joinToString(" · ")
        overviewView.text = full.overview
        overviewView.visibility = if (full.overview.isBlank()) View.GONE else View.VISIBLE
        metaView.visibility = if (metaView.text.isBlank()) View.GONE else View.VISIBLE

        val hasEpisodes = full.episodes.isNotEmpty()
        episodesLabel.visibility = if (hasEpisodes) View.VISIBLE else View.GONE
        episodeGrid.visibility = if (hasEpisodes) View.VISIBLE else View.GONE
        val selIdx = if (resumeIndex in full.episodes.indices && resumeSec > 0.0) resumeIndex else -1
        episodeAdapter.submit(full.episodes, selIdx)
        if (selIdx > 0) {
            episodeGrid.setSelectedPosition(selIdx)
        }

        playBtn.isEnabled = hasEpisodes
        playBtn.text = when {
            !hasEpisodes -> getString(R.string.tv_no_episodes)
            resumeSec > 5 -> {
                val total = resumeSec.toLong()
                val time = if (total >= 3600) "%d:%02d:%02d".format(total / 3600, total / 60 % 60, total % 60)
                    else "%d:%02d".format(total / 60, total % 60)
                getString(R.string.tv_resume) + " · " + time
            }
            else -> getString(R.string.tv_play)
        }
        episodesLabel.text = getString(R.string.tv_episodes) + "（${full.episodes.size}）"
    }

    private fun playAt(index: Int, resume: Boolean) {
        val full = item ?: return
        if (full.episodes.isEmpty()) {
            tvToast(getString(R.string.tv_no_episodes))
            return
        }
        playLibraryItem(this, full, index, if (resume) resumeSec else 0.0, subtitles)
    }

    private fun showStatus(msg: String) {
        status.visibility = View.VISIBLE
        status.text = msg
    }

    private fun hideStatus() {
        status.visibility = View.GONE
        status.isFocusable = false
        status.setOnClickListener(null)
    }

    companion object {
        private const val EXTRA_ID = "media_id"

        fun start(context: Context, mediaId: Long) {
            context.startActivity(
                Intent(context, TvDetailActivity::class.java).putExtra(EXTRA_ID, mediaId)
            )
        }
    }
}
