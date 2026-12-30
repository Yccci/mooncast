package com.mooncast.player.ui

import android.app.Activity
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.os.BatteryManager
import android.os.Handler
import android.os.Looper
import android.view.View
import android.widget.ImageView
import android.widget.ProgressBar
import android.widget.SeekBar
import android.widget.TextView
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.isVisible
import com.mooncast.player.AspectMode
import com.mooncast.player.BuildConfig
import com.mooncast.player.DecodeMode
import com.mooncast.player.MediaInfoSnapshot
import com.mooncast.player.PlayerConfig
import com.mooncast.player.PlayerEngine
import com.mooncast.player.PlayerEngineListener
import com.mooncast.player.PlayerKernel
import com.mooncast.player.R
import com.mooncast.player.SimplePlayerEngineListener
import com.mooncast.player.TrackItem
import com.mooncast.player.TrackKind
import com.mooncast.player.VideoSizeInfo
import java.util.Locale

/**
 * 进度、电量、时钟、分辨率角标、HUD 自动隐藏、锁屏防误触。
 */
abstract class BasePlayerController(
    protected val activity: Activity
) {
    interface Callbacks {
        fun onBack()
        fun onCast()
        fun onStar()
        fun onKernelToggle(current: PlayerKernel)
        fun previewTier(): String = "high"
        fun setPreviewTier(tier: String) {}
        fun previewFrame(bar: SeekBar?, target: Long, duration: Long) {}
        fun hidePreview() {}
        fun onQuality()
        fun onEpisode()
        fun onRefresh()
        fun onRotate()
        fun onNeedMpv(track: TrackItem)
        fun onManualTrackSelected(track: TrackItem) {}
        fun onSubtitleSearch() {}
        fun onDanmakuToggle() {}
        fun onDanmakuSettings() {}
        fun onSkipSettings() {}
        fun onDanmakuSource() {}
        fun onDanmakuOffset() {}
        fun onAudioDelay() {}
        fun tvDiagnostics(): List<String> = emptyList()
        fun onPrev() {}
        fun onNext() {}
    }

    protected val handler = Handler(Looper.getMainLooper())
    protected var engine: PlayerEngine? = null
    protected var callbacks: Callbacks? = null
    // @JvmField：避免 Boolean 属性生成 setHudVisible/setStarred/setLocked，与同名方法撞 JVM 签名。
    @JvmField protected var locked: Boolean = false
    @JvmField protected var hudVisible: Boolean = true
    @JvmField protected var seeking: Boolean = false
    @JvmField protected var starred: Boolean = false
    private var speedBeforeLongPress: Float = 1.0f

    protected var txtTitle: TextView? = null
    protected var txtResolution: TextView? = null
    protected var txtClock: TextView? = null
    protected var txtBattery: TextView? = null
    protected var imgBattery: ImageView? = null
    protected var txtPosition: TextView? = null
    protected var txtDuration: TextView? = null
    protected var txtNetSpeed: TextView? = null
    protected var txtSubtitle: TextView? = null
    protected var seekBar: SeekBar? = null
    protected var progressLoading: ProgressBar? = null
    protected var btnPlay: ImageView? = null
    protected var btnPrev: ImageView? = null
    protected var btnNext: ImageView? = null
    protected var btnSpeed: TextView? = null
    protected var controlTop: View? = null
    protected var controlCenter: View? = null
    protected var controlBottom: View? = null
    protected var controlRight: View? = null
    protected var telemetryPill: View? = null
    protected var txtTelemetryPill: TextView? = null
    protected var telemetryCard: View? = null
    protected var txtTmContainer: TextView? = null
    protected var txtTmRes: TextView? = null
    protected var txtTmBitrate: TextView? = null
    protected var txtTmSize: TextView? = null
    protected var txtTmBuffer: TextView? = null
    protected var txtTmVcodec: TextView? = null
    protected var txtTmAcodec: TextView? = null
    protected var txtTmDecode: TextView? = null
    protected var txtTmMode: TextView? = null

    private var lastSpeedBytesPerSec: Long = 0L
    private var lastForwardSec: Double = 0.0

    protected open val tvControls = false
    private var foreground = true
    private var deferredInfo: MediaInfoSnapshot? = null
    private var lastTvPlaying: Boolean? = null
    private var lastSpeedUpdate = 0L
    private var lastTvInfo: MediaInfoSnapshot? = null
    protected fun invalidateProgressTime() {
        lastPositionSecond = -1L
    }

    private var lastPositionSecond = -1L
    private var lastDurationSecond = -1L

    private fun updatesAllowed() = engine != null && (!tvControls || (foreground && hudVisible))

    private fun syncUpdates() {
        handler.removeCallbacks(tick)
        handler.removeCallbacks(clockTick)
        if (!updatesAllowed()) return
        deferredInfo?.let { applyMediaInfo(it) }
        deferredInfo = null
        tick.run()
        clockTick.run()
    }

    fun setHostStarted(started: Boolean) {
        if (!tvControls || foreground == started) return
        foreground = started
        syncUpdates()
        if (started && hudVisible) scheduleHide() else handler.removeCallbacks(hideHud)
    }

    private val tick = object : Runnable {
        override fun run() {
            if (!updatesAllowed()) return
            refreshProgress()
            handler.postDelayed(this, 500)
        }
    }

    private val clockTick = object : Runnable {
        override fun run() {
            if (!updatesAllowed()) return
            txtClock?.let { clock ->
                val time = currentClock()
                if (clock.text.toString() != time) clock.text = time
            }
            handler.postDelayed(this, 15_000)
        }
    }

    // 子类可返回 false 阻止自动隐藏（例如 TV 上焦点正停在底部操作条时不能被定时收回）
    protected open fun canAutoHideHud(): Boolean = true
    private val hideHud = Runnable { if (!locked && !seeking && canAutoHideHud()) setHudVisible(false) }

    private val batteryReceiver = object : BroadcastReceiver() {
        override fun onReceive(context: Context?, intent: Intent?) {
            val level = intent?.getIntExtra(BatteryManager.EXTRA_LEVEL, -1) ?: return
            val scale = intent.getIntExtra(BatteryManager.EXTRA_SCALE, 100).coerceAtLeast(1)
            val pct = (level * 100) / scale
            txtBattery?.text = "$pct%"
        }
    }

    protected val engineListener: PlayerEngineListener = object : SimplePlayerEngineListener() {
        override fun onPlaybackStateChanged(isPlaying: Boolean, isBuffering: Boolean) {
            if (tvControls && !isBuffering) lastSpeedUpdate = 0L
            progressLoading?.isVisible = isBuffering
            txtNetSpeed?.isVisible = isBuffering
            if (tvControls && lastTvPlaying == isPlaying) return
            lastTvPlaying = isPlaying
            btnPlay?.setImageResource(if (isPlaying) R.drawable.ic_control_pause else R.drawable.ic_control_play)
            btnPlay?.contentDescription = activity.getString(
                if (isPlaying) R.string.player_desc_pause else R.string.player_desc_play
            )
            if (isPlaying) scheduleHide() else handler.removeCallbacks(hideHud)
        }

        override fun onTracksChanged(tracks: List<TrackItem>) = Unit

        override fun onPlayerError(message: String) {
            progressLoading?.isVisible = false
        }

        override fun onPlaybackEnded() = Unit

        override fun onVideoSizeChanged(size: VideoSizeInfo) {
            if (size.width > 0 && size.height > 0) {
                txtResolution?.text = "${size.width} × ${size.height}"
                if (telemetryPill == null) {
                    txtResolution?.isVisible = true
                }
            }
        }

        override fun onMediaInfo(info: MediaInfoSnapshot) {
            if (tvControls) {
                if (info == lastTvInfo) return
                lastTvInfo = info
                if (!updatesAllowed()) {
                    deferredInfo = info
                    return
                }
            }
            applyMediaInfo(info)
        }

        override fun onNetworkSpeed(bytesPerSec: Long) {
            lastSpeedBytesPerSec = bytesPerSec
            if (tvControls && (!foreground || txtNetSpeed?.isVisible != true)) return
            if (tvControls) {
                val now = android.os.SystemClock.elapsedRealtime()
                if (now - lastSpeedUpdate < 500L) return
                lastSpeedUpdate = now
            }
            val spd = formatSpeed(bytesPerSec)
            val pct = engine?.getBufferPercent() ?: 100
            txtNetSpeed?.text = if (pct in 1..99) "正在缓冲 $pct% · $spd" else spd
            updateTelemetryPillText()
        }
    }

    open fun bind(engine: PlayerEngine, callbacks: Callbacks) {
        this.engine = engine
        this.callbacks = callbacks
        engine.listener = engineListener
        deferredInfo = null
        lastTvInfo = null
        lastTvPlaying = null
        invalidateProgressTime()
        lastSpeedUpdate = 0L
        refreshActionLabels()
        syncUpdates()
        if (!tvControls) {
            runCatching { activity.unregisterReceiver(batteryReceiver) }
            runCatching {
                activity.registerReceiver(batteryReceiver, IntentFilter(Intent.ACTION_BATTERY_CHANGED))
            }
        }
        scheduleHide()
    }

    fun setTitle(title: String) {
        txtTitle?.text = title
        txtTitle?.isSelected = true
    }

    fun setStarred(starred: Boolean) {
        this.starred = starred
    }

    open fun setDanmakuLabel(on: Boolean) {}

    fun setHasPrevNext(hasPrev: Boolean, hasNext: Boolean) {
        btnPrev?.isVisible = hasPrev
        btnNext?.isVisible = hasNext
    }

    open fun applyWindowInsets(root: View) {
        ViewCompat.setOnApplyWindowInsetsListener(root) { _, insets ->
            val bars = insets.getInsets(WindowInsetsCompat.Type.systemBars())
            controlTop?.setPadding(
                controlTop?.paddingLeft ?: 0,
                bars.top,
                controlTop?.paddingRight ?: 0,
                controlTop?.paddingBottom ?: 0
            )
            controlBottom?.setPadding(
                controlBottom?.paddingLeft ?: 0,
                controlBottom?.paddingTop ?: 0,
                controlBottom?.paddingRight ?: 0,
                bars.bottom + 8
            )
            insets
        }
        root.requestApplyInsets()
    }

    fun isLocked(): Boolean = locked

    fun setHudVisible(visible: Boolean) {
        val changed = hudVisible != visible
        hudVisible = visible
        val vis = when {
            visible && !locked -> View.VISIBLE
            tvControls -> View.INVISIBLE
            else -> View.GONE
        }
        controlTop?.visibility = vis
        controlCenter?.visibility = vis
        controlBottom?.visibility = vis
        controlRight?.visibility = vis
        if (!visible || locked) {
            telemetryCard?.visibility = View.GONE
        }
        if (tvControls && changed) {
            syncUpdates()
            if (visible) {
                controlBottom?.let { bar ->
                    bar.animate().cancel()
                    bar.translationY = 8f * bar.resources.displayMetrics.density
                    bar.animate().translationY(0f).setDuration(140L).start()
                }
            } else {
                controlBottom?.animate()?.cancel()
                handler.removeCallbacks(hideHud)
            }
        }
        if (visible) scheduleHide()
    }

    fun toggleHud() {
        setHudVisible(!hudVisible)
    }

    open fun release() {
        callbacks?.hidePreview()
        handler.removeCallbacksAndMessages(null)
        deferredInfo = null
        lastTvInfo = null
        if (!tvControls) runCatching { activity.unregisterReceiver(batteryReceiver) }
        if (engine?.listener === engineListener) {
            engine?.listener = null
        }
        engine = null
        callbacks = null
    }

    protected fun scheduleHide() {
        handler.removeCallbacks(hideHud)
        if (!tvControls || (foreground && hudVisible && !seeking && canAutoHideHud())) {
            handler.postDelayed(hideHud, PlayerConfig.HUD_AUTO_HIDE_MS)
        }
    }

    protected fun refreshProgress() {
        val player = engine ?: return
        if (seeking) return
        val duration = player.getDurationMs().coerceAtLeast(0L)
        val position = player.getCurrentPositionMs().coerceAtLeast(0L)
        val buffered = player.getBufferedPositionMs().coerceAtLeast(position)
        if (!tvControls || lastPositionSecond != position / 1000L) {
            txtPosition?.text = formatTime(position)
            lastPositionSecond = position / 1000L
        }
        if (!tvControls || lastDurationSecond != duration / 1000L) {
            txtDuration?.text = formatTime(duration)
            lastDurationSecond = duration / 1000L
        }
        if (duration > 0) {
            val value = ((position * 1000L) / duration).toInt().coerceIn(0, 1000)
            val ahead = ((buffered * 1000L) / duration).toInt().coerceIn(0, 1000)
            seekBar?.let { bar ->
                if (bar.progress != value) bar.progress = value
                if (bar.secondaryProgress != ahead) bar.secondaryProgress = ahead
            }
        } else if (tvControls) {
            seekBar?.progress = 0
            seekBar?.secondaryProgress = 0
        }
        if (tvControls) return
        lastForwardSec = ((buffered - position).coerceAtLeast(0L)) / 1000.0
        txtTmBuffer?.text = String.format(Locale.US, "前向缓冲：%.1f s", lastForwardSec)
        val info = player.getMediaInfo()
        updateTelemetryPillText(info)
        if (telemetryCard?.isVisible == true) {
            applyMediaInfo(info)
        }
    }

    protected fun refreshActionLabels() {
        val player = engine ?: return
        btnSpeed?.text = speedLabel(player.getSpeed())
    }

    private fun updateTelemetryPillText(info: MediaInfoSnapshot? = engine?.getMediaInfo()) {
        val pill = txtTelemetryPill ?: return
        val w = info?.width ?: 0
        val h = info?.height ?: 0
        val resText = if (w > 0 && h > 0) "${w}×${h}" else "直链"
        val resTag = when {
            h >= 2000 || w >= 3800 -> "4K"
            h >= 1000 -> "1080P"
            else -> ""
        }
        val resPart = if (resTag.isNotEmpty()) "$resText $resTag" else resText
        val ratePart = when {
            lastSpeedBytesPerSec > 0L -> formatSpeed(lastSpeedBytesPerSec)
            info != null && info.bitrate > 0L -> String.format(Locale.US, "%.1f MB/s", info.bitrate / 8_000_000.0)
            else -> "测速中"
        }
        val bufPart = String.format(Locale.US, "缓冲 %.0fs", lastForwardSec)
        pill.text = "$resPart | $ratePart | $bufPart"
    }

    protected fun applyMediaInfo(info: MediaInfoSnapshot) {
        if (info.width > 0 && info.height > 0) {
            val extra = info.videoCodec.takeIf { it.isNotBlank() }?.let { " · $it" }.orEmpty()
            txtResolution?.text = "${info.width} × ${info.height}$extra"
        }

        if (tvControls) return
        updateTelemetryPillText(info)

        val containerTag = info.container.ifBlank { "STREAM" }.uppercase(Locale.US)
        txtTmContainer?.text = containerTag
        txtTmRes?.text = "分辨率：${if (info.width > 0) "${info.width} × ${info.height}" else "—"}"
        val avgMbPerSec = if (info.bitrate > 0L) {
            String.format(Locale.US, "%.1f MB/s", info.bitrate / 8_000_000.0)
        } else {
            "—"
        }
        txtTmBitrate?.text = when {
            lastSpeedBytesPerSec > 0L && info.bitrate > 0L ->
                "加载速率：${formatSpeed(lastSpeedBytesPerSec)}（片源 $avgMbPerSec）"
            lastSpeedBytesPerSec > 0L ->
                "加载速率：${formatSpeed(lastSpeedBytesPerSec)}"
            else ->
                "平均码率：$avgMbPerSec"
        }
        txtTmSize?.text = "文件大小：${formatFileSize(info.fileSize)}"
        val fpsStr = if (info.frameRate > 0f) String.format(Locale.US, " · %.3f fps", info.frameRate) else ""
        txtTmVcodec?.text = "视频编码：${info.videoCodec.ifBlank { "—" }}$fpsStr"
        txtTmAcodec?.text = "音频编码：${info.audioCodec.ifBlank { "—" }}"
        val decRaw = info.decoderVideo.ifBlank { info.decodeMode }.lowercase(Locale.US)
        val decSimple = when {
            info.decoderVideo.contains("杜比") -> info.decoderVideo
            decRaw.contains("软") || decRaw == "no" || decRaw == "none" -> "软解"
            decRaw.contains("硬") || decRaw.contains("mediacodec") || decRaw.contains("hardware") -> "硬解"
            else -> info.decodeMode.ifBlank { "硬解" }
        }
        txtTmDecode?.text = "解码状态：$decSimple"
        txtTmMode?.text = "直链模式：${info.streamMode.ifBlank { "原画 302 直链" }}"
    }

    private fun formatFileSize(bytes: Long): String {
        if (bytes <= 0L) return "—"
        val gb = bytes / (1024.0 * 1024.0 * 1024.0)
        return if (gb >= 1.0) {
            String.format(Locale.US, "%.2f GB", gb)
        } else {
            String.format(Locale.US, "%.1f MB", bytes / (1024.0 * 1024.0))
        }
    }

    protected fun onPlayPause() {
        engine?.togglePlayPause()
        scheduleHide()
    }

    protected fun onSeekChanged(progress: Int, fromUser: Boolean) {
        if (!fromUser) return
        val duration = engine?.getDurationMs() ?: 0L
        val target = duration * progress / 1000L
        txtPosition?.text = formatTime(target)
        if (seeking) callbacks?.previewFrame(seekBar, target, duration)
    }

    protected fun onSeekStart() {
        seeking = true
        handler.removeCallbacks(hideHud)
    }

    protected fun onSeekStop(progress: Int) {
        callbacks?.hidePreview()
        seeking = false
        lastPositionSecond = -1L
        val duration = engine?.getDurationMs() ?: 0L
        engine?.seekTo(duration * progress / 1000L)
        scheduleHide()
    }

    private fun speedLabel(rate: Float) = rate.toString().removeSuffix(".0") + "×"

    protected fun showSpeedPicker() {
        val player = engine ?: return
        PlayerPanel(activity, tvControls, "播放速度").apply {
            for (rate in PlayerConfig.SPEED_STEPS) {
                item(speedLabel(rate), active = kotlin.math.abs(player.getSpeed() - rate) < .01f) {
                    player.setSpeed(rate)
                    refreshActionLabels()
                }
            }
        }.show()
    }

    private fun showAspectPicker() {
        val player = engine ?: return
        PlayerPanel(activity, tvControls, "画面比例").apply {
            for (mode in AspectMode.entries) {
                item(mode.label, active = player.getAspect() == mode) { player.setAspect(mode) }
            }
        }.show()
    }

    protected fun showPlayerSettings() {
        val player = engine ?: return
        val actions = callbacks ?: return
        val restoreHud = hudVisible
        val focused = activity.currentFocus
        setHudVisible(false)
        PlayerPanel(activity, tvControls, "播放设置").apply {
            onCancel {
                if (restoreHud && !activity.isFinishing) {
                    setHudVisible(true)
                    if (tvControls) focused?.requestFocus()
                }
            }
            section("播放与画面")
            item("播放速度", speedLabel(player.getSpeed())) { showSpeedPicker() }
            item("画面比例", player.getAspect().label) { showAspectPicker() }
            item("单集循环", if (player.isLooping()) "开" else "关") { toggleLoop() }
            item("画质选择") { actions.onQuality() }
            item("进度条预览", if (actions.previewTier() == "low") "Low" else "High") {
                PlayerPanel(activity, tvControls, "进度条预览").apply {
                    section("只影响服务端抽帧，不改变正片画质")
                    item("High", active = actions.previewTier() == "high") { actions.setPreviewTier("high") }
                    item("Low", active = actions.previewTier() == "low") { actions.setPreviewTier("low") }
                }.show()
            }

            section(if (tvControls) "声音与字幕" else "声音、字幕与弹幕")
            item("音轨选择") { showTracks(TrackKind.AUDIO) }
            item("字幕选择") { showTracks(TrackKind.TEXT) }
            if (tvControls) item("音画同步") { actions.onAudioDelay() }
            item("字幕设置") { showSubtitleTools() }

            if (tvControls) section("弹幕与跳过")
            item("弹幕显示") { actions.onDanmakuSettings() }
            if (tvControls) {
                item("更换弹幕源") { actions.onDanmakuSource() }
                item("集数校准") { actions.onDanmakuOffset() }
                item("跳过片头片尾") { actions.onSkipSettings() }
            }

            section("播放器与诊断")
            if (BuildConfig.HAS_MPV) item("内核", player.kernel.label) { actions.onKernelToggle(player.kernel) }
            item("解码", player.getDecodeMode().label) { toggleDecode() }
            item("视频轨道") { showTracks(TrackKind.VIDEO) }
            item("重新加载") { actions.onRefresh() }
            item("播放参数") { showMediaInfo() }
        }.show()
    }

    protected fun toggleDecode() {
        val player = engine ?: return
        player.setDecodeMode(if (player.getDecodeMode() == DecodeMode.HARDWARE) DecodeMode.SOFTWARE else DecodeMode.HARDWARE)
        refreshActionLabels()
    }

    protected fun toggleLoop() {
        val player = engine ?: return
        player.setLooping(!player.isLooping())
        android.widget.Toast.makeText(activity, if (player.isLooping()) "已开启单集循环" else "已关闭单集循环", android.widget.Toast.LENGTH_SHORT).show()
        refreshActionLabels()
    }

    protected fun showTracks(kind: TrackKind) {
        val player = engine ?: return
        val title = when (kind) {
            TrackKind.AUDIO -> activity.getString(R.string.player_track_audio_title)
            TrackKind.VIDEO -> activity.getString(R.string.player_track_video_title)
            TrackKind.TEXT -> activity.getString(R.string.player_track_text_title)
        }
        val rawTracks = player.getTracks().filter { it.kind == kind }
        val tracks = if (kind == TrackKind.TEXT) {
            val anySelected = rawTracks.any { it.selected }
            listOf(com.mooncast.player.track.TrackManager.offSubtitleTrack(selected = !anySelected)) + rawTracks
        } else {
            rawTracks
        }
        TrackBottomSheet.show(
            activity = activity,
            title = title,
            tracks = tracks,
            onSelected = { track ->
                if (!track.supported) {
                    callbacks?.onNeedMpv(track)
                } else {
                    callbacks?.onManualTrackSelected(track)
                    player.selectTrack(track)
                }
            },
            onNeedMpv = { callbacks?.onNeedMpv(it) },
            onSearch = if (kind == TrackKind.TEXT) {
                { callbacks?.onSubtitleSearch() }
            } else {
                null
            },
            onSettings = if (kind == TrackKind.TEXT) {
                { showSubtitleTools() }
            } else {
                null
            }
        )
    }

    protected fun showMediaInfo() {
        MediaInfoSheet.show(activity, engine?.getMediaInfo() ?: return, callbacks?.tvDiagnostics().orEmpty())
    }

    protected fun showSubtitleTools() {
        val player = engine ?: return
        SubtitleSettingSheet.show(
            activity = activity,
            textSizeSp = PlayerConfig().subtitleTextSizeSp,
            offsetMs = 0L,
            onSizeChanged = { player.setSubtitleTextSizeSp(it) },
            onOffsetChanged = { player.setSubtitleOffsetMs(it) },
            onSearch = { callbacks?.onSubtitleSearch() }
        )
    }

    fun onLongPressSpeed(active: Boolean) {
        val player = engine ?: return
        if (active) {
            speedBeforeLongPress = player.getSpeed()
            player.setSpeed(PlayerConfig.LONG_PRESS_SPEED)
        } else {
            player.setSpeed(speedBeforeLongPress)
        }
        refreshActionLabels()
    }

    fun seekToPreview(targetMs: Long) {
        txtPosition?.text = formatTime(targetMs)
    }

    protected fun formatTime(ms: Long): String {
        val total = (ms / 1000L).coerceAtLeast(0L)
        val h = total / 3600
        val m = (total % 3600) / 60
        val s = total % 60
        return if (h > 0) {
            String.format(Locale.US, "%d:%02d:%02d", h, m, s)
        } else {
            String.format(Locale.US, "%d:%02d", m, s)
        }
    }

    protected fun formatSpeed(bytesPerSec: Long): String {
        if (bytesPerSec >= 1_000_000) {
            return String.format(Locale.US, "%.1f MB/s", bytesPerSec / 1_000_000.0)
        }
        if (bytesPerSec >= 1000) {
            return String.format(Locale.US, "%.0f KB/s", bytesPerSec / 1000.0)
        }
        return "$bytesPerSec B/s"
    }

    private fun currentClock(): String {
        val cal = java.util.Calendar.getInstance()
        return String.format(
            Locale.US,
            "%02d:%02d",
            cal.get(java.util.Calendar.HOUR_OF_DAY),
            cal.get(java.util.Calendar.MINUTE)
        )
    }
}
