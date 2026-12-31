package com.mooncast.app.player

import android.app.PictureInPictureParams
import android.content.Context
import android.content.Intent
import android.graphics.Color
import android.content.pm.ActivityInfo
import android.content.res.Configuration
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.util.Rational
import android.view.KeyEvent
import android.view.View
import android.view.WindowManager
import android.widget.CheckBox
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.SeekBar
import android.widget.TextView
import android.widget.Toast
import com.google.android.material.dialog.MaterialAlertDialogBuilder
import androidx.activity.OnBackPressedCallback
import androidx.activity.result.ActivityResultLauncher
import androidx.appcompat.app.AppCompatActivity
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import androidx.lifecycle.lifecycleScope
import com.mooncast.app.BuildConfig
import com.mooncast.app.R
import com.mooncast.app.api.CloudSubtitle
import com.mooncast.app.debug.DiagnosticLog
import com.mooncast.app.api.MoonCastApiClient
import com.mooncast.app.api.OnlineSubtitleCandidate
import com.mooncast.app.api.PlayInfo
import com.mooncast.app.api.PlayerEpisodeArg
import com.mooncast.app.api.PlayerLaunchArgs
import com.mooncast.app.api.TranscodeStream
import com.mooncast.app.data.PrefsStore
import com.mooncast.player.DecodeMode
import com.mooncast.player.ExternalSubSource
import com.mooncast.player.MediaInfoSnapshot
import com.mooncast.player.PlayerConfig
import com.mooncast.player.PlayerEngine
import com.mooncast.player.PlayerEngineListener
import com.mooncast.player.PlayerKernel
import com.mooncast.player.PlaybackFault
import com.mooncast.player.PlaybackRecovery
import com.mooncast.player.PlaybackRecovery.Step
import com.mooncast.player.TrackItem
import com.mooncast.player.TrackKind
import com.mooncast.player.VideoSizeInfo
import com.mooncast.player.cast.DlnaCastHelper
import com.mooncast.player.engine.DolbyVisionCapability
import com.mooncast.player.engine.DolbyVisionPolicy
import com.mooncast.player.engine.ExoEngine
import com.mooncast.player.engine.LocalMultiThreadProxy
import com.mooncast.player.engine.createMpvEngine
import com.mooncast.player.engine.PlayerHttp
import com.mooncast.player.engine.ResolvedStream
import com.mooncast.player.engine.StreamRedirectResolver
import com.mooncast.player.track.AudioTrackPolicy
import com.mooncast.player.track.AudioOutputDetector
import com.mooncast.player.track.AudioQualityRanking
import com.mooncast.player.ui.BasePlayerController
import com.mooncast.player.ui.EpisodeItem
import com.mooncast.player.ui.EpisodeSheet
import com.mooncast.player.ui.MobileVodController
import com.mooncast.player.ui.TrackBottomSheet
import com.mooncast.player.danmaku.DanmakuOverlayView
import com.mooncast.player.ui.TvVodController
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import java.io.File

/**
 * 月映播放页：组装独立 `:player` 与月映 REST。
 *
 * 302 鉴权红线：URL 含 `/api/v1/stream/302/` 且带 `token=` 时，
 * 禁止附加 Authorization / Cookie，避免跳到夸克 CDN 时泄凭证。
 *
 * HUD 的 [PlayerEngine.listener] 会被控制器占用，因此 bind 之后再包一层，
 * 音轨偏好、选集与播完切集等业务逻辑层。
 */
class MoonCastPlayerActivity : AppCompatActivity(), BasePlayerController.Callbacks {

    private lateinit var prefs: PrefsStore
    private lateinit var api: MoonCastApiClient
    private lateinit var launchArgs: PlayerLaunchArgs

    private lateinit var videoContainer: FrameLayout
    private lateinit var hudContainer: FrameLayout

    private var engine: PlayerEngine? = null
    private var engineSwitching = false
    private var recovery = PlaybackRecovery()
    private var pcmFallback = false
    private var detectedDv = false
    private var initialDisplayMode: Int? = null
    private var lastFps = 0f
    private var lastRecovery = ""
    private val stallCheck = PlaybackProgressCheck()
    private val monitorMpv = object : Runnable {
        override fun run() {
            val player = engine
            if (player == null || player.kernel != PlayerKernel.MPV || !playerStarted ||
                !player.expectsProgress() || currentStreamUrl.isBlank()) {
                stallCheck.reset()
            } else if (stallCheck.stalled(android.os.SystemClock.elapsedRealtime(), player.getCurrentPositionMs())) {
                player.listener?.onPlayerError("播放长时间未推进，请检查网络或手动选择画质", PlaybackFault.SOURCE)
                return
            }
            uiHandler.postDelayed(this, 3000L)
        }
    }

    private fun resetMonitor() {
        uiHandler.removeCallbacks(monitorMpv)
        stallCheck.reset()
        if (BuildConfig.IS_TV && playerStarted && engine?.kernel == PlayerKernel.MPV)
            uiHandler.postDelayed(monitorMpv, 3000L)
    }

    @Suppress("DEPRECATION")
    private fun matchDisplay(fps: Float) {
        if (!BuildConfig.IS_TV || !playerStarted || !prefs.tvMatchFrameRate ||
            fps <= 0 || fps == lastFps || !fps.isFinite()) return
        lastFps = fps
        val display = windowManager.defaultDisplay
        val current = display.mode
        val modes = display.supportedModes.filter {
            it.physicalWidth == current.physicalWidth && it.physicalHeight == current.physicalHeight
        }
        val rate = TvPlaybackPolicy.matchRate(fps, current.refreshRate, modes.map { it.refreshRate }) ?: return
        val target = modes.firstOrNull { it.refreshRate == rate } ?: return
        val params = window.attributes
        if (initialDisplayMode == null) initialDisplayMode = params.preferredDisplayModeId
        params.preferredDisplayModeId = target.modeId
        window.attributes = params
    }

    private fun restoreDisplay() {
        lastFps = 0f
        val previous = initialDisplayMode ?: return
        window.attributes = window.attributes.apply { preferredDisplayModeId = previous }
        initialDisplayMode = null
    }
    private var hud: BasePlayerController? = null
    private var tvHud: TvVodController? = null
    private val caster by lazy { DlnaCastHelper(this) }

    private var playInfo: PlayInfo? = null
    private var currentFid: String = ""
    private var currentTitle: String = ""
    private var currentEpisodeName: String = ""
    private var currentIndex: Int = 0
    private var currentStreamUrl: String = ""
    private var currentQualityKey: String = "original"
    private var currentDirectHeaders: Map<String, String> = emptyMap()
    private var playViaLocalProxy: Boolean = false
    private var retriedCurrentStream = false
    private var sourceRefreshJob: Job? = null
    private var sourceRefreshAttempts = 0
    private var sourceRefreshPosition = 0L
    private var decoderFallbackToMpvTried = false
    private var decoderFallbackToSoftTried = false
    private var pendingSeekMs: Long = 0L
    private var appliedAutoAudioPref = false
    private var appliedAutoSubPref = false
    private var subtitleBindingLoaded = false
    private var subtitleMemoryOff = false
    private var subtitleFromSavedMemory = false
    private var subtitlePreferredFid: String? = null
    private var subtitlePreferredName: String? = null
    private var pendingSelectTrack: TrackItem? = null

    private val cloudSubs = mutableListOf<CloudSubtitle>()
    private val externalSubs = mutableListOf<ExternalSubSource>()
    private var currentTracks: List<TrackItem> = emptyList()

    private val uiHandler = Handler(Looper.getMainLooper())

    private var historyJob: Job? = null
    private var heartbeatJob: Job? = null
    private var episodeLoadJob: Job? = null
    private var streamLoadJob: Job? = null
    private var episodeLoadGen: Long = 0L
    private var episodeStartMs = 0L
    private var sourceReadyMs = -1L
    private var prepareMs = -1L
    private var bufferingMotion = false
    private var lastDanmakuPlaying = false
    private var nextSourceJob: Job? = null
    private var nextSource: PlayInfo? = null
    private var nextFid = ""
    private var nextSourceAt = 0L
    private var streamLoadGen: Long = 0L
    private var switchToast: Toast? = null
    private var historySavedOnExit: Boolean = false
    private var dvAutoSwitched = false
    private val episodeList = mutableListOf<PlayerEpisodeArg>()
    private var activeSessionId: String = ""
    private var previewDestroyedSent: Boolean = false
    private var exitInProgress: Boolean = false
    private var danmakuOverlay: DanmakuOverlayView? = null
    private var danmakuJob: Job? = null
    private var danmakuTitle = ""
    private var danmakuFile = ""
    private var danmakuResolvedFile = ""
    private var danmakuLoaded = false
    private var danmakuGeneration = 0L
    private var episodeStreamStarted = false
    private var danmakuNoticeIssued = false
    private var danmakuPendingNotice: String? = null
    private var playerStarted = false

    override fun onSeekCommitted(targetMs: Long) {
        if (!prefs.danmakuEnabled) return
        danmakuOverlay?.notifySeek(targetMs / 1000.0)
        syncDanmakuTick()
    }

    private fun syncDanmakuTick() {
        uiHandler.removeCallbacks(danmakuTick)
        if (playerStarted && prefs.danmakuEnabled && danmakuOverlay != null) uiHandler.post(danmakuTick)
    }

    override fun onStart() {
        super.onStart()
        playerStarted = true
        scheduleSkip()
        resetMonitor()
        if (BuildConfig.IS_TV) engine?.getMediaInfo()?.let { matchDisplay(it.frameRate) }
        tvHud?.setHostStarted(true)
        syncDanmakuTick()
    }

    override fun onStop() {
        playerStarted = false
        uiHandler.removeCallbacks(skipTick)
        clearNextSource()
        danmakuOverlay?.setPlayback((engine?.getCurrentPositionMs() ?: 0L) / 1000.0, true)
        resetMonitor()
        restoreDisplay()
        uiHandler.removeCallbacks(danmakuTick)
        tvHud?.cancelKeySeek()
        tvHud?.setHostStarted(false)
        super.onStop()
    }

    private val danmakuTick = object : Runnable {
        override fun run() {
            val overlay = danmakuOverlay ?: return
            val eng = engine
            if (eng != null) {
                val playing = episodeStreamStarted && eng.isPlaying()
                if (playing && !danmakuNoticeIssued) {
                    danmakuPendingNotice?.let {
                        danmakuNoticeIssued = true
                        danmakuPendingNotice = null
                        overlay.showOpeningNotice(it)
                    }
                }
                val motion = bufferingMotion && eng.expectsProgress() && !playing
                overlay.setPlayback(eng.getCurrentPositionMs() / 1000.0, !playing && !motion, motion, eng.getSpeed())
                if (playerStarted && overlay.awaitingSeek()) {
                    uiHandler.postDelayed(this, 80L)
                } else if (playing && playerStarted && overlay.hasTimeline()) {
                    uiHandler.postDelayed(this, overlay.sampleDelayMs(eng.getSpeed()))
                }
            }
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            window.colorMode = ActivityInfo.COLOR_MODE_HDR
        }
        window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
            window.attributes.layoutInDisplayCutoutMode =
                WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_SHORT_EDGES
        }
        enterImmersiveMode()

        prefs = PrefsStore(this)
        api = MoonCastApiClient(prefs)

        @Suppress("DEPRECATION")
        launchArgs = (intent.getSerializableExtra(EXTRA_ARGS) as? PlayerLaunchArgs)
            ?: PlayerLaunchArgs(
                fid = intent.getStringExtra(EXTRA_FID).orEmpty(),
                title = intent.getStringExtra(EXTRA_TITLE).orEmpty().ifBlank { "月映播放" }
            )

        currentFid = launchArgs.fid
        currentTitle = launchArgs.title
        episodeList.clear()
        episodeList.addAll(launchArgs.episodes)
        activeSessionId = launchArgs.sessionId
        currentIndex = launchArgs.currentIndex
        currentEpisodeName = episodeList.getOrNull(currentIndex)?.episodeName
            ?: episodeList.getOrNull(currentIndex)?.title.orEmpty()
        pendingSeekMs = (launchArgs.resumeSec * 1000.0).toLong().coerceAtLeast(0L)
        cloudSubs += launchArgs.subtitles
        externalSubs += cloudSubs.map { subToExternal(it) }

        setContentView(R.layout.activity_mooncast_player)
        videoContainer = findViewById(R.id.video_container)
        hudContainer = findViewById(R.id.hud_container)
        danmakuOverlay = findViewById(R.id.danmaku_overlay)
        applyDanmakuOverlayPrefs()

        if (!BuildConfig.IS_TV) inflateHud()
        val hintName = episodeList.getOrNull(currentIndex)?.fileName
            ?: playInfo?.fileName.orEmpty()
        val kernel = selectPlaybackKernel(hintName, launchArgs.title)
        initEngine(kernel)
        // 先启动 TV 内核工作线程，主线程并行构建控制层。
        if (BuildConfig.IS_TV) inflateHud()
        LocalMultiThreadProxy.onSpeed = { bps ->
            runOnUiThread { engine?.listener?.onNetworkSpeed(bps) }
        }
        setupBackHandling()
        loadEpisodeAt(currentIndex, pendingSeekMs, isExplicitSwitch = false)
        shareDirectoryReady = launchArgs.shareDirectoryReady
        backfillShareEpisodesIfNeeded()
        startBackgroundJobs()
    }

    private fun enterImmersiveMode() {
        WindowCompat.setDecorFitsSystemWindows(window, false)
        val controller = WindowInsetsControllerCompat(window, window.decorView)
        controller.systemBarsBehavior =
            WindowInsetsControllerCompat.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
        controller.hide(WindowInsetsCompat.Type.systemBars())
    }

    private fun inflateHud() {
        if (BuildConfig.IS_TV) {
            val tv = TvVodController(this, hudContainer)
            hud = tv
            tvHud = tv
            refreshSkipMarks()
        } else {
            hud = MobileVodController(this, hudContainer)
        }
        hud?.setTitle(displayTitle())
        hud?.setHasPrevNext(hasPrev(), hasNext())
        hud?.setDanmakuLabel(prefs.danmakuEnabled)
    }

    private fun applyWindowColorMode(kernel: PlayerKernel) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            val useHdr = kernel == PlayerKernel.EXO ||
                prefs.colorToneMode == com.mooncast.player.ColorToneMode.CINEMA
            window.colorMode = if (useHdr) {
                ActivityInfo.COLOR_MODE_HDR
            } else {
                ActivityInfo.COLOR_MODE_DEFAULT
            }
        }
    }

    private fun currentConfig(kernel: PlayerKernel): PlayerConfig = PlayerConfig(
        kernel = kernel,
        decodeMode = prefs.decodeMode,
        aspectMode = prefs.aspectMode,
        speed = prefs.playbackSpeed,
        hdmiPassthrough = prefs.hdmiPassthrough && !pcmFallback,
        tvPlayback = BuildConfig.IS_TV,
        subtitleTextSizeSp = prefs.subtitleTextSizeSp,
        subtitleOffsetMs = prefs.subtitleOffsetMs,
        dolbyVisionPolicy = prefs.dolbyVisionPolicy,
        colorToneMode = prefs.colorToneMode
    )

    private fun selectPlaybackKernel(fileName: String, title: String): PlayerKernel {
        if (BuildConfig.IS_LEGACY_TV) return PlayerKernel.EXO
        if (!DolbyVisionCapability.looksLikeDolbyVision(fileName, title)) {
            return prefs.defaultPlayerKernel
        }
        val caps = DolbyVisionCapability.detect(this)
        return when (prefs.dolbyVisionPolicy) {
            DolbyVisionPolicy.COMPAT_MPV -> PlayerKernel.MPV
            DolbyVisionPolicy.NATIVE_EXO -> PlayerKernel.EXO
            DolbyVisionPolicy.AUTO ->
                if (caps.supportsTrueDolbyVision) PlayerKernel.EXO else PlayerKernel.MPV
        }
    }

    private fun initEngine(requested: PlayerKernel) {
        val target = if (BuildConfig.IS_LEGACY_TV) PlayerKernel.EXO else requested
        if (BuildConfig.IS_TV) {
            if (engineSwitching) return
            persistPlayerPrefs()
            val pos = engine?.getCurrentPositionMs() ?: pendingSeekMs
            val looping = engine?.isLooping() ?: false
            val old = engine
            // 释放旧内核前先停止 HUD 轮询和待提交的遥控跳转。
            if (old != null) tvHud?.release()
            old?.listener = null
            engine = null
            engineSwitching = true
            val config = currentConfig(target)
            releaseTvEngine(old)
            tvEngineWorker.execute {
                val created: PlayerEngine? = if (target == PlayerKernel.MPV) {
                    runCatching { createMpvEngine(this, config) }.getOrNull()?.takeIf { it.isAvailable }
                } else {
                    null
                }
                runOnUiThread { finishTvEngineInit(target, config, created, pos, looping) }
            }
            return
        }

        persistPlayerPrefs()
        val pos = engine?.getCurrentPositionMs() ?: pendingSeekMs
        val looping = engine?.isLooping() ?: false
        // 切内核只重建引擎，HUD XML 只 inflate 一次；release HUD 会拆掉手势与电量广播。
        engine?.listener = null
        engine?.release()
        engine = null

        val config = currentConfig(target)
        val created: PlayerEngine = when (target) {
            PlayerKernel.MPV -> {
                val mpv = createMpvEngine(this, config)
                if (mpv != null && mpv.isAvailable) {
                    mpv
                } else {
                    Toast.makeText(this, R.string.player_mpv_fallback, Toast.LENGTH_SHORT).show()
                    ExoEngine(this, config.copy(kernel = PlayerKernel.EXO))
                }
            }
            PlayerKernel.EXO -> ExoEngine(this, config)
        }
        bindCreatedEngine(created, pos, looping)
    }

    private fun releaseTvEngine(old: PlayerEngine?) {
        if (old == null) return
        old.listener = null
        old.onRequestMpvFallback = null
        if (old.kernel == PlayerKernel.EXO) {
            old.release()
        } else {
            // Only native MPV teardown may run off the UI thread. Queue it before the next create.
            old.detachView()
            tvEngineWorker.execute {
                runCatching { old.release() }.onFailure { DiagnosticLog.e("play", "MPV release failed", it) }
            }
        }
    }

    private fun finishTvEngineInit(
        target: PlayerKernel,
        config: PlayerConfig,
        prepared: PlayerEngine?,
        pos: Long,
        looping: Boolean
    ) {
        engineSwitching = false
        if (isFinishing || isDestroyed) {
            releaseTvEngine(prepared)
            return
        }
        val created: PlayerEngine = prepared ?: run {
            if (target == PlayerKernel.MPV) {
                Toast.makeText(this, R.string.player_mpv_fallback, Toast.LENGTH_SHORT).show()
            }
            ExoEngine(this, config.copy(kernel = PlayerKernel.EXO))
        }
        bindCreatedEngine(created, pos, looping)
    }

    private fun bindCreatedEngine(created: PlayerEngine, pos: Long, looping: Boolean) {
        created.onRequestMpvFallback = {
            if (created === engine && !BuildConfig.IS_LEGACY_TV && !dvAutoSwitched && prefs.dolbyVisionPolicy == DolbyVisionPolicy.AUTO) {
                detectedDv = true
                dvAutoSwitched = true
                Toast.makeText(
                    this,
                    "已自动切换至杜比视界色彩映射引擎",
                    Toast.LENGTH_SHORT
                ).show()
                initEngine(PlayerKernel.MPV)
            }
        }
        created.attachView(videoContainer)
        created.setSpeed(prefs.playbackSpeed)
        created.setAspect(prefs.aspectMode)
        created.setDecodeMode(prefs.decodeMode)
        created.setSubtitleOffsetMs(prefs.subtitleOffsetMs)
        if (BuildConfig.IS_TV) created.setAudioDelayMs(prefs.tvAudioDelayMs)
        created.setSubtitleTextSizeSp(prefs.subtitleTextSizeSp)
        created.setHdmiPassthrough(prefs.hdmiPassthrough && !pcmFallback)
        created.setLooping(looping)
        engine = created
        appliedAutoAudioPref = false
        appliedAutoSubPref = false
        applyWindowColorMode(created.kernel)
        hud?.bind(created, this)
        wrapEngineListener(created)
        hud?.setTitle(displayTitle())
        hud?.setHasPrevNext(hasPrev(), hasNext())
        if (currentStreamUrl.isNotEmpty()) {
            loadCurrentStream(pos)
        }
    }

    /**
     * HUD bind 会占用 [PlayerEngine.listener]，这里再包一层，业务事件才不会丢。
     */
    private fun wrapEngineListener(created: PlayerEngine) {
        val hudListener = created.listener
        created.listener = object : PlayerEngineListener {
            override fun onPlaybackStateChanged(isPlaying: Boolean, isBuffering: Boolean) {
                if (created !== engine) return
                hudListener?.onPlaybackStateChanged(isPlaying, isBuffering)
                val moving = episodeStreamStarted && isBuffering && created.expectsProgress()
                if (lastDanmakuPlaying != isPlaying || moving != bufferingMotion) {
                    lastDanmakuPlaying = isPlaying
                    bufferingMotion = moving
                    syncDanmakuTick()
                    scheduleSkip()
                }
            }

            override fun onTracksChanged(tracks: List<TrackItem>) {
                if (created !== engine) return
                hudListener?.onTracksChanged(tracks)
                currentTracks = tracks
                pendingSelectTrack?.let { pending ->
                    if (tracks.none { it.kind == pending.kind }) return@let
                    pendingSelectTrack = null
                    val match = if (pending.kind == TrackKind.AUDIO) {
                        AudioTrackPolicy.matchRemembered(tracks.filter { it.supported }, AudioTrackPolicy.remember(pending),
                            AudioOutputDetector.detect(this@MoonCastPlayerActivity, prefs.hdmiPassthrough && !pcmFallback))
                    } else tracks.firstOrNull {
                        it.kind == pending.kind && (it.id == pending.id || it.displayName == pending.displayName)
                    }
                    if (match != null) {
                        if (pending.kind == TrackKind.AUDIO) appliedAutoAudioPref = true
                        if (!match.selected) created.selectTrack(match)
                    }
                }
                maybeApplyAudioPreference(tracks)
                maybeApplySubtitlePreference(tracks)
            }

            override fun onPlayerError(message: String, fault: PlaybackFault) {
                if (!BuildConfig.IS_TV) return onPlayerError(message)
                // Leave Media3 event dispatch before rebuilding or releasing the player.
                val generation = streamLoadGen
                uiHandler.post {
                    if (engine !== created || isDestroyed || isFinishing || generation != streamLoadGen) return@post
                    if (fault == PlaybackFault.SOURCE && refreshCurrentSource(created.getCurrentPositionMs())) return@post
                    if (!recoverTvPlayback(created, fault)) {
                        DiagnosticLog.w("play", "TV recovery exhausted: $fault")
                        val reason = when (fault) {
                            PlaybackFault.VIDEO -> "当前画质无法解码"
                            PlaybackFault.AUDIO -> "当前音轨无法输出"
                            else -> "当前片源播放失败"
                        }
                        val hint = if (playInfo?.transcodes.orEmpty().isNotEmpty())
                            "$reason，已保留画质。可在「画质」中手动选择" else "$reason，请重试"
                        hudListener?.onPlayerError(hint)
                        Toast.makeText(this@MoonCastPlayerActivity, hint, Toast.LENGTH_LONG).show()
                    }
                }
            }

            override fun onPlayerError(message: String) {
                if (BuildConfig.IS_TV) return onPlayerError(message, PlaybackFault.OTHER)
                hudListener?.onPlayerError(message)
                DiagnosticLog.e("play", "player error q=$currentQualityKey ${DiagnosticLog.redact(currentStreamUrl)} $message")
                val decoderFailure = isDecoderFailure(message)
                if (decoderFailure) {
                    val kernel = engine?.kernel
                    if (!BuildConfig.IS_LEGACY_TV && kernel == PlayerKernel.EXO && !decoderFallbackToMpvTried) {
                        decoderFallbackToMpvTried = true
                        DiagnosticLog.w("play", "EXO decoder failed, auto switching to MPV: $message")
                        Toast.makeText(
                            this@MoonCastPlayerActivity,
                            "硬解不兼容，已自动切换 MPV 播放",
                            Toast.LENGTH_SHORT
                        ).show()
                        initEngine(PlayerKernel.MPV)
                        return
                    }
                    if (kernel == PlayerKernel.MPV &&
                        engine?.getDecodeMode() == DecodeMode.HARDWARE &&
                        !decoderFallbackToSoftTried
                    ) {
                        decoderFallbackToSoftTried = true
                        DiagnosticLog.w("play", "MPV hwdec failed, auto switching to software decode: $message")
                        Toast.makeText(
                            this@MoonCastPlayerActivity,
                            "硬解异常，已自动切换软解播放",
                            Toast.LENGTH_SHORT
                        ).show()
                        // 仅对当前播放会话临时降级软解，严禁覆写全局 prefs.decodeMode 污染后续影片
                        engine?.setDecodeMode(DecodeMode.SOFTWARE)
                        return
                    }
                }
                val file = playInfo?.fileName.orEmpty()
                if (!BuildConfig.IS_LEGACY_TV && !dvAutoSwitched &&
                    engine?.kernel == PlayerKernel.EXO &&
                    prefs.dolbyVisionPolicy == DolbyVisionPolicy.AUTO &&
                    DolbyVisionCapability.looksLikeDolbyVision(file, launchArgs.title)
                ) {
                    dvAutoSwitched = true
                    Toast.makeText(
                        this@MoonCastPlayerActivity,
                        "已自动切换至杜比视界色彩映射引擎",
                        Toast.LENGTH_SHORT
                    ).show()
                    initEngine(PlayerKernel.MPV)
                    return
                }
                if (!decoderFailure && currentStreamUrl.isNotBlank()) {
                    val pos = engine?.getCurrentPositionMs() ?: pendingSeekMs
                    if (refreshCurrentSource(pos)) return
                    if (!retriedCurrentStream) {
                        retriedCurrentStream = true
                        loadCurrentStream(pos)
                        return
                    }
                }
                Toast.makeText(this@MoonCastPlayerActivity, message, Toast.LENGTH_LONG).show()
            }

            override fun onPlaybackEnded() {
                if (created !== engine || (BuildConfig.IS_TV && !episodeStreamStarted)) return
                hudListener?.onPlaybackEnded()
                playNextOrStay()
            }

            override fun onVideoSizeChanged(size: VideoSizeInfo) {
                hudListener?.onVideoSizeChanged(size)
            }

            override fun onMediaInfo(info: MediaInfoSnapshot) {
                if (created === engine) matchDisplay(info.frameRate)
                hudListener?.onMediaInfo(info)
            }

            override fun onNetworkSpeed(bytesPerSec: Long) {
                hudListener?.onNetworkSpeed(bytesPerSec)
            }
        }
    }

    private var shareDirectoryJob: Job? = null
    private var shareDirectoryReady = false

    private fun backfillShareEpisodesIfNeeded() {
        if (launchArgs.mode != "preview" || launchArgs.shareUrl.isBlank() || launchArgs.cachedOnly || shareDirectoryReady || shareDirectoryJob?.isActive == true) return
        shareDirectoryJob = lifecycleScope.launch {
            val videos = runCatching { api.inspectShare(launchArgs.shareUrl, launchArgs.sharePwd, timeoutSeconds = 60L) }
                .onFailure { if (it is CancellationException) throw it }
                .getOrNull().orEmpty().filter { it.isVideo && it.fid.isNotBlank() }
            if (videos.isEmpty()) return@launch

            // A pending episode switch owns the list indices until it completes.
            while (episodeLoadJob?.isActive == true) {
                episodeLoadJob?.join()
            }
            if (!isActive || isFinishing || isDestroyed) return@launch
            val previous = episodeList.toList()
            val activeFid = currentFid.ifBlank { launchArgs.fid }
            val active = previous.getOrNull(currentIndex)?.takeIf { it.fid == activeFid }
                ?: previous.firstOrNull { it.fid.isNotBlank() && it.fid == activeFid }
            val names = listOfNotNull(active?.fileName, playInfo?.fileName, currentEpisodeName).filter { it.isNotBlank() }
            val activeShareFid = active?.shareFid.orEmpty()
            val matched = videos.firstOrNull { activeShareFid.isNotBlank() && it.fid == activeShareFid }
                ?: names.firstNotNullOfOrNull { name -> videos.singleOrNull { it.fileName.equals(name, ignoreCase = true) } }
                ?: names.firstNotNullOfOrNull { name ->
                    val normalized = normalizeEpisodeName(name)
                    videos.singleOrNull { normalized.isNotBlank() && normalizeEpisodeName(it.fileName) == normalized }
                }
                ?: return@launch // never guess another season/version from the first file
            val dir = matched.relPath.substringBeforeLast('/', "")
            val chosen = videos.filter { it.relPath.substringBeforeLast('/', "") == dir }.distinctBy { it.fid }
            val rebuilt = chosen.map { sf ->
                val existing = previous.singleOrNull { it.shareFid.isNotBlank() && it.shareFid == sf.fid }
                    ?: previous.singleOrNull { it.shareFid.isBlank() && it.fileName.equals(sf.fileName, ignoreCase = true) }
                        ?.takeIf { chosen.count { other -> other.fileName.equals(sf.fileName, ignoreCase = true) } == 1 }
                PlayerEpisodeArg(
                    fid = if (sf.fid == matched.fid) activeFid else existing?.fid?.takeIf { it != activeFid }.orEmpty(),
                    title = sf.fileName,
                    fileName = sf.fileName,
                    episodeName = sf.fileName,
                    shareFid = sf.fid
                )
            }.toMutableList()
            // Retain saved files that disappeared from the share, without mixing in
            // unsaved entries from a different folder.
            for (saved in previous) {
                if (saved.fid.isBlank() || saved.fid == activeFid) continue
                if (rebuilt.none { it.fid == saved.fid || (saved.shareFid.isNotBlank() && it.shareFid == saved.shareFid) }) {
                    rebuilt.add(saved)
                }
            }
            val selected = rebuilt.indexOfFirst { it.shareFid == matched.fid }
            if (selected < 0) return@launch
            episodeList.clear()
            episodeList.addAll(rebuilt)
            currentIndex = selected
            shareDirectoryReady = true
            calibrateEpisodeSelection(playInfo, selected, isExplicitSwitch = false)
            clearNextSource()
            scheduleSkip()
        }
    }

    private fun stripEpisodeDecoration(raw: String): String {
        var s = raw.trim().replace(Regex("""^P\d+\s*·\s*""", RegexOption.IGNORE_CASE), "")
        val dotIdx = s.lastIndexOf('.')
        if (dotIdx > 0 && s.length - dotIdx <= 6) {
            val ext = s.substring(dotIdx + 1).lowercase()
            if (ext in VIDEO_EXTENSIONS) {
                s = s.substring(0, dotIdx)
            }
        }
        return s.trim()
    }

    private fun normalizeEpisodeName(raw: String): String =
        stripEpisodeDecoration(raw).replace(Regex("""[\s._-]+"""), "").lowercase()

    private fun episodeMatchesName(ep: PlayerEpisodeArg, targetRaw: String, level: Int): Boolean {
        val candidates = listOf(ep.fileName, ep.episodeName, ep.title).filter { it.isNotBlank() }
        if (candidates.isEmpty() || targetRaw.isBlank()) return false
        return when (level) {
            0 -> candidates.any { it.trim().equals(targetRaw.trim(), ignoreCase = true) }
            1 -> {
                val targetStripped = stripEpisodeDecoration(targetRaw)
                targetStripped.isNotBlank() && candidates.any {
                    stripEpisodeDecoration(it).equals(targetStripped, ignoreCase = true)
                }
            }
            else -> {
                val targetNorm = normalizeEpisodeName(targetRaw)
                targetNorm.isNotBlank() && candidates.any { normalizeEpisodeName(it) == targetNorm }
            }
        }
    }

    private fun calibrateEpisodeSelection(
        info: PlayInfo?,
        targetIndex: Int = currentIndex,
        isExplicitSwitch: Boolean = false
    ) {
        val resolvedFid = info?.fileId?.takeIf { it.isNotBlank() }
        if (resolvedFid != null) {
            currentFid = resolvedFid
        }
        val playFileName = info?.fileName?.trim().orEmpty()
        if (episodeList.isEmpty()) {
            if (currentEpisodeName.isBlank() && playFileName.isNotBlank()) {
                currentEpisodeName = playFileName
                hud?.setTitle(displayTitle())
            }
            return
        }

        val activeFid = currentFid.ifBlank { launchArgs.fid }
        if (isExplicitSwitch && targetIndex in episodeList.indices) {
            currentIndex = targetIndex
            if (info != null && activeFid.isNotBlank() && episodeList[targetIndex].fid != activeFid) {
                episodeList[targetIndex] = episodeList[targetIndex].copy(fid = activeFid)
            }
            val targetEp = episodeList[targetIndex]
            currentEpisodeName = targetEp.episodeName
                .ifBlank { targetEp.title }
                .ifBlank { playFileName }
            hud?.setTitle(displayTitle())
            hud?.setHasPrevNext(hasPrev(), hasNext())
            return
        }

        var matchedIdx = -1

        if (activeFid.isNotBlank()) {
            if (targetIndex in episodeList.indices && episodeList[targetIndex].fid == activeFid) {
                matchedIdx = targetIndex
            } else {
                matchedIdx = episodeList.indexOfFirst { it.fid.isNotBlank() && it.fid == activeFid }
            }
        }

        val matchTargetName = playFileName.ifBlank { currentEpisodeName }
        if (matchedIdx < 0 && matchTargetName.isNotBlank()) {
            for (level in 0..2) {
                if (targetIndex in episodeList.indices && episodeMatchesName(episodeList[targetIndex], matchTargetName, level)) {
                    matchedIdx = targetIndex
                    break
                }
                val found = episodeList.indexOfFirst { episodeMatchesName(it, matchTargetName, level) }
                if (found >= 0) {
                    matchedIdx = found
                    break
                }
            }
        }

        if (matchedIdx >= 0) {
            currentIndex = matchedIdx
            if (info != null && activeFid.isNotBlank() && episodeList[matchedIdx].fid != activeFid) {
                episodeList[matchedIdx] = episodeList[matchedIdx].copy(fid = activeFid)
            }
            val matchedEp = episodeList[matchedIdx]
            currentEpisodeName = matchedEp.episodeName
                .ifBlank { matchedEp.title }
                .ifBlank { playFileName }
        } else if (playFileName.isNotBlank() && currentEpisodeName.isBlank()) {
            currentEpisodeName = playFileName
        }

        hud?.setTitle(displayTitle())
        hud?.setHasPrevNext(hasPrev(), hasNext())
    }

    private fun loadEpisodeAt(
        index: Int,
        startPositionMs: Long,
        isExplicitSwitch: Boolean = false
    ) {
        tvHud?.cancelKeySeek()
        val previousIndex = currentIndex
        val previousFid = currentFid
        val ep = episodeList.getOrNull(index)
        if (isExplicitSwitch && ep == null) {
            Toast.makeText(this, R.string.player_missing_fid, Toast.LENGTH_LONG).show()
            return
        }

        val plan = buildEpisodeSwitchPlan(
            mode = launchArgs.mode,
            ep = ep,
            index = index,
            previousIndex = previousIndex,
            previousFid = previousFid,
            launchFid = launchArgs.fid,
            isExplicitSwitch = isExplicitSwitch
        )
        if (plan.rawFid.isBlank() && plan.effectiveShareFid.isBlank()) {
            Toast.makeText(this, R.string.player_missing_fid, Toast.LENGTH_LONG).show()
            return
        }

        episodeLoadJob?.cancel()
        streamLoadJob?.cancel()
        sourceRefreshJob?.cancel()
        sourceRefreshJob = null
        sourceRefreshAttempts = 0
        sourceRefreshPosition = startPositionMs
        val gen = ++episodeLoadGen
        episodeStartMs = android.os.SystemClock.elapsedRealtime()
        sourceReadyMs = -1L
        prepareMs = -1L
        val warmed = nextSource?.takeIf {
            plan.rawFid == nextFid && episodeStartMs - nextSourceAt in 0L..60_000L
        }
        clearNextSource()
        currentTracks = emptyList()
        ++streamLoadGen

        val targetEpName = ep?.episodeName
            ?.ifBlank { ep.title }
            ?.ifBlank { ep.fileName }
            .orEmpty()
        val epFileName = ep?.fileName
            ?.ifBlank { ep.episodeName.ifBlank { ep.title } }
            ?: targetEpName.ifBlank { currentEpisodeName }

        if (index in episodeList.indices) {
            currentIndex = index
        }
        if (targetEpName.isNotBlank()) {
            currentEpisodeName = targetEpName
        }
        currentFid = plan.initialCurrentFid
        resumeAfterQualityChoice = false
        lastRecovery = ""
        detectedDv = false
        recovery = PlaybackRecovery()
        dvAutoSwitched = false
        pendingSelectTrack = null
        appliedAutoAudioPref = false
        appliedAutoSubPref = false
        subtitleBindingLoaded = false
        retriedCurrentStream = false
        decoderFallbackToMpvTried = false
        decoderFallbackToSoftTried = false
        pendingSeekMs = startPositionMs
        hud?.setTitle(displayTitle())
        hud?.setHasPrevNext(hasPrev(), hasNext())
        if (isExplicitSwitch && targetEpName.isNotBlank()) {
            switchToast?.cancel()
            switchToast = Toast.makeText(this, "正在切换至 $targetEpName", Toast.LENGTH_SHORT).also {
                it.show()
            }
        }

        introChecked = false
        outroChecked = false
        if (BuildConfig.IS_TV) refreshSkipMarks()
        uiHandler.removeCallbacks(skipTick)
        resetDanmakuEpisode(launchArgs.title.ifBlank { currentTitle },
            ep?.fileName?.takeIf { it.isNotBlank() }
                ?: if (!isExplicitSwitch) playInfo?.fileName.orEmpty() else "")

        DiagnosticLog.i(
            "play",
            "loadEpisodeAt gen=$gen mode=${launchArgs.mode} explicit=$isExplicitSwitch " +
                "prevIdx=$previousIndex targetIdx=$index title=$targetEpName file=$epFileName " +
                "rawFid=${plan.rawFid} prevFid=$previousFid shareFid=${plan.shareFid} " +
                "forceShareSwitch=${plan.forceShareSwitch}"
        )

        episodeLoadJob = lifecycleScope.launch {
            // External tracks must be present when the engine builds its media item.
            val librarySubs = if (BuildConfig.IS_TV && launchArgs.mediaItemId > 0L &&
                externalSubs.none { it.url.contains("/stream/subtitle/") }) async {
                runCatching { api.getLibrarySubtitles(launchArgs.mediaItemId) }
                    .onFailure { if (it is CancellationException) throw it }
                    .getOrNull()
            } else null
            val result = runCatching {
                var info: PlayInfo? = null
                if (!plan.forceShareSwitch && plan.rawFid.isNotBlank()) {
                    info = warmed ?: runCatching { api.resolvePlay(plan.rawFid) }
                        .onFailure { if (it is CancellationException) throw it }
                        .getOrNull()
                }
                if (gen != episodeLoadGen) return@runCatching null

                if (info == null && launchArgs.cachedOnly) throw IllegalStateException("已转存文件不可用，请返回重新选择片源")
                if (info == null && plan.effectiveShareFid.isNotBlank()) {
                    val rebuildPreview: suspend () -> com.mooncast.app.api.PreparePreviewResult = {
                        api.preparePreview(
                            shareUrl = launchArgs.shareUrl,
                            sharePwd = launchArgs.sharePwd,
                            titleHint = launchArgs.title,
                            mediaType = if (episodeList.size > 1) "tv" else "movie",
                            fileIds = listOf(plan.effectiveShareFid),
                            timeoutSeconds = 90L
                        )
                    }
                    val prep = if (activeSessionId.isNotBlank()) {
                        runCatching {
                            api.switchShareFile(
                                activeSessionId,
                                plan.effectiveShareFid,
                                epFileName,
                                timeoutSeconds = 60L
                            )
                        }.getOrElse { switchErr ->
                            if (switchErr is CancellationException) throw switchErr
                            if (launchArgs.shareUrl.isNotBlank()) {
                                DiagnosticLog.w(
                                    "play",
                                    "switchShareFile failed, rebuilding preview session: ${switchErr.message}"
                                )
                                rebuildPreview()
                            } else {
                                throw switchErr
                            }
                        }
                    } else if (launchArgs.shareUrl.isNotBlank()) {
                        rebuildPreview()
                    } else {
                        throw IllegalStateException("预览会话已过期，请从列表重新打开")
                    }
                    if (gen != episodeLoadGen) return@runCatching null

                    if (prep.sessionId.isNotBlank()) {
                        activeSessionId = prep.sessionId
                    }
                    val realFid = prep.play.fileId.ifBlank { prep.primaryFid }
                    if (realFid.isNotBlank()) {
                        currentFid = realFid
                        if (index in episodeList.indices) {
                            episodeList[index] = episodeList[index].copy(
                                fid = realFid,
                                shareFid = episodeList[index].shareFid.ifBlank { plan.effectiveShareFid }
                            )
                        }
                    }
                    if (isExplicitSwitch && prep.subtitles.isNotEmpty()) {
                        cloudSubs.clear()
                        cloudSubs.addAll(prep.subtitles)
                        externalSubs.clear()
                        externalSubs.addAll(cloudSubs.map { subToExternal(it) })
                    } else {
                        prep.subtitles.forEach { sub ->
                            val extSub = subToExternal(sub)
                            if (cloudSubs.none { it.fid == sub.fid && it.url == sub.url } &&
                                externalSubs.none { it.url == extSub.url }
                            ) {
                                cloudSubs += sub
                                externalSubs += extSub
                            }
                        }
                    }
                    info = prep.play
                    val prepHasStream = !info.original?.url.isNullOrBlank() ||
                        !info.original?.stream302Url.isNullOrBlank() ||
                        !info.original?.directUrl.isNullOrBlank() || info.transcodes.isNotEmpty()
                    if (!prepHasStream && realFid.isNotBlank()) {
                        info = api.resolvePlay(realFid)
                    }
                }
                if (gen != episodeLoadGen) return@runCatching null

                val resolvedInfo = info ?: if (!plan.forceShareSwitch && plan.rawFid.isNotBlank()) {
                    api.resolvePlay(plan.rawFid)
                } else {
                    throw IllegalStateException("未找到可用剧集播放流")
                }
                sourceReadyMs = android.os.SystemClock.elapsedRealtime() - episodeStartMs
                if (launchArgs.mediaItemId > 0L &&
                    externalSubs.none { it.url.contains("/stream/subtitle/") }
                ) {
                    val subs = if (librarySubs != null) librarySubs.await() else {
                        runCatching { api.getLibrarySubtitles(launchArgs.mediaItemId) }
                            .onFailure { if (it is CancellationException) throw it }
                            .getOrNull()
                    }
                    if (gen != episodeLoadGen) return@runCatching null
                    subs?.forEach { sub ->
                            if (cloudSubs.none { it.fid == sub.fid && it.fileName == sub.fileName }) {
                                cloudSubs += sub
                            }
                            externalSubs += subToExternal(sub)
                        }
                }
                resolvedInfo
            }
            librarySubs?.cancel()

            if (gen != episodeLoadGen) return@launch
            result.onSuccess { info ->
                if (info == null || gen != episodeLoadGen) return@onSuccess
                playInfo = info
                calibrateEpisodeSelection(info, index, isExplicitSwitch)
                // Start early with a known file; use the resolved filename when the initial hint was missing.
                danmakuResolvedFile = info.fileName.ifBlank { epFileName.ifBlank { danmakuTitle } }
                if (danmakuFile.isBlank() || (!danmakuLoaded && danmakuJob?.isActive != true &&
                        danmakuFile != danmakuResolvedFile)) {
                    danmakuPendingNotice = null
                    danmakuFile = danmakuResolvedFile
                    startDanmakuLoad()
                }
                DiagnosticLog.i(
                    "play",
                    "resolvePlay gen=$gen targetIdx=$index currentIdx=$currentIndex fid=$currentFid " +
                        "targetTitle=$targetEpName targetShareFid=${plan.effectiveShareFid} " +
                        "resolvedFile=${info.fileName} size=${info.fileSize} " +
                        "orig=${info.original?.stream302Url?.isNotBlank()} tc=${info.transcodes.size} " +
                        "rec=${info.recommendedMode}/${info.recommendedResolution}"
                )
                val origDirect = info.original?.directUrl?.takeIf { it.startsWith("http") }.orEmpty()
                val origUrl = origDirect.ifBlank {
                    info.original?.stream302Url?.takeIf { it.isNotBlank() }
                        ?: info.original?.url.orEmpty()
                }
                if (BuildConfig.IS_TV && origUrl.isBlank()) {
                engine?.pause()
                currentStreamUrl = ""
                currentQualityKey = ""
                if (info.transcodes.any { pickTranscodeUrl(it).isNotBlank() }) {
                    Toast.makeText(this@MoonCastPlayerActivity, "暂无原画，请手动选择画质", Toast.LENGTH_LONG).show()
                    showQualityPicker()
                } else {
                    Toast.makeText(this@MoonCastPlayerActivity, "暂无可播放的片源", Toast.LENGTH_LONG).show()
                }
                return@onSuccess
            }
            val fallbackTc = info.transcodes.firstOrNull()?.let { pickTranscodeUrl(it) }.orEmpty()
                val prefQuality = if (!BuildConfig.IS_TV) prefs.defaultQuality else "original"
                val preferredTc = if (prefQuality == "4k" || prefQuality == "1080p") {
                    val needle = if (prefQuality == "4k") "4k" else "1080"
                    info.transcodes.firstOrNull { tc ->
                        pickTranscodeUrl(tc).isNotBlank() &&
                            (tc.resolution.contains(needle, ignoreCase = true) ||
                                tc.label.contains(needle, ignoreCase = true))
                    }
                } else {
                    null
                }
                val (chosenUrl, chosenQualityKey) = if (preferredTc != null) {
                    pickTranscodeUrl(preferredTc) to preferredTc.resolution
                } else if (origUrl.isNotBlank()) {
                    origUrl to "original"
                } else {
                    fallbackTc to (info.transcodes.firstOrNull()?.resolution ?: "transcode")
                }
                if (chosenUrl.isBlank()) {
                    DiagnosticLog.e("play", "no playable url in PlayInfo")
                    Toast.makeText(this@MoonCastPlayerActivity, "未找到可用播放流", Toast.LENGTH_LONG).show()
                    return@onSuccess
                }
                currentQualityKey = chosenQualityKey
                applyStreamSource(chosenUrl, currentQualityKey, info)
                loadCurrentStream(startPositionMs)
            }.onFailure { err ->
                if (err is CancellationException || gen != episodeLoadGen) return@onFailure
                DiagnosticLog.e("play", "loadEpisodeAt failed gen=$gen targetIdx=$index", err)
                Toast.makeText(
                    this@MoonCastPlayerActivity,
                    err.message ?: "解析播放流失败",
                    Toast.LENGTH_LONG
                ).show()
            }
        }
    }

    private fun applyStreamSource(url: String, qualityKey: String, info: PlayInfo? = playInfo) {
        currentStreamUrl = url
        currentQualityKey = qualityKey
        if (qualityKey == "original") {
            currentDirectHeaders = info?.original?.directHeaders ?: emptyMap()
            // 115 CDN URLs are UA-bound and can have different Range behavior.
            // Let Exo/MPV fetch the original directly instead of the Quark chunk proxy.
            playViaLocalProxy = !is115Original(info)
        } else {
            currentDirectHeaders = emptyMap()
            playViaLocalProxy = !StreamRedirectResolver.looksLikeHls(url)
        }
    }

    private fun is115Original(info: PlayInfo? = playInfo): Boolean {
        val fid = info?.fileId?.trim().orEmpty()
        return fid.length in 5..24 && fid.all { it in '0'..'9' }
    }

    // Re-resolve signed playback URLs, preserving quality and playback position.
    // Media continues to use the existing direct CDN/local client path.
    private fun refreshCurrentSource(positionMs: Long, manual: Boolean = false): Boolean {
        val fid = currentFid.ifBlank { launchArgs.fid }
        if (fid.isBlank()) return false
        val generation = streamLoadGen
        val quality = currentQualityKey
        if (sourceRefreshJob?.isActive == true) return true
        if (manual || positionMs - sourceRefreshPosition >= 30_000L) sourceRefreshAttempts = 0
        if (sourceRefreshAttempts >= 2) return false
        sourceRefreshAttempts++
        sourceRefreshPosition = positionMs
        sourceRefreshJob = lifecycleScope.launch {
            try {
                val info = api.resolvePlay(fid, refresh = true)
                if (generation != streamLoadGen || fid != currentFid.ifBlank { launchArgs.fid } || quality != currentQualityKey || isDestroyed || isFinishing) return@launch
                val url = if (quality == "original") {
                    info.original?.let { it.directUrl.takeIf { direct -> direct.startsWith("http") }.orEmpty().ifBlank { it.stream302Url.ifBlank { it.url } } }.orEmpty()
                } else {
                    info.transcodes.firstOrNull { it.resolution == quality }?.let(::pickTranscodeUrl).orEmpty()
                }
                if (url.isBlank()) throw IllegalStateException("当前画质未返回新地址")
                playInfo = info
                applyStreamSource(url, quality, info)
                DiagnosticLog.i("play", "source refreshed q=$quality resume=$positionMs attempt=$sourceRefreshAttempts")
                loadCurrentStream(positionMs)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if (generation == streamLoadGen && !isDestroyed && !isFinishing) {
                    DiagnosticLog.w("play", "source refresh failed q=$quality")
                    hud?.let { Toast.makeText(this@MoonCastPlayerActivity, "重新取链失败，请手动刷新", Toast.LENGTH_LONG).show() }
                }
            }
        }
        return true
    }

    private fun loadCurrentStream(startPositionMs: Long) {
        val url = currentStreamUrl
        if (url.isBlank()) return
        streamLoadJob?.cancel()
        val gen = ++streamLoadGen
        streamLoadJob = lifecycleScope.launch {
            appliedAutoSubPref = false
            if (!BuildConfig.IS_TV) loadSubtitleMemory()
            else subtitleBindingLoaded = false
            if (url.contains("/api/v1/stream/original/", ignoreCase = true)) {
                DiagnosticLog.e("play", "blocked NAS original proxy ${DiagnosticLog.redact(url)}")
                Toast.makeText(this@MoonCastPlayerActivity, "原画禁止走 NAS 代理", Toast.LENGTH_LONG).show()
                return@launch
            }
            if (currentQualityKey == "original" && is115Original() && isMoonCastUrl(url)) {
                DiagnosticLog.e("play", "115 original requires a CDN direct URL")
                Toast.makeText(this@MoonCastPlayerActivity, "115 未签发原画直链，禁止走 NAS 代理", Toast.LENGTH_LONG).show()
                return@launch
            }
            val sniffHeaders = streamHeadersFor(url)
            val resolved = withContext(Dispatchers.IO) {
                if (!isMoonCastUrl(url) || StreamRedirectResolver.looksLikeHls(url)) {
                    ResolvedStream(url, url, StreamRedirectResolver.guessMime(url, ""), emptyList(), 0)
                } else {
                    runCatching { StreamRedirectResolver.resolve(url, sniffHeaders) }
                        .onFailure { DiagnosticLog.e("play", "sniff 302 failed", it) }
                        .getOrElse {
                            ResolvedStream(url, url, StreamRedirectResolver.guessMime(url, ""), emptyList(), 0)
                        }
                }
            }
            if (gen != streamLoadGen) return@launch
            DiagnosticLog.i(
                "play",
                "q=$currentQualityKey proxy=$playViaLocalProxy directHdr=${currentDirectHeaders.keys.joinToString()} ${resolved.summary()}"
            )
            var playUrl = resolved.playUrl.ifBlank { url }
            var playHeaders = playbackHeadersFor(playUrl)
            if (currentQualityKey == "original" && isMoonCastUrl(playUrl)) {
                DiagnosticLog.e("play", "original still on NAS host, refuse")
                Toast.makeText(this@MoonCastPlayerActivity, "无法直连 CDN，原画未签发", Toast.LENGTH_LONG).show()
                return@launch
            }
            if (playViaLocalProxy && !StreamRedirectResolver.looksLikeHls(playUrl) && !isMoonCastUrl(playUrl)) {
                val proxyThreads = prefs.effectiveProxyThreads(this@MoonCastPlayerActivity)
                playUrl = withContext(Dispatchers.IO) {
                    LocalMultiThreadProxy.register(
                        playUrl,
                        playHeaders,
                        playInfo?.fileSize ?: 0L,
                        proxyThreads
                    )
                }
                if (gen != streamLoadGen) return@launch
                playHeaders = emptyMap()
                DiagnosticLog.i("play", "local proxy $playUrl threads=$proxyThreads")
            }
            val targetEngine = engine
            if (BuildConfig.IS_TV) {
                currentTracks = emptyList()
                if (prepareMs < 0) prepareMs = android.os.SystemClock.elapsedRealtime() - episodeStartMs
            }
            (hud as? MobileVodController)?.resetPausedPlayButton()
            targetEngine?.setDetectedDolbyVision(detectedDv && currentQualityKey == "original")
            targetEngine?.load(
                url = playUrl,
                headers = playHeaders,
                resumePositionMs = startPositionMs.coerceAtLeast(0L),
                title = displayTitle(),
                fileName = playInfo?.fileName?.ifBlank {
                    episodeList.getOrNull(currentIndex)?.fileName.orEmpty()
                }.orEmpty(),
                externalSubtitles = externalSubs.toList(),
                containerHint = playInfo?.container.orEmpty(),
                streamMode = if (BuildConfig.IS_TV && currentQualityKey != "original") {
                    qualityDisplayLabel().let { if ("转码" in it) it else "转码 $it" }
                } else qualityDisplayLabel(),
                fileSize = playInfo?.fileSize ?: 0L
            )
            if (targetEngine != null) {
                episodeStreamStarted = true
                syncDanmakuTick()
                scheduleSkip()
                if (BuildConfig.IS_TV) launch { loadSubtitleMemory() }
                if (resumeAfterQualityChoice) {
                    resumeAfterQualityChoice = false
                    targetEngine.play()
                }
                resetMonitor()
            }
        }
    }

    /**
     * 嗅探 302 时：月映入口可以带 token（在 URL 里），不要带 Cookie/Authorization 以免跟到 CDN。
     * Range 代理 / 字幕代理没有 token 时才带鉴权头。
     */
    private fun streamHeadersFor(url: String): Map<String, String> = playbackHeadersFor(url)

    private fun playbackHeadersFor(url: String): Map<String, String> {
        if (currentDirectHeaders.isNotEmpty() && !isMoonCastUrl(url)) {
            return currentDirectHeaders
        }
        val headers = linkedMapOf(
            "User-Agent" to PlayerHttp.BROWSER_UA,
            "Accept" to "*/*"
        )
        if (needsMoonCastAuth(url)) {
            headers.putAll(api.authHeadersMap())
        }
        // TV 免 Cookie 通道禁止加 Referer: pan.quark.cn，实测会限速到码率以下。
        return headers
    }

    private fun isMoonCastUrl(url: String): Boolean {
        val u = url.lowercase()
        if (u.contains("/api/v1/")) return true
        val playHost = ResolvedStream.hostOf(url)
        val apiHost = ResolvedStream.hostOf(api.baseUrl())
        return playHost.isNotBlank() && apiHost.isNotBlank() && playHost.equals(apiHost, true)
    }

    private fun needsMoonCastAuth(url: String): Boolean {
        if (url.contains("token=", ignoreCase = true)) return false
        return isMoonCastUrl(url)
    }

    private fun pickTranscodeUrl(tc: TranscodeStream): String {
        // 转码优先 302 直连 CDN；备用 M3U8 仅提供清单，媒体分片仍由客户端直连。
        return tc.stream302Url.ifBlank { tc.m3u8Url.ifBlank { tc.url } }
    }

    private fun qualityDisplayLabel(): String {
        if (currentQualityKey == "original") {
            return if (is115Original()) "115 原画直连" else "原画 302 直连"
        }
        return playInfo?.transcodes?.firstOrNull { it.resolution == currentQualityKey }?.label
            ?: "云端转码 $currentQualityKey"
    }

    private fun subToExternal(sub: CloudSubtitle): ExternalSubSource {
        val url = api.resolveAbsoluteUrl(sub.url.ifBlank { "/api/v1/stream/subtitle/${sub.fid}" })
        return ExternalSubSource(url = url, title = sub.fileName.ifBlank { "外挂字幕" })
    }

    private fun audioMemoryKey(): String {
        // Preview session IDs are temporary. A share URL and title identify the series across sessions.
        if (launchArgs.mode == "preview" && launchArgs.shareUrl.isNotBlank()) {
            val stable = launchArgs.shareUrl.substringBefore('#') + "|" + launchArgs.title.trim()
            return "share:" + java.security.MessageDigest.getInstance("SHA-256")
                .digest(stable.toByteArray(Charsets.UTF_8)).joinToString("") { "%02x".format(it.toInt() and 0xff) }
        }
        return launchArgs.mediaKey
    }

    private fun maybeApplyAudioPreference(tracks: List<TrackItem>) {
        if (appliedAutoAudioPref || pendingSelectTrack?.kind == TrackKind.AUDIO) return
        if (tracks.none { it.kind == TrackKind.AUDIO && it.supported }) return
        appliedAutoAudioPref = true
        val output = AudioOutputDetector.detect(this, prefs.hdmiPassthrough && !pcmFallback)
        val target = AudioTrackPolicy.choose(
            tracks,
            prefs.getAudioTrackMemory(audioMemoryKey()),
            prefs.getScopedAudioPreference(launchArgs.mediaKey),
            prefs.preferredAudioKeyword,
            output = output
        )
        if (target != null) {
            val quality = AudioQualityRanking.describe(target)
            DiagnosticLog.i("play", "auto audio: codec=${quality.identity} channels=${target.channels} " +
                "rate=${target.sampleRateHz} output=${output.route} outputChannels=${output.maxChannels} " +
                "passthrough=${output.passthroughCodecs}")
            if (!target.selected) engine?.selectTrack(target)
        }
    }

    override fun onManualTrackSelected(track: TrackItem) {
        if (track.kind == TrackKind.TEXT) {
            appliedAutoSubPref = true
            persistSubtitleChoice(track)
            return
        }
        if (track.kind != TrackKind.AUDIO) return
        appliedAutoAudioPref = true
        prefs.setAudioTrackMemory(audioMemoryKey(), AudioTrackPolicy.remember(track))
    }

    private fun subtitleVideoFid(): String =
        currentFid.ifBlank { playInfo?.fileId.orEmpty() }.ifBlank { launchArgs.fid }

    private fun subtitleVideoFileName(): String =
        playInfo?.fileName?.ifBlank { null }
            ?: episodeList.getOrNull(currentIndex)?.fileName
            ?: currentEpisodeName

    private suspend fun loadSubtitleMemory() {
        subtitleMemoryOff = false
        subtitleFromSavedMemory = false
        subtitlePreferredFid = null
        subtitlePreferredName = null
        val videoFid = subtitleVideoFid()
        val mediaKey = launchArgs.mediaKey
        val initialVideo = videoFid == launchArgs.fid || currentIndex == launchArgs.currentIndex
        if (initialVideo && (launchArgs.preferredSubtitleFid.isNotBlank() || launchArgs.preferredSubtitleName.isNotBlank())) {
            subtitlePreferredFid = launchArgs.preferredSubtitleFid.takeIf { it.isNotBlank() }
            subtitlePreferredName = launchArgs.preferredSubtitleName.takeIf { it.isNotBlank() }
            subtitleBindingLoaded = true
            if (BuildConfig.IS_TV) maybeApplySubtitlePreference(currentTracks)
            return
        }

        val raw = prefs.getSubtitleMemory(mediaKey, videoFid)
        if (raw == "off") {
            subtitleMemoryOff = true
            subtitleFromSavedMemory = true
        } else if (raw.isNotBlank()) {
            runCatching { org.json.JSONObject(raw) }.getOrNull()?.let { obj ->
                val fid = obj.optString("subtitle_fid", "")
                val name = obj.optString("subtitle_name", "")
                if (fid == "off" || name == "off") {
                    subtitleMemoryOff = true
                    subtitleFromSavedMemory = true
                } else {
                    subtitlePreferredFid = fid.takeIf { it.isNotBlank() }
                    subtitlePreferredName = name.takeIf { it.isNotBlank() }
                    subtitleFromSavedMemory = subtitlePreferredFid != null || subtitlePreferredName != null
                }
            }
        }

        if (prefs.authToken.isNotBlank() && mediaKey.isNotBlank()) {
            val binding = runCatching { api.getSubtitleBinding(mediaKey, videoFid) }
                .onFailure { if (it is CancellationException) throw it }.getOrNull()
            if (videoFid != subtitleVideoFid() || appliedAutoSubPref) return
            if (binding != null) {
                if (binding.subtitleFid == "off" || binding.subtitleName == "off") {
                    subtitleMemoryOff = true
                    subtitleFromSavedMemory = true
                    subtitlePreferredFid = null
                    subtitlePreferredName = null
                } else if (binding.subtitleFid.isNotBlank() || binding.subtitleName.isNotBlank()) {
                    subtitleMemoryOff = false
                    subtitleFromSavedMemory = true
                    subtitlePreferredFid = binding.subtitleFid.takeIf { it.isNotBlank() }
                    subtitlePreferredName = binding.subtitleName.takeIf { it.isNotBlank() }
                }
            }
        }
        subtitleBindingLoaded = true
        maybeApplySubtitlePreference(currentTracks)
    }

    private fun persistSubtitleChoice(track: TrackItem?) {
        if (BuildConfig.IS_TV) appliedAutoSubPref = true
        val videoFid = subtitleVideoFid()
        val mediaKey = launchArgs.mediaKey
        if (videoFid.isBlank()) return
        val off = track == null || track.id == com.mooncast.player.track.TrackManager.OFF_TRACK_ID
        val matched = if (off) null else cloudSubs.firstOrNull { sub ->
            SubtitlePicker.matchesTrack(track?.displayName.orEmpty(), candidateOf(sub)) ||
                SubtitlePicker.matchesTrack(track?.rawLabel.orEmpty(), candidateOf(sub))
        }
        val subFid = if (off) "off" else matched?.fid?.ifBlank { track?.displayName.orEmpty() }.orEmpty()
        val subName = if (off) "off" else matched?.fileName?.ifBlank { track?.displayName.orEmpty() }.orEmpty()
        val stored = if (off) "off" else org.json.JSONObject()
            .put("subtitle_fid", subFid)
            .put("subtitle_name", subName)
            .put("source", "quark")
            .toString()
        prefs.setSubtitleMemory(mediaKey, videoFid, stored)
        if (prefs.authToken.isNotBlank() && mediaKey.isNotBlank()) {
            lifecycleScope.launch {
                api.saveSubtitleBinding(mediaKey, videoFid, subFid, subName, if (off) "off" else "quark")
            }
        }
    }

    private fun persistPickedSubtitle(picked: CloudSubtitle?) {
        val videoFid = subtitleVideoFid()
        val mediaKey = launchArgs.mediaKey
        if (videoFid.isBlank()) return
        val off = picked == null
        val subFid = if (off) "off" else picked?.fid.orEmpty()
        val subName = if (off) "off" else picked?.fileName.orEmpty()
        val stored = if (off) "off" else org.json.JSONObject()
            .put("subtitle_fid", subFid)
            .put("subtitle_name", subName)
            .put("source", "quark")
            .toString()
        prefs.setSubtitleMemory(mediaKey, videoFid, stored)
        if (prefs.authToken.isNotBlank() && mediaKey.isNotBlank()) {
            lifecycleScope.launch {
                api.saveSubtitleBinding(mediaKey, videoFid, subFid, subName, if (off) "off" else "quark")
            }
        }
    }

    private fun candidateOf(sub: CloudSubtitle) = SubtitlePicker.Candidate(
        id = sub.fid.ifBlank { sub.fileName },
        label = sub.fileName.ifBlank { sub.fid },
        fid = sub.fid
    )

    private fun maybeApplySubtitlePreference(tracks: List<TrackItem>) {
        if (appliedAutoSubPref || !subtitleBindingLoaded) return
        if (pendingSelectTrack?.kind == TrackKind.TEXT) return
        if (cloudSubs.isEmpty()) return
        val textTracks = tracks.filter { it.kind == TrackKind.TEXT }
        if (textTracks.isEmpty()) return
        val sidecarTracks = textTracks.filter { track ->
            cloudSubs.any { sub ->
                SubtitlePicker.matchesTrack(track.displayName, candidateOf(sub)) ||
                    SubtitlePicker.matchesTrack(track.rawLabel, candidateOf(sub))
            }
        }
        if (sidecarTracks.isEmpty()) return

        if (subtitleMemoryOff) {
            appliedAutoSubPref = true
            engine?.selectTrack(com.mooncast.player.track.TrackManager.offSubtitleTrack(selected = true))
            return
        }

        val picked = SubtitlePicker.pickBestSubtitle(
            cloudSubs.map { candidateOf(it) },
            subtitleVideoFileName(),
            SubtitlePicker.Options(
                preferredFid = subtitlePreferredFid,
                preferredName = subtitlePreferredName,
                isSingleMovie = episodeList.size <= 1
            )
        )
        if (picked == null) {
            appliedAutoSubPref = true
            engine?.selectTrack(com.mooncast.player.track.TrackManager.offSubtitleTrack(selected = true))
            if (!subtitleFromSavedMemory) persistPickedSubtitle(null)
            return
        }
        val match = sidecarTracks.firstOrNull { track ->
            SubtitlePicker.matchesTrack(track.displayName, picked) ||
                SubtitlePicker.matchesTrack(track.rawLabel, picked)
        } ?: return
        appliedAutoSubPref = true
        if (!match.selected) {
            engine?.selectTrack(match)
        }
        if (!subtitleFromSavedMemory) {
            cloudSubs.firstOrNull { it.fid == picked.fid && it.fileName == picked.label }
                ?.let { persistPickedSubtitle(it) }
        }
    }

    private fun persistPlayerPrefs() {
        val e = engine ?: return
        // 倍速与画面比例允许记忆；内核与硬软解切换仅对当前视频生效，默认保持智能硬解优先（仅在客户端设置页修改才持久化）
        prefs.playbackSpeed = e.getSpeed()
        prefs.aspectMode = e.getAspect()
    }

    private fun playNextOrStay() {
        val nextIdx = currentIndex + 1
        if (nextIdx in episodeList.indices) {
            switchToEpisode(nextIdx)
        } else {
            hud?.setHudVisible(true)
        }
    }

    private fun switchToEpisode(index: Int) {
        if (index !in episodeList.indices) return
        snapshotHistoryIndependent()
        loadEpisodeAt(index, 0L, isExplicitSwitch = true)
    }

    private fun recoverTvPlayback(player: PlayerEngine, fault: PlaybackFault): Boolean {
        if (currentStreamUrl.isBlank()) return false
        val step = recovery.next(
            fault, player.kernel, BuildConfig.IS_LEGACY_TV, player.getDecodeMode() == DecodeMode.HARDWARE,
            prefs.hdmiPassthrough && !pcmFallback
        )
        DiagnosticLog.w("play", "TV ${player.kernel} fault=$fault recovery=$step")
        lastRecovery = when (step) {
            Step.RETRY_SOURCE -> "原地址重试"
            Step.PCM -> "改用 PCM"
            Step.MPV -> "切换 MPV"
            Step.SOFTWARE -> "尝试软解"
            Step.STOP -> "停止重试，画质保持不变"
        }
        val pos = player.getCurrentPositionMs()
        val hint = when (step) {
            Step.STOP -> return false
            Step.RETRY_SOURCE -> {
                loadCurrentStream(pos)
                return true
            }
            Step.PCM -> {
                pcmFallback = true
                player.setHdmiPassthrough(false)
                if (player.kernel == PlayerKernel.MPV) loadCurrentStream(pos)
                "音频输出异常，改用 PCM"
            }
            Step.MPV -> {
                dvAutoSwitched = true
                initEngine(PlayerKernel.MPV)
                "解码不兼容，切换至 MPV"
            }
            Step.SOFTWARE -> {
                player.setDecodeMode(DecodeMode.SOFTWARE)
                if (player.kernel == PlayerKernel.MPV) loadCurrentStream(pos)
                "视频解码异常，尝试软件解码"
            }
        }
        Toast.makeText(this, hint, Toast.LENGTH_SHORT).show()
        return true
    }

    private var resumeAfterQualityChoice = false
    private fun switchQuality(url: String, qualityKey: String) {
        if (url.isBlank()) return
        recovery = PlaybackRecovery()
        lastRecovery = ""
        resumeAfterQualityChoice = BuildConfig.IS_TV && currentStreamUrl.isBlank()
        val pos = if (resumeAfterQualityChoice) pendingSeekMs else engine?.getCurrentPositionMs() ?: 0L
        sourceRefreshJob?.cancel()
        sourceRefreshJob = null
        sourceRefreshAttempts = 0
        sourceRefreshPosition = pos
        applyStreamSource(url, qualityKey)
        retriedCurrentStream = false
        DiagnosticLog.i("play", "switch quality $qualityKey")
        loadCurrentStream(pos)
    }

    private fun startBackgroundJobs() {
        historyJob = lifecycleScope.launch {
            while (isActive) {
                delay(10_000)
                warmNextSource()
                pushWatchHistory()
            }
        }
        if (launchArgs.mode == "preview") {
            heartbeatJob = lifecycleScope.launch {
                while (isActive) {
                    delay(60_000)
                    if (activeSessionId.isNotBlank()) {
                        api.heartbeatPreview(activeSessionId)
                    }
                }
            }
        }
    }

    private fun clearNextSource() {
        nextSourceJob?.cancel()
        nextSourceJob = null
        nextFid = ""
        nextSource = null
    }

    // Only pre-resolve one library entry. Never start a preview transfer or fetch media bytes.
    private fun warmNextSource() {
        if (!BuildConfig.IS_TV || !playerStarted || launchArgs.mediaItemId <= 0L ||
            launchArgs.mode == "preview" || !hasNext() || nextSourceJob != null) return
        val player = engine ?: return
        if (!player.isPlaying() || player.isLooping() ||
            player.getDurationMs() - player.getCurrentPositionMs() !in 1L..45_000L) return
        val fid = episodeList[currentIndex + 1].fid.orEmpty().trim()
        if (fid.isEmpty() || fid == currentFid) return
        val gen = episodeLoadGen
        nextSourceJob = lifecycleScope.launch {
            val info = runCatching { api.resolvePlay(fid) }.getOrNull() ?: return@launch
            if (!isActive || !playerStarted || gen != episodeLoadGen ||
                (info.original == null && info.transcodes.isEmpty())) return@launch
            nextFid = fid
            nextSourceAt = android.os.SystemClock.elapsedRealtime()
            nextSource = info
        }
    }

    private fun currentShareFid(): String =
        episodeList.getOrNull(currentIndex)?.shareFid.orEmpty()

    private fun destroyPreviewOnExit() {
        if (previewDestroyedSent) return
        if (launchArgs.mode != "preview") return
        if (launchArgs.mediaItemId > 0L) return
        val sid = activeSessionId.ifBlank { launchArgs.sessionId }.trim()
        if (sid.isBlank()) return
        previewDestroyedSent = true
        CoroutineScope(SupervisorJob() + Dispatchers.IO).launch {
            runCatching { api.destroyPreview(sid) }
        }
    }

    private suspend fun pushWatchHistory() {
        val key = launchArgs.mediaKey
        if (key.isBlank()) return
        val posSec = (engine?.getCurrentPositionMs() ?: 0L) / 1000.0
        val durSec = (engine?.getDurationMs() ?: 0L) / 1000.0
        if (posSec <= 0.0) return
        api.upsertHistory(
            mediaKey = key,
            title = launchArgs.title,
            quarkFid = currentFid,
            episodeName = currentEpisodeName,
            positionSec = posSec,
            durationSec = durSec,
            posterPath = launchArgs.posterPath,
            shareUrl = launchArgs.shareUrl,
            sharePwd = launchArgs.sharePwd,
            shareFid = currentShareFid()
        )
    }

    /**
     * finish / onDestroy 时必须用独立 IO 作用域上报末次进度，
     * 不能用 lifecycleScope（会被 finish 立刻取消）。
     */
    private fun snapshotHistoryIndependent() {
        val key = launchArgs.mediaKey
        val posSec = (engine?.getCurrentPositionMs() ?: 0L) / 1000.0
        val durSec = (engine?.getDurationMs() ?: 0L) / 1000.0
        if (key.isBlank() || posSec <= 0.0) return
        val title = launchArgs.title
        val fid = currentFid
        val epName = currentEpisodeName
        val poster = launchArgs.posterPath
        val shareUrl = launchArgs.shareUrl
        val sharePwd = launchArgs.sharePwd
        val shareFid = currentShareFid()
        CoroutineScope(SupervisorJob() + Dispatchers.IO).launch {
            runCatching {
                api.upsertHistory(
                    mediaKey = key,
                    title = title,
                    quarkFid = fid,
                    episodeName = epName,
                    positionSec = posSec,
                    durationSec = durSec,
                    posterPath = poster,
                    shareUrl = shareUrl,
                    sharePwd = sharePwd,
                    shareFid = shareFid
                )
            }
        }
    }

    // ---- HUD Callbacks（硬解/倍速/比例/选轨由控制器自己处理） ----

    override fun onBack() = finishWithResult()

    override fun onCast() {
        caster.startSystemCast(currentStreamUrl, displayTitle())
    }

    override fun onStar() {
        Toast.makeText(this, "收藏请到详情页操作", Toast.LENGTH_SHORT).show()
    }

    override fun onKernelToggle(current: PlayerKernel) {
        if (BuildConfig.IS_LEGACY_TV) return
        dvAutoSwitched = false
        initEngine(current.toggle())
    }

    private fun resetDanmakuEpisode(title: String, fileName: String) {
        danmakuGeneration++
        danmakuJob?.cancel()
        danmakuJob = null
        danmakuLoaded = false
        episodeStreamStarted = false
        sourceChoice?.cancel()
        bufferingMotion = false
        lastDanmakuPlaying = false
        uiHandler.removeCallbacks(danmakuTick)
        danmakuNoticeIssued = false
        danmakuPendingNotice = null
        danmakuOverlay?.clearOpeningNotice()
        danmakuTitle = title
        danmakuFile = fileName
        danmakuResolvedFile = ""
        danmakuOverlay?.setComments(emptyList())
        startDanmakuLoad()
    }

    private fun startDanmakuLoad() {
        if (!prefs.danmakuEnabled || danmakuLoaded || danmakuJob?.isActive == true ||
            danmakuFile.isBlank()) return
        val generation = danmakuGeneration
        val title = danmakuTitle
        val file = danmakuFile
        danmakuJob = lifecycleScope.launch {
            val res = try {
                api.loadDanmaku(title, file, offset = if (BuildConfig.IS_TV) episodeOffset() else 0)
            } catch (cancel: CancellationException) {
                throw cancel
            } catch (err: Exception) {
                DiagnosticLog.w("play", "danmaku load failed: ${err.javaClass.simpleName}")
                if (!retryDanmakuWithResolvedFile(generation, file) &&
                    generation == danmakuGeneration && prefs.danmakuEnabled) {
                    danmakuPendingNotice = "弹幕加载失败，请稍后重试"
                    syncDanmakuTick()
                }
                return@launch
            }
            val items = withContext(Dispatchers.Default) {
                val list = ArrayList<com.mooncast.player.danmaku.DanmakuComment>(res.comments.size)
                var sorted = true
                for ((index, item) in res.comments.withIndex()) {
                    if (index % 128 == 0 && !isActive) throw CancellationException("episode changed")
                    if (item.text.isBlank() || !item.time.isFinite()) continue
                    if (list.isNotEmpty() && item.time < list.last().time) sorted = false
                    list.add(com.mooncast.player.danmaku.DanmakuComment(item.time, item.mode, item.color, item.text))
                }
                if (!sorted) list.sortBy { it.time }
                list
            }
            if (!isActive || generation != danmakuGeneration || !prefs.danmakuEnabled) return@launch
            danmakuLoaded = (res.matched || !res.enabled || !res.configured) &&
                res.message != "弹幕内容拉取失败" && res.message != "弹幕匹配失败"
            if (res.enabled && res.configured && (!res.matched || !danmakuLoaded) &&
                retryDanmakuWithResolvedFile(generation, file)) return@launch
            if (!danmakuNoticeIssued && res.enabled && res.configured) {
                danmakuPendingNotice = when {
                    res.message == "弹幕内容拉取失败" || res.message == "弹幕匹配失败" -> "弹幕加载失败，请稍后重试"
                    !res.matched -> "没有匹配到弹幕"
                    items.isEmpty() -> "本集暂无弹幕"
                    else -> "前方有 ${items.size} 条弹幕来袭"
                }
            }
            // Late arrivals join the current video clock, rather than replaying earlier comments.
            danmakuOverlay?.setPlayback(engine?.getCurrentPositionMs()?.div(1000.0) ?: 0.0,
                !playerStarted || !episodeStreamStarted || engine?.isPlaying() != true ||
                    (!danmakuNoticeIssued && danmakuPendingNotice != null))
            danmakuOverlay?.setComments(items, alreadySorted = true)
            syncDanmakuTick()
        }
    }

    private fun retryDanmakuWithResolvedFile(generation: Long, previousFile: String): Boolean {
        if (generation != danmakuGeneration || !prefs.danmakuEnabled ||
            danmakuResolvedFile.isBlank() || danmakuResolvedFile == previousFile) return false
        danmakuFile = danmakuResolvedFile
        danmakuPendingNotice = null
        danmakuLoaded = false
        danmakuJob = null
        startDanmakuLoad()
        return true
    }

    override fun onDanmakuToggle() {
        prefs.danmakuEnabled = !prefs.danmakuEnabled
        if (prefs.danmakuEnabled) {
            startDanmakuLoad()
        } else {
            danmakuGeneration++
            sourceChoice?.cancel()
            danmakuJob?.cancel()
            danmakuJob = null
            danmakuPendingNotice = null
        }
        danmakuOverlay?.setOverlayEnabled(prefs.danmakuEnabled)
        syncDanmakuTick()
        hud?.setDanmakuLabel(prefs.danmakuEnabled)
        Toast.makeText(
            this,
            if (prefs.danmakuEnabled) {
                getString(com.mooncast.player.R.string.player_danmaku_on) +
                    " · " + getString(com.mooncast.player.R.string.player_danmaku_long_press_hint)
            } else {
                getString(com.mooncast.player.R.string.player_danmaku_off)
            },
            Toast.LENGTH_SHORT
        ).show()
    }

    override fun onAudioDelay() {
        if (!BuildConfig.IS_TV) return
        val initial = prefs.tvAudioDelayMs
        val offsets = (-500..500 step 50).toList()
        val labels = offsets.map {
            when {
                it < 0 -> "声音提前 ${-it} ms"
                it > 0 -> "声音延后 $it ms"
                else -> "同步 · 0 ms"
            }
        }.toTypedArray()
        var selected = initial
        MaterialAlertDialogBuilder(this)
            .setTitle("音画同步 · 选择后试听")
            .setSingleChoiceItems(labels, offsets.indexOf(initial)) { _, index ->
                selected = offsets[index]
                engine?.setAudioDelayMs(selected)
            }
            .setNeutralButton("重置") { _, _ -> prefs.tvAudioDelayMs = 0 }
            .setPositiveButton("保存") { _, _ -> prefs.tvAudioDelayMs = selected }
            .setNegativeButton("取消", null)
            .setOnDismissListener { engine?.setAudioDelayMs(prefs.tvAudioDelayMs) }
            .show()
    }

    @Suppress("DEPRECATION")
    override fun tvDiagnostics(): List<String> {
        if (!BuildConfig.IS_TV) return emptyList()
        val player = engine ?: return emptyList()
        return buildList {
            addAll(player.playbackDiagnostics())
            if (sourceReadyMs >= 0) add("片源就绪：$sourceReadyMs ms")
            if (prepareMs >= 0) add("开始加载：$prepareMs ms（自选集起）")
            if (prefs.danmakuEnabled) danmakuOverlay?.let { add(it.diagnostics()) }
            val rate = windowManager.defaultDisplay.refreshRate
            add("屏幕刷新率：%.2f Hz".format(rate))
            if (lastRecovery.isNotBlank()) add("最近恢复操作：$lastRecovery")
        }
    }

    private val seriesPrefs by lazy { getSharedPreferences("tv_series_playback", MODE_PRIVATE) }
    private val seriesKey by lazy { audioMemoryKey().ifBlank { launchArgs.title.trim() } }
    private fun episodeOffset() = seriesPrefs.getInt("offset:$seriesKey", 0)
    private var sourceChoice: Job? = null
    private var introChecked = false
    private var outroChecked = false
    private var introMs = 0L
    private var outroMs = 0L

    private fun scheduleSkip() {
        uiHandler.removeCallbacks(skipTick)
        if (!BuildConfig.IS_TV || !playerStarted || !episodeStreamStarted || !::launchArgs.isInitialized ||
            seriesKey.isBlank() || engine?.isPlaying() != true) return
        introMs = seriesPrefs.getLong("intro:$seriesKey", 0L)
        outroMs = seriesPrefs.getLong("outro:$seriesKey", 0L)
        if ((introMs > 0 && !introChecked) || (outroMs > 0 && !outroChecked && hasNext())) {
            uiHandler.postDelayed(skipTick, 500L)
        }
    }

    private val skipTick = object : Runnable {
        override fun run() {
            val player = engine ?: return
            if (!playerStarted || !episodeStreamStarted || !player.isPlaying()) return
            val duration = player.getDurationMs()
            val pos = player.getCurrentPositionMs()
            if (duration > 0 && pos > 0) {
                if (introMs + outroMs >= duration / 2) return
                if (!introChecked) {
                    introChecked = true
                    if (pos < introMs && pendingSeekMs < introMs) {
                        player.seekTo(introMs)
                        onSeekCommitted(introMs)
                    }
                }
                if (outroMs <= 0 || outroChecked || !hasNext() || player.isLooping()) return
                if (pos >= duration - outroMs) {
                    outroChecked = true
                    switchToEpisode(currentIndex + 1)
                    return
                }
            }
            uiHandler.postDelayed(this, 500L)
        }
    }

    private fun tvNotice(message: String) = Toast.makeText(this, message, Toast.LENGTH_SHORT).show()

    private fun refreshSkipMarks() {
        if (!BuildConfig.IS_TV || !::launchArgs.isInitialized || seriesKey.isBlank()) return
        introMs = seriesPrefs.getLong("intro:$seriesKey", 0L).coerceAtLeast(0L)
        outroMs = seriesPrefs.getLong("outro:$seriesKey", 0L).coerceAtLeast(0L)
        tvHud?.setSkipMarks(introMs, outroMs)
    }

    private fun updateSkipMark(intro: Boolean, clear: Boolean) {
        if (!BuildConfig.IS_TV || seriesKey.isBlank()) return
        val name = if (intro) "片头" else "片尾"
        val key = if (intro) "intro:$seriesKey" else "outro:$seriesKey"
        val value: Long
        if (clear) {
            value = 0L
        } else {
            val player = engine
            val duration = player?.getDurationMs() ?: 0L
            if (player == null || duration <= 0L || !episodeStreamStarted ||
                episodeLoadJob?.isActive == true || streamLoadJob?.isActive == true) {
                tvNotice("请等待正片开始播放")
                return
            }
            val pos = player.getCurrentPositionMs().coerceIn(0L, duration)
            value = (if (intro) pos else duration - pos) / 1000L * 1000L
            val other = seriesPrefs.getLong(if (intro) "outro:$seriesKey" else "intro:$seriesKey", 0L)
                .coerceAtLeast(0L)
            if (value <= 0L) {
                tvNotice("请定位到${if (intro) "片头结束" else "片尾开始"}的位置")
                return
            }
            if (value >= duration / 2 || other >= duration / 2 - value) {
                tvNotice("片头片尾合计须少于全片的一半")
                return
            }
        }
        seriesPrefs.edit().putLong(key, value).apply()
        // Setting a marker must not jump the episode that the user is marking.
        // Leave the other marker's current-episode state untouched.
        if (intro) introChecked = true else outroChecked = true
        refreshSkipMarks()
        scheduleSkip()
        tvNotice(if (clear) "已解除$name" else "已设置$name ${value / 1000} 秒，下次播放生效")
    }

    override fun onDanmakuSettings() = showDanmakuSettings()
    override fun onIntroMark(clear: Boolean) = updateSkipMark(intro = true, clear = clear)
    override fun onOutroMark(clear: Boolean) = updateSkipMark(intro = false, clear = clear)
    override fun onDanmakuSource() = chooseSource()

    override fun onDanmakuOffset() {
        val offset = episodeOffset()
        val generation = episodeLoadGen
        com.mooncast.player.ui.PlayerPanel(this, true, "弹幕集数校准").apply {
            section("当前偏移  $offset 集")
            for ((label, next) in listOf("减一集" to offset - 1, "加一集" to offset + 1, "重置" to 0)) {
                item(label) {
                    if (episodeLoadGen == generation) replaceComments(0L, next)
                }
            }
        }.show()
    }

    private fun chooseSource() {
        if (!prefs.danmakuEnabled || danmakuFile.isBlank()) {
            tvNotice("请先开启弹幕并等待视频加载")
            return
        }
        val generation = danmakuGeneration
        val offset = episodeOffset()
        sourceChoice?.cancel()
        sourceChoice = lifecycleScope.launch {
            try {
                val choices = api.danmakuSources(danmakuTitle, danmakuFile, offset)
                if (!isActive || generation != danmakuGeneration || !playerStarted) return@launch
                if (choices.isEmpty()) {
                    tvNotice("当前集没有可选弹幕源")
                    return@launch
                }
                MaterialAlertDialogBuilder(this@MoonCastPlayerActivity).setTitle("选择本集弹幕")
                    .setItems(choices.map { it.second }.toTypedArray()) { _, index ->
                        if (generation == danmakuGeneration) replaceComments(choices[index].first, offset)
                    }.show()
            } catch (cancel: CancellationException) {
                throw cancel
            } catch (_: Exception) {
                tvNotice("弹幕源查询失败")
            }
        }
    }

    private fun replaceComments(id: Long, offset: Int) {
        if (!prefs.danmakuEnabled || danmakuFile.isBlank() || seriesKey.isBlank() || offset !in -100..100) {
            tvNotice("请检查弹幕开关、视频和集数")
            return
        }
        val generation = danmakuGeneration
        sourceChoice?.cancel()
        sourceChoice = lifecycleScope.launch {
            try {
                val response = api.loadDanmaku(danmakuTitle, danmakuFile, id, offset)
                val items = withContext(Dispatchers.Default) {
                    response.comments.map {
                        com.mooncast.player.danmaku.DanmakuComment(it.time, it.mode, it.color, it.text)
                    }.sortedBy { it.time }
                }
                if (!isActive || generation != danmakuGeneration || !prefs.danmakuEnabled) return@launch
                if (items.isEmpty()) {
                    tvNotice("未找到弹幕，保留当前内容")
                    return@launch
                }
                danmakuJob?.cancel()
                danmakuLoaded = true
                danmakuPendingNotice = null
                seriesPrefs.edit().putInt("offset:$seriesKey", offset).apply()
                danmakuOverlay?.setComments(items, alreadySorted = true)
                syncDanmakuTick()
                tvNotice("已载入 ${items.size} 条弹幕")
            } catch (cancel: CancellationException) {
                throw cancel
            } catch (_: Exception) {
                tvNotice("加载失败，保留当前弹幕")
            }
        }
    }

    private fun applyDanmakuOverlayPrefs() {
        syncDanmakuTick()
        danmakuOverlay?.setOverlayEnabled(prefs.danmakuEnabled)
        if (BuildConfig.IS_TV) danmakuOverlay?.setFrameRate(prefs.tvDanmakuFps)
        danmakuOverlay?.setStyle(
            prefs.danmakuFontScale,
            prefs.danmakuArea,
            prefs.danmakuSpeed,
            prefs.danmakuOpacity,
            prefs.danmakuDensity
        )
        hud?.setDanmakuLabel(prefs.danmakuEnabled)
    }

    private fun showDanmakuSettings() {
        val density = resources.displayMetrics.density
        fun dp(n: Int) = (n * density).toInt()
        val pad = dp(6)
        val bodySize = if (BuildConfig.IS_TV) 18f else 16f
        val ink = getColor(com.mooncast.player.R.color.moon_card_text)
        val tint = android.content.res.ColorStateList.valueOf(getColor(com.mooncast.player.R.color.moon_card_accent))
        val root = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(pad, dp(12), pad, dp(8))
        }
        val enable = CheckBox(this).apply {
            text = getString(com.mooncast.player.R.string.player_danmaku)
            isChecked = prefs.danmakuEnabled
            textSize = bodySize
            minHeight = dp(48)
            setTextColor(ink)
            buttonTintList = tint
            setOnCheckedChangeListener { _, checked ->
                if (prefs.danmakuEnabled != checked) onDanmakuToggle()
            }
        }
        root.addView(
            enable,
            LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT,
                LinearLayout.LayoutParams.WRAP_CONTENT
            )
        )
        if (BuildConfig.IS_TV) {
            val rates = android.widget.RadioGroup(this).apply { orientation = LinearLayout.HORIZONTAL }
            for (fps in listOf(60, 30)) {
                rates.addView(android.widget.RadioButton(this).apply {
                    id = android.view.View.generateViewId()
                    text = getString(com.mooncast.player.R.string.player_danmaku_fps, fps)
                    textSize = bodySize
                    minHeight = dp(48)
                    buttonTintList = tint
                    setTextColor(ink)
                    isChecked = prefs.tvDanmakuFps == fps
                    setOnCheckedChangeListener { _, checked ->
                        if (checked) {
                            prefs.tvDanmakuFps = fps
                            danmakuOverlay?.setFrameRate(fps)
                        }
                    }
                })
            }
            root.addView(rates)
        }
        val sliderLp = LinearLayout.LayoutParams(
            LinearLayout.LayoutParams.MATCH_PARENT,
            LinearLayout.LayoutParams.WRAP_CONTENT
        )
        fun addSlider(titleRes: Int, minPct: Int, maxPct: Int, current: Float, onChange: (Float) -> Unit) {
            val label = TextView(this).apply {
                textSize = bodySize
                setTextColor(ink)
                setPadding(0, dp(12), 0, dp(4))
            }
            fun render(v: Float) {
                label.text = getString(titleRes) + "  ${kotlin.math.round(v * 100).toInt()}%"
            }
            render(current)
            val bar = SeekBar(this).apply {
                minimumHeight = dp(44)
                progressTintList = tint
                thumbTintList = tint
                max = maxPct - minPct
                progress = ((current * 100f).toInt().coerceIn(minPct, maxPct) - minPct)
                setOnSeekBarChangeListener(object : SeekBar.OnSeekBarChangeListener {
                    override fun onProgressChanged(seekBar: SeekBar?, progress: Int, fromUser: Boolean) {
                        val v = (progress + minPct) / 100f
                        render(v)
                        if (fromUser) onChange(v)
                    }
                    override fun onStartTrackingTouch(seekBar: SeekBar?) {}
                    override fun onStopTrackingTouch(seekBar: SeekBar?) {}
                })
            }
            root.addView(label, sliderLp)
            root.addView(bar, sliderLp)
        }
        val densityLabels = resources.getStringArray(com.mooncast.player.R.array.player_danmaku_density_labels)
        val densityLabel = TextView(this).apply {
            textSize = bodySize
            setTextColor(ink)
            setPadding(0, dp(12), 0, dp(4))
            text = getString(com.mooncast.player.R.string.player_danmaku_density) + " · " + densityLabels[prefs.danmakuDensity]
        }
        val densityBar = SeekBar(this).apply {
            minimumHeight = dp(44)
            progressTintList = tint
            thumbTintList = tint
            max = 4
            progress = prefs.danmakuDensity
            contentDescription = getString(com.mooncast.player.R.string.player_danmaku_density)
            setOnSeekBarChangeListener(object : SeekBar.OnSeekBarChangeListener {
                override fun onProgressChanged(seekBar: SeekBar?, progress: Int, fromUser: Boolean) {
                    densityLabel.text = getString(com.mooncast.player.R.string.player_danmaku_density) + " · " + densityLabels[progress]
                    if (fromUser) {
                        prefs.danmakuDensity = progress
                        applyDanmakuOverlayPrefs()
                    }
                }
                override fun onStartTrackingTouch(seekBar: SeekBar?) {}
                override fun onStopTrackingTouch(seekBar: SeekBar?) {}
            })
        }
        root.addView(densityLabel, sliderLp)
        root.addView(densityBar, sliderLp)
        addSlider(com.mooncast.player.R.string.player_danmaku_font, 60, 200, prefs.danmakuFontScale) {
            prefs.danmakuFontScale = it
            applyDanmakuOverlayPrefs()
        }
        addSlider(com.mooncast.player.R.string.player_danmaku_area, 25, 100, prefs.danmakuArea) {
            prefs.danmakuArea = it
            applyDanmakuOverlayPrefs()
        }
        addSlider(com.mooncast.player.R.string.player_danmaku_speed, 50, 200, prefs.danmakuSpeed) {
            prefs.danmakuSpeed = it
            applyDanmakuOverlayPrefs()
        }
        addSlider(com.mooncast.player.R.string.player_danmaku_opacity, 20, 100, prefs.danmakuOpacity) {
            prefs.danmakuOpacity = it
            applyDanmakuOverlayPrefs()
        }
        com.mooncast.player.ui.PlayerPanel(this, BuildConfig.IS_TV, "弹幕设置").apply {
            content(root)
        }.show()
    }

    override fun onQuality() = showQualityPicker()

    override fun onEpisode() = showEpisodePicker()

    override fun onRefresh() {
        recovery = PlaybackRecovery()
        decoderFallbackToMpvTried = false
        decoderFallbackToSoftTried = false
        retriedCurrentStream = false
        val pos = engine?.getCurrentPositionMs() ?: 0L
        if (!refreshCurrentSource(pos, manual = true)) loadCurrentStream(pos)
    }

    override fun onRotate() {
        requestedOrientation =
            if (requestedOrientation == ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT) {
                ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
            } else {
                ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT
            }
    }

    override fun onNeedMpv(track: TrackItem) {
        if (BuildConfig.IS_LEGACY_TV) {
            Toast.makeText(this, "Legacy 版仅支持 EXO，当前轨道不可用", Toast.LENGTH_SHORT).show()
            return
        }
        onManualTrackSelected(track)
        pendingSelectTrack = track
        if (engine?.kernel != PlayerKernel.MPV) {
            initEngine(PlayerKernel.MPV)
        }
    }

    override fun onSubtitleSearch() {
        OnlineSubtitleSearchDialog.show(
            activity = this,
            scope = lifecycleScope,
            api = api,
            title = launchArgs.title.ifBlank { currentTitle },
            fileName = playInfo?.fileName.orEmpty(),
            onAdopt = { adoptAndLoadSubtitle(it) }
        )
    }

    override fun onPrev() {
        if (hasPrev()) switchToEpisode(currentIndex - 1)
    }

    override fun onNext() {
        if (hasNext()) switchToEpisode(currentIndex + 1)
    }

    private fun showQualityPicker() {
        val info = playInfo
        val labels = mutableListOf<String>()
        val urls = mutableListOf<String>()
        val keys = mutableListOf<String>()
        val origDirect = info?.original?.directUrl?.takeIf { it.startsWith("http") }.orEmpty()
        val origUrl = origDirect.ifBlank {
            info?.original?.stream302Url?.ifBlank { info.original.url }.orEmpty()
        }
        if (origUrl.isNotEmpty()) {
            labels += if (origDirect.isNotBlank()) "原画直连 (PC 高速)" else "原画直连 (TV 302)"
            urls += origUrl
            keys += "original"
        }
        info?.transcodes?.forEach { tc ->
            val tcUrl = pickTranscodeUrl(tc)
            if (tcUrl.isNotBlank()) {
                labels += tc.label.ifBlank { tc.resolution } + if (tc.stream302Url.isNotBlank()) " · 302" else if (tc.m3u8Url.isNotBlank()) " · HLS" else ""
                urls += tcUrl
                keys += tc.resolution
            }
        }
        if (labels.isEmpty()) {
            Toast.makeText(this, "尚未获取到片源信息", Toast.LENGTH_SHORT).show()
            return
        }
        val tracks = labels.mapIndexed { idx, label ->
            TrackItem(
                id = keys[idx],
                kind = TrackKind.VIDEO,
                groupIndex = 0,
                trackIndex = idx,
                displayName = label,
                selected = keys[idx] == currentQualityKey
            )
        }
        TrackBottomSheet.show(
            activity = this,
            title = getString(com.mooncast.player.R.string.player_quality),
            tracks = tracks,
            onSelected = { item ->
                val idx = keys.indexOf(item.id)
                if (idx >= 0) switchQuality(urls[idx], keys[idx])
            }
        )
    }

    private fun showEpisodePicker() {
        if (!shareDirectoryReady && launchArgs.mode == "preview" && launchArgs.shareUrl.isNotBlank()) {
            backfillShareEpisodesIfNeeded()
        }
        if (episodeList.isEmpty()) {
            Toast.makeText(this, "没有可切换的选集", Toast.LENGTH_SHORT).show()
            return
        }
        val versionHints = Regex("""(?i)(4k|dv|hdr|粤语|\.mkv|\.mp4)""")
        val multiVersion = episodeList.size <= 6 &&
            episodeList.any { ep ->
                val name = ep.fileName.ifBlank { ep.episodeName.ifBlank { ep.title } }
                versionHints.containsMatchIn(name)
            }
        val pickerSnapshot = episodeList.toList()
        val items = pickerSnapshot.mapIndexed { idx, ep ->
            val display = if (multiVersion) {
                ep.fileName.ifBlank { ep.episodeName.ifBlank { ep.title } }
            } else {
                ep.episodeName.ifBlank { ep.title }
            }
            EpisodeItem(id = idx.toString(), title = display, selected = idx == currentIndex)
        }
        val landscape = resources.configuration.orientation == Configuration.ORIENTATION_LANDSCAPE
        val span = when {
            BuildConfig.IS_TV -> if (multiVersion || items.any { it.title.length > 24 }) 3 else 6
            multiVersion -> 1
            landscape -> 5
            else -> 4
        }
        EpisodeSheet.show(
            activity = this,
            episodes = items,
            spanCount = span,
            tv = BuildConfig.IS_TV,
            onPicked = { item ->
                val original = pickerSnapshot.getOrNull(item.id.toIntOrNull() ?: -1)
                if (original != null) {
                    val idx = episodeList.indexOfFirst { ep ->
                        (original.shareFid.isNotBlank() && ep.shareFid == original.shareFid) ||
                            (original.fid.isNotBlank() && ep.fid == original.fid)
                    }
                    if (idx >= 0) switchToEpisode(idx)
                }
            }
        )
    }

    private fun adoptAndLoadSubtitle(cand: OnlineSubtitleCandidate) {
        lifecycleScope.launch {
            runCatching {
                val adopted = api.adoptOnlineSubtitle(
                    candidate = cand,
                    title = launchArgs.title,
                    filename = playInfo?.fileName.orEmpty()
                )
                val ext = adopted.ext.ifBlank { "srt" }
                val subFile = File(cacheDir, "sub_${adopted.id}_${System.currentTimeMillis()}.$ext")
                subFile.writeText(adopted.content, Charsets.UTF_8)
                ExternalSubSource(
                    url = subFile.toURI().toString(),
                    title = adopted.subtitleName.ifBlank { cand.name },
                    localFilePath = subFile.absolutePath
                )
            }.onSuccess { extSub ->
                externalSubs += extSub
                engine?.addExternalSubtitle(extSub)
                persistSubtitleChoice(
                    TrackItem(
                        id = extSub.title,
                        kind = TrackKind.TEXT,
                        groupIndex = -1,
                        trackIndex = -1,
                        displayName = extSub.title,
                        rawLabel = extSub.title,
                        selected = true
                    )
                )
                Toast.makeText(
                    this@MoonCastPlayerActivity,
                    "已挂载外挂字幕：${extSub.title}",
                    Toast.LENGTH_SHORT
                ).show()
            }.onFailure { err ->
                Toast.makeText(
                    this@MoonCastPlayerActivity,
                    "采纳字幕失败：${err.message}",
                    Toast.LENGTH_SHORT
                ).show()
            }
        }
    }

    private fun isDecoderFailure(message: String): Boolean {
        val lower = message.lowercase()
        return lower.contains("error_code_decoding_failed") ||
            lower.contains("decoder failed") ||
            lower.contains("mediacodecvideorenderer") ||
            lower.contains("decoder_init_failed") ||
            lower.contains("mediacodecrenderer")
    }

    private fun displayTitle(): String {
        return if (currentEpisodeName.isBlank()) currentTitle else "$currentTitle · $currentEpisodeName"
    }

    private fun hasPrev(): Boolean = currentIndex > 0 && episodeList.size > 1
    private fun hasNext(): Boolean =
        episodeList.size > 1 && currentIndex + 1 in episodeList.indices

    private fun setupBackHandling() {
        onBackPressedDispatcher.addCallback(this, object : OnBackPressedCallback(true) {
            override fun handleOnBackPressed() {
                finishWithResult()
            }
        })
    }

    private fun finishWithResult() {
        if (exitInProgress || isFinishing) return
        exitInProgress = true
        persistPlayerPrefs()
        val posSec = (engine?.getCurrentPositionMs() ?: 0L) / 1000.0
        val durSec = (engine?.getDurationMs() ?: 0L) / 1000.0
        val key = launchArgs.mediaKey
        historySavedOnExit = true
        setResult(
            RESULT_OK,
            Intent().apply {
                putExtra(RESULT_MEDIA_KEY, key)
                putExtra(RESULT_POSITION_SEC, posSec)
                putExtra(RESULT_DURATION_SEC, durSec)
                putExtra(RESULT_EPISODE_NAME, currentEpisodeName)
                putExtra(RESULT_SESSION_ID, activeSessionId.ifBlank { launchArgs.sessionId })
            }
        )
        if (key.isNotBlank() && posSec > 0.0) {
            val shareUrl = launchArgs.shareUrl
            val sharePwd = launchArgs.sharePwd
            val shareFid = currentShareFid()
            lifecycleScope.launch {
                try {
                    withTimeoutOrNull(1500) {
                        api.upsertHistory(
                            mediaKey = key,
                            title = launchArgs.title,
                            quarkFid = currentFid,
                            episodeName = currentEpisodeName,
                            positionSec = posSec,
                            durationSec = durSec,
                            posterPath = launchArgs.posterPath,
                            shareUrl = shareUrl,
                            sharePwd = sharePwd,
                            shareFid = shareFid
                        )
                    }
                } finally {
                    destroyPreviewOnExit()
                    finish()
                }
            }
        } else {
            destroyPreviewOnExit()
            finish()
        }
    }

    override fun onPictureInPictureModeChanged(
        isInPictureInPictureMode: Boolean,
        newConfig: Configuration
    ) {
        super.onPictureInPictureModeChanged(isInPictureInPictureMode, newConfig)
        hudContainer.visibility = if (isInPictureInPictureMode) View.GONE else View.VISIBLE
    }

    override fun dispatchKeyEvent(event: KeyEvent): Boolean {
        if (BuildConfig.IS_TV && engineSwitching) {
            return true
        }
        if (BuildConfig.IS_TV && tvHud?.onKeyEvent(event) == true) {
            return true
        }
        return super.dispatchKeyEvent(event)
    }

    override fun onKeyDown(keyCode: Int, event: KeyEvent): Boolean {
        if (BuildConfig.IS_TV && tvHud?.onKeyEvent(event) == true) {
            return true
        }
        return super.onKeyDown(keyCode, event)
    }

    override fun onKeyUp(keyCode: Int, event: KeyEvent): Boolean {
        if (BuildConfig.IS_TV && tvHud?.onKeyEvent(event) == true) {
            return true
        }
        return super.onKeyUp(keyCode, event)
    }

    override fun onWindowFocusChanged(hasFocus: Boolean) {
        super.onWindowFocusChanged(hasFocus)
        if (hasFocus) enterImmersiveMode()
    }

    override fun onUserLeaveHint() {
        super.onUserLeaveHint()
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O && !BuildConfig.IS_TV && engine?.isPlaying() == true) {
            runCatching {
                val params = PictureInPictureParams.Builder()
                    .setAspectRatio(Rational(16, 9))
                    .build()
                enterPictureInPictureMode(params)
            }
        }
    }

    override fun onDestroy() {
        persistPlayerPrefs()
        if (!historySavedOnExit) {
            snapshotHistoryIndependent()
        }
        if (!isChangingConfigurations) {
            destroyPreviewOnExit()
        }
        uiHandler.removeCallbacksAndMessages(null)
        clearNextSource()
        sourceRefreshJob?.cancel()
        danmakuJob?.cancel()
        episodeLoadJob?.cancel()
        streamLoadJob?.cancel()
        switchToast?.cancel()
        switchToast = null
        historyJob?.cancel()
        heartbeatJob?.cancel()
        hud?.release()
        engine?.listener = null
        if (BuildConfig.IS_TV) releaseTvEngine(engine) else engine?.release()
        engine = null
        LocalMultiThreadProxy.onSpeed = null
        LocalMultiThreadProxy.clear()
        super.onDestroy()
    }

    companion object {
        private val tvEngineWorker = java.util.concurrent.Executors.newSingleThreadExecutor { task ->
            Thread(task, "tv-mpv")
        }
        const val EXTRA_ARGS = "mooncast_player_args"
        const val EXTRA_FID = "mooncast_fid"
        const val EXTRA_TITLE = "mooncast_title"

        const val RESULT_MEDIA_KEY = "mediaKey"
        const val RESULT_POSITION_SEC = "positionSec"
        const val RESULT_DURATION_SEC = "durationSec"
        const val RESULT_EPISODE_NAME = "episodeName"
        const val RESULT_SESSION_ID = "sessionId"
        private val VIDEO_EXTENSIONS = setOf("mp4", "mkv", "avi", "ts", "mov", "webm", "flv", "m2ts", "wmv", "rmvb")

        internal data class EpisodeSwitchPlan(
            val rawFid: String,
            val shareFid: String,
            val effectiveShareFid: String,
            val forceShareSwitch: Boolean,
            val initialCurrentFid: String
        )

        internal fun buildEpisodeSwitchPlan(
            mode: String,
            ep: PlayerEpisodeArg?,
            index: Int,
            previousIndex: Int,
            previousFid: String,
            launchFid: String,
            isExplicitSwitch: Boolean
        ): EpisodeSwitchPlan {
            val activeFid = previousFid.ifBlank { launchFid }
            val rawFid = if (isExplicitSwitch) {
                ep?.fid.orEmpty().trim()
            } else {
                ep?.fid?.trim()?.ifBlank { if (index == previousIndex) previousFid else "" }
                    ?: previousFid
            }
            val shareFid = ep?.shareFid.orEmpty().trim()
            val effectiveShareFid = shareFid.ifBlank {
                if (mode == "preview" && (!isExplicitSwitch || (rawFid != previousFid && rawFid != activeFid))) {
                    rawFid
                } else {
                    ""
                }
            }
            val forceShareSwitch = mode == "preview" &&
                shareFid.isNotBlank() &&
                (rawFid.isBlank() ||
                    rawFid == shareFid ||
                    (isExplicitSwitch && (rawFid == previousFid || rawFid == activeFid)))
            val initialCurrentFid = if (forceShareSwitch) "" else rawFid
            return EpisodeSwitchPlan(
                rawFid = rawFid,
                shareFid = shareFid,
                effectiveShareFid = effectiveShareFid,
                forceShareSwitch = forceShareSwitch,
                initialCurrentFid = initialCurrentFid
            )
        }

        fun start(context: Context, args: PlayerLaunchArgs) {
            context.startActivity(
                Intent(context, MoonCastPlayerActivity::class.java).apply {
                    putExtra(EXTRA_ARGS, args)
                    if (context !is android.app.Activity) {
                        addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                    }
                }
            )
        }

        fun startForResult(
            activity: android.app.Activity,
            launcher: ActivityResultLauncher<Intent>,
            args: PlayerLaunchArgs
        ) {
            launcher.launch(
                Intent(activity, MoonCastPlayerActivity::class.java).apply {
                    putExtra(EXTRA_ARGS, args)
                }
            )
        }
    }
}
