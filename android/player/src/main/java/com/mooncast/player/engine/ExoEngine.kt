/*
 * Copyright (C) 2024 FongMi / takagen99
 * SPDX-License-Identifier: GPL-3.0-only
 *
 * Exo 引擎适配器参考 FongMi ExoUtil / ExoPlayerEngine 与 takagen99 EXOmPlayer
 * 的硬软解、OkHttpDataSource、MappedTrackInfo 选轨思路；底层改为公开
 * Media3 1.5.1 + OkHttpDataSource + Jellyfin FFmpeg，不含任何私有 AAR。
 * Modifications © MoonCast.
 */
package com.mooncast.player.engine

import android.content.Context
import android.graphics.Color
import android.net.Uri
import android.os.Handler
import android.os.Looper
import android.util.Log
import android.util.TypedValue
import android.view.Gravity
import android.view.ViewGroup
import android.widget.FrameLayout
import androidx.media3.common.AudioAttributes
import androidx.media3.common.C
import androidx.media3.common.Format
import androidx.media3.common.MediaItem
import androidx.media3.common.MimeTypes
import androidx.media3.common.PlaybackException
import androidx.media3.common.Player
import androidx.media3.common.Tracks
import androidx.media3.common.VideoSize
import androidx.media3.common.text.CueGroup
import androidx.media3.common.util.UnstableApi
import androidx.media3.datasource.DefaultDataSource
import androidx.media3.datasource.HttpDataSource
import androidx.media3.datasource.okhttp.OkHttpDataSource
import androidx.media3.exoplayer.DecoderReuseEvaluation
import androidx.media3.exoplayer.DefaultLoadControl
import androidx.media3.exoplayer.DefaultRenderersFactory
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.exoplayer.ForwardingRenderer
import androidx.media3.exoplayer.Renderer
import androidx.media3.exoplayer.video.VideoRendererEventListener
import androidx.media3.exoplayer.ExoPlaybackException
import com.mooncast.player.PlaybackFault
import androidx.media3.exoplayer.analytics.AnalyticsListener
import androidx.media3.exoplayer.audio.AudioCapabilities
import androidx.media3.exoplayer.audio.AudioSink
import androidx.media3.exoplayer.audio.DefaultAudioSink
import androidx.media3.exoplayer.mediacodec.MediaCodecSelector
import androidx.media3.exoplayer.mediacodec.MediaCodecUtil
import androidx.media3.exoplayer.source.DefaultMediaSourceFactory
import androidx.media3.exoplayer.trackselection.DefaultTrackSelector
import androidx.media3.exoplayer.upstream.DefaultBandwidthMeter
import androidx.media3.extractor.DefaultExtractorsFactory
import androidx.media3.ui.AspectRatioFrameLayout
import androidx.media3.ui.CaptionStyleCompat
import androidx.media3.ui.PlayerView
import com.mooncast.player.AspectMode
import com.mooncast.player.DecodeMode
import com.mooncast.player.ExternalSubSource
import com.mooncast.player.MediaInfoSnapshot
import com.mooncast.player.PlayerConfig
import com.mooncast.player.PlayerEngine
import com.mooncast.player.PlayerEngineListener
import com.mooncast.player.PlayerKernel
import com.mooncast.player.TrackItem
import com.mooncast.player.TrackKind
import com.mooncast.player.VideoSizeInfo
import com.mooncast.player.track.TrackFormatter
import com.mooncast.player.track.TrackManager
import java.util.Locale
import java.util.concurrent.CopyOnWriteArrayList

@UnstableApi
class ExoEngine(
    context: Context,
    private var config: PlayerConfig = PlayerConfig()
) : PlayerEngine, Player.Listener, AnalyticsListener {

    private enum class BufferTier {
        SMALL,
        MEDIUM,
        LARGE
    }

    private data class BufferParams(
        val minMs: Int,
        val maxMs: Int,
        val targetBytes: Int
    )

    private val appContext = context.applicationContext
    private val mainHandler = Handler(Looper.getMainLooper())
    private val trackManager = TrackManager()
    private val bandwidthMeter = DefaultBandwidthMeter.Builder(appContext).build()

    private val httpFactory: OkHttpDataSource.Factory =
        OkHttpDataSource.Factory(PlayerHttp.client)
            .setUserAgent(PlayerHttp.BROWSER_UA)

    private var exoPlayer: ExoPlayer? = null
    private var playerView: PlayerView? = null
    private var attachedContainer: ViewGroup? = null
    private var trackSelector: DefaultTrackSelector? = null

    private var decodeMode: DecodeMode = config.decodeMode
    private var aspectMode: AspectMode = config.aspectMode
    private var playbackSpeed: Float = config.speed
    private var hdmiPassthrough: Boolean = config.hdmiPassthrough
    private var subtitleOffsetMs: Long = config.subtitleOffsetMs
    private var subtitleTextSizeSp: Float = config.subtitleTextSizeSp
    private var looping: Boolean = false

    private var currentUrl: String = ""
    private var currentHeaders: Map<String, String> = emptyMap()
    private var currentTitle: String = ""
    private var currentFileName: String = ""
    private var currentContainer: String = ""
    private var currentStreamMode: String = ""
    private val externalSubs = CopyOnWriteArrayList<ExternalSubSource>()
    private var tracks: List<TrackItem> = emptyList()

    private var videoWidth: Int = 0
    private var videoHeight: Int = 0
    private var pixelWidthHeightRatio: Float = 1f
    private var videoCodec: String = ""
    private var audioCodec: String = ""
    private var frameRate: Float = 0f
    @Volatile private var audioDelayMs = 0
    private var droppedFrames = 0L
    private var loadStartedMs = 0L
    private var firstFrameMs = -1L
    private var rebufferCount = 0
    private var bufferingSince = 0L
    private var bufferedWaitMs = 0L
    private var dynamicRange = ""
    @Volatile private var audioOutput = ""

    override fun setAudioDelayMs(delayMs: Int) { audioDelayMs = delayMs.coerceIn(-500, 500) }

    override fun playbackDiagnostics(): List<String> = buildList {
        add("声音延迟：$audioDelayMs ms")
        if (dynamicRange.isNotBlank()) add("动态范围：$dynamicRange")
        add("丢帧（已上报）：$droppedFrames")
        if (firstFrameMs >= 0) add("内核加载至首帧：$firstFrameMs ms")
        val waiting = if (bufferingSince > 0L) android.os.SystemClock.elapsedRealtime() - bufferingSince else 0L
        add("首帧后缓冲（含跳转）：$rebufferCount 次 · ${bufferedWaitMs + waiting} ms")
        add("音频输出：${audioOutput.ifBlank { "尚未确认" }}")
        add("已缓冲：${(exoPlayer?.totalBufferedDuration ?: 0) / 1000} 秒")
    }

    override fun onDroppedVideoFrames(eventTime: AnalyticsListener.EventTime, droppedFrames: Int, elapsedMs: Long) {
        this.droppedFrames += droppedFrames
    }
    private var bitrate: Long = 0L
    private var videoDecoder: String = ""
    private var audioDecoder: String = ""

    private var released: Boolean = false
    private var rebuilding: Boolean = false
    private var pendingResumeMs: Long = 0L
    private var currentFileSize: Long = 0L
    private var pendingPlayWhenReady: Boolean = true
    private var activeBufferTier: BufferTier = BufferTier.LARGE

    override val kernel: PlayerKernel = PlayerKernel.EXO
    override val isAvailable: Boolean = true
    override var listener: PlayerEngineListener? = null

    var onCues: ((CharSequence) -> Unit)? = null
    override var onRequestMpvFallback: (() -> Unit)? = null
    private var dvFallbackTriggered = false

    init {
        buildPlayer(activeBufferTier)
    }

    private fun tierOf(fileSize: Long): BufferTier {
        val fiveGb = 5L * 1024L * 1024L * 1024L
        val twentyFiveGb = 25L * 1024L * 1024L * 1024L
        return when {
            fileSize <= 0L -> BufferTier.LARGE
            fileSize <= fiveGb -> BufferTier.SMALL
            fileSize <= twentyFiveGb -> BufferTier.MEDIUM
            else -> BufferTier.LARGE
        }
    }

    private fun computeBufferParams(tier: BufferTier): BufferParams {
        val am = appContext.getSystemService(Context.ACTIVITY_SERVICE) as? android.app.ActivityManager
        val memInfo = android.app.ActivityManager.MemoryInfo()
        am?.getMemoryInfo(memInfo)
        val totalBytes = memInfo.totalMem
        val highRamBytes = 10_500L * 1024L * 1024L
        val midRamBytes = 7_000L * 1024L * 1024L
        val isLowMem = am?.isLowRamDevice == true || totalBytes < midRamBytes

        val hardCapBytes = (Runtime.getRuntime().maxMemory() * 0.35)
            .toLong()
            .coerceIn(32L * 1024 * 1024, 192L * 1024 * 1024)
            .toInt()

        val mib = 1024 * 1024
        val targetMib: Int
        val minMs: Int
        val maxMs: Int

        when (tier) {
            BufferTier.SMALL -> if (isLowMem) {
                // With time-priority loading the byte target is only a soft stop, so the
                // byte overshoot is roughly minBufferMs worth of media. Keep the duration
                // thresholds modest on low-RAM boxes instead of a deep 45s buffer.
                minMs = 12_000
                maxMs = 30_000
                // Low-RAM boxes (e.g. 2GB TV boxes) need enough bytes for high-bitrate
                // VBR spikes; 48MB could fill with <500ms buffered and stall loading.
                targetMib = 128
            } else if (totalBytes >= highRamBytes) {
                minMs = 45_000
                maxMs = 90_000
                targetMib = 96
            } else {
                minMs = 45_000
                maxMs = 90_000
                targetMib = 72
            }

            BufferTier.MEDIUM -> if (isLowMem) {
                minMs = 12_000
                maxMs = 25_000
                targetMib = 128
            } else if (totalBytes >= highRamBytes) {
                minMs = 25_000
                maxMs = 50_000
                targetMib = 128
            } else {
                minMs = 25_000
                maxMs = 50_000
                targetMib = 96
            }

            BufferTier.LARGE -> if (isLowMem) {
                minMs = 8_000
                maxMs = 18_000
                targetMib = 160
            } else if (totalBytes >= highRamBytes) {
                minMs = 12_000
                maxMs = 25_000
                targetMib = 160
            } else {
                minMs = 12_000
                maxMs = 25_000
                targetMib = 96
            }
        }

        return BufferParams(
            minMs = minMs,
            maxMs = maxMs,
            targetBytes = (targetMib * mib).coerceAtMost(hardCapBytes)
        )
    }

    private fun buildPlayer(tier: BufferTier) {
        activeBufferTier = tier
        val bufferParams = computeBufferParams(tier)
        val selector = DefaultTrackSelector(appContext)
        trackSelector = selector
        val renderersFactory = createRenderersFactory(decodeMode, hdmiPassthrough)
        val loadControl = DefaultLoadControl.Builder()
            .setBufferDurationsMs(
                bufferParams.minMs,
                bufferParams.maxMs,
                config.bufferForPlaybackMs,
                config.bufferForPlaybackAfterRebufferMs
            )
            .setTargetBufferBytes(bufferParams.targetBytes)
            // Time thresholds must win over the byte budget. Otherwise a full allocator
            // (e.g. after 128MB of high-bitrate samples) stops loading while less than
            // 500ms is buffered, and playback freezes until the user seeks to flush it.
            .setPrioritizeTimeOverSizeThresholds(true)
            .build()
        val extractors = DefaultExtractorsFactory()
            .setConstantBitrateSeekingEnabled(true)
        val mediaSourceFactory = DefaultMediaSourceFactory(appContext, extractors)
            .setDataSourceFactory(DefaultDataSource.Factory(appContext, httpFactory))
        val player = ExoPlayer.Builder(appContext, renderersFactory)
            .setMediaSourceFactory(mediaSourceFactory)
            .setTrackSelector(selector)
            .setLoadControl(loadControl)
            .setBandwidthMeter(bandwidthMeter)
            .setHandleAudioBecomingNoisy(true)
            .setWakeMode(C.WAKE_MODE_NETWORK)
            .build()
        player.setAudioAttributes(
            AudioAttributes.Builder()
                .setUsage(C.USAGE_MEDIA)
                .setContentType(C.AUDIO_CONTENT_TYPE_MOVIE)
                .build(),
            true
        )
        player.playWhenReady = pendingPlayWhenReady
        player.repeatMode = if (looping) Player.REPEAT_MODE_ONE else Player.REPEAT_MODE_OFF
        player.setPlaybackSpeed(playbackSpeed)
        player.addListener(this)
        player.addAnalyticsListener(this)
        exoPlayer = player
        playerView?.player = player
        applySubtitleAppearance()
    }

    /**
     * 视频硬软解由 MediaCodecSelector 独立控制。
     * 当前仅依赖 FFmpeg 音频扩展，无 FFmpeg 视频渲染器。
     * 关闭 HDMI 直通时优先使用 FFmpeg 音频解码成 PCM，避免部分盒子
     * 系统 AC3/EAC3 解码器宣称支持、实际无声的问题。
     */
    private fun createRenderersFactory(mode: DecodeMode, passthrough: Boolean): DefaultRenderersFactory {
        val codecSelector = if (mode == DecodeMode.SOFTWARE) {
            MediaCodecSelector { mimeType, requiresSecureDecoder, requiresTunnelingDecoder ->
                val all = MediaCodecSelector.DEFAULT.getDecoderInfos(
                    mimeType,
                    requiresSecureDecoder,
                    requiresTunnelingDecoder
                )
                if (config.tvPlayback && !mimeType.startsWith("video/")) return@MediaCodecSelector all
                val sw = all.filter { it.softwareOnly || !it.hardwareAccelerated }
                sw.ifEmpty { all }
            }
        } else {
            MediaCodecSelector { mimeType, requiresSecureDecoder, requiresTunnelingDecoder ->
                val all = MediaCodecSelector.DEFAULT.getDecoderInfos(
                    mimeType,
                    requiresSecureDecoder,
                    requiresTunnelingDecoder
                )
                val (hw, rest) = all.partition { it.hardwareAccelerated && !it.softwareOnly }
                hw + rest
            }
        }
        val extensionMode = if (!passthrough || (!config.tvPlayback && mode == DecodeMode.SOFTWARE)) {
            DefaultRenderersFactory.EXTENSION_RENDERER_MODE_PREFER
        } else {
            // Explicit HDMI passthrough: retain platform renderer priority.
            DefaultRenderersFactory.EXTENSION_RENDERER_MODE_ON
        }
        return object : DefaultRenderersFactory(appContext) {
            override fun buildVideoRenderers(
                context: Context, extensionRendererMode: Int, mediaCodecSelector: MediaCodecSelector,
                enableDecoderFallback: Boolean, eventHandler: Handler, eventListener: VideoRendererEventListener,
                allowedVideoJoiningTimeMs: Long, out: ArrayList<Renderer>
            ) {
                val first = out.size
                super.buildVideoRenderers(context, extensionRendererMode, mediaCodecSelector,
                    enableDecoderFallback, eventHandler, eventListener, allowedVideoJoiningTimeMs, out)
                if (!config.tvPlayback) return
                for (i in first until out.size) {
                    // Audio remains the master clock. Positive delay advances the picture relative to audio.
                    out[i] = object : ForwardingRenderer(out[i]) {
                        override fun render(positionUs: Long, elapsedRealtimeUs: Long) {
                            super.render(positionUs + audioDelayMs * 1000L, elapsedRealtimeUs)
                        }
                    }
                }
            }

            override fun buildAudioSink(
                context: Context,
                enableFloatOutput: Boolean,
                enableAudioOutputPlaybackParams: Boolean
            ): AudioSink {
                // Media3 1.5.1 的 Context 构造器会重新探测 HDMI，覆盖固定 PCM 能力。
                @Suppress("DEPRECATION")
                val builder = (if (config.tvPlayback && !passthrough) DefaultAudioSink.Builder()
                    else DefaultAudioSink.Builder(context))
                    .setEnableFloatOutput(enableFloatOutput)
                    .setEnableAudioTrackPlaybackParams(enableAudioOutputPlaybackParams)
                if (!passthrough) {
                    // 关闭 HDMI 直通：声明 PCM 能力，优先 FFmpeg 音频渲染器。
                    @Suppress("DEPRECATION")
                    builder.setAudioCapabilities(AudioCapabilities.DEFAULT_AUDIO_CAPABILITIES)
                }
                val sink = builder.build()
                if (!config.tvPlayback) return sink
                return object : androidx.media3.exoplayer.audio.ForwardingAudioSink(sink) {
                    override fun configure(inputFormat: Format, specifiedBufferSize: Int, outputChannels: IntArray?) {
                        super.configure(inputFormat, specifiedBufferSize, outputChannels)
                        audioOutput = if (inputFormat.sampleMimeType == MimeTypes.AUDIO_RAW) "PCM"
                            else inputFormat.sampleMimeType.orEmpty()
                        if (inputFormat.channelCount > 0) audioOutput += " · ${inputFormat.channelCount} 声道"
                    }
                }
            }
        }.apply {
            setExtensionRendererMode(extensionMode)
            setMediaCodecSelector(codecSelector)
            setEnableDecoderFallback(true)
        }
    }

    private fun rebuildKeepingPosition() {
        if (released || rebuilding) return
        rebuilding = true
        val pos = if (exoPlayer != null) getCurrentPositionMs() else pendingResumeMs
        val play = isPlaying() || pendingPlayWhenReady
        val selected = tracks.filter { it.selected }
        val url = currentUrl
        releasePlayerOnly()
        pendingResumeMs = pos
        pendingPlayWhenReady = play
        buildPlayer(activeBufferTier)
        if (url.isNotBlank()) {
            loadInternal(url, currentHeaders, pos, currentTitle, currentFileName, externalSubs.toList())
            mainHandler.postDelayed({
                if (released) return@postDelayed
                val player = exoPlayer ?: return@postDelayed
                trackManager.restoreSelected(player, selected)
            }, 600)
        }
        rebuilding = false
    }

    private fun releasePlayerOnly() {
        playerView?.player = null
        exoPlayer?.removeListener(this)
        exoPlayer?.removeAnalyticsListener(this)
        exoPlayer?.release()
        exoPlayer = null
        trackSelector = null
    }

    override fun attachView(container: ViewGroup) {
        detachView()
        attachedContainer = container
        val view = PlayerView(container.context).apply {
            useController = false
            layoutParams = FrameLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.MATCH_PARENT,
                Gravity.CENTER
            )
            setShutterBackgroundColor(Color.BLACK)
            setKeepContentOnPlayerReset(true)
            player = exoPlayer
            subtitleView?.apply {
                setApplyEmbeddedStyles(true)
                setApplyEmbeddedFontSizes(false)
                setStyle(
                    CaptionStyleCompat(
                        Color.WHITE,
                        Color.TRANSPARENT,
                        Color.TRANSPARENT,
                        CaptionStyleCompat.EDGE_TYPE_OUTLINE,
                        Color.BLACK,
                        null
                    )
                )
            }
        }
        playerView = view
        container.addView(view, 0)
        applyAspect(aspectMode)
        applySubtitleAppearance()
    }

    override fun detachView() {
        playerView?.player = null
        attachedContainer?.removeView(playerView)
        playerView = null
        attachedContainer = null
    }

    override fun load(
        url: String,
        headers: Map<String, String>,
        resumePositionMs: Long,
        title: String,
        fileName: String,
        externalSubtitles: List<ExternalSubSource>,
        containerHint: String,
        streamMode: String,
        fileSize: Long
    ) {
        currentTitle = title
        currentFileName = fileName
        dvFallbackTriggered = false
        droppedFrames = 0
        loadStartedMs = android.os.SystemClock.elapsedRealtime()
        firstFrameMs = -1L
        rebufferCount = 0
        bufferingSince = 0L
        bufferedWaitMs = 0L
        frameRate = 0f
        dynamicRange = ""
        audioOutput = ""
        currentContainer = containerHint.ifBlank { guessContainer(fileName, url) }
        currentStreamMode = streamMode
        currentFileSize = fileSize.coerceAtLeast(0L)
        val newTier = tierOf(currentFileSize)
        if (newTier != activeBufferTier) {
            releasePlayerOnly()
            activeBufferTier = newTier
            buildPlayer(newTier)
        }
        trackManager.mediaKey = fileName.ifBlank { title }.ifBlank { url }
        externalSubs.clear()
        externalSubs.addAll(externalSubtitles)
        videoDecoder = ""
        audioDecoder = ""
        loadInternal(url, headers, resumePositionMs, title, fileName, externalSubtitles)
    }

    private fun loadInternal(
        url: String,
        headers: Map<String, String>,
        resumePositionMs: Long,
        title: String,
        fileName: String,
        subs: List<ExternalSubSource>
    ) {
        val player = exoPlayer ?: return
        currentUrl = url
        currentHeaders = headers
        pendingResumeMs = resumePositionMs
        // OkHttpDataSource can overwrite the default request headers with its
        // factory User-Agent. Preserve the UA used to obtain a signed CDN URL.
        val streamUserAgent = headers.entries.firstOrNull {
            it.key.equals("User-Agent", ignoreCase = true)
        }?.value?.takeIf { it.isNotBlank() } ?: PlayerHttp.BROWSER_UA
        httpFactory.setUserAgent(streamUserAgent)
        httpFactory.setDefaultRequestProperties(headers)
        val mime = StreamRedirectResolver.guessMime(url, "")
        val mediaItem = MediaItem.Builder()
            .setUri(url)
            .apply { if (mime != null) setMimeType(mime) }
            .setMediaMetadata(
                androidx.media3.common.MediaMetadata.Builder()
                    .setTitle(title)
                    .setDisplayTitle(fileName.ifBlank { title })
                    .build()
            )
            .setSubtitleConfigurations(subs.map { it.toSubtitleConfig() })
            .build()
        Log.i(TAG, "load ${ResolvedStream.hostOf(url)} mime=$mime headers=${headers.keys.joinToString()} tier=$activeBufferTier targetBytes=${computeBufferParams(activeBufferTier).targetBytes}")
        player.setMediaItem(mediaItem, resumePositionMs.coerceAtLeast(0L))
        player.prepare()
        player.playWhenReady = pendingPlayWhenReady
        player.setPlaybackSpeed(playbackSpeed)
    }

    override fun play() {
        pendingPlayWhenReady = true
        exoPlayer?.play()
    }

    override fun pause() {
        pendingPlayWhenReady = false
        exoPlayer?.pause()
    }

    override fun togglePlayPause() {
        if (isPlaying()) pause() else play()
    }

    override fun seekTo(positionMs: Long) {
        val player = exoPlayer ?: return
        val duration = player.duration
        val target = if (duration > 0) positionMs.coerceIn(0, duration) else positionMs.coerceAtLeast(0)
        player.seekTo(target)
    }

    override fun seekBy(deltaMs: Long) {
        seekTo(getCurrentPositionMs() + deltaMs)
    }

    override fun setSpeed(speed: Float) {
        playbackSpeed = speed.coerceIn(0.25f, 4.0f)
        exoPlayer?.setPlaybackSpeed(playbackSpeed)
    }

    override fun setAspect(mode: AspectMode) {
        aspectMode = mode
        applyAspect(mode)
    }

    private fun applyAspect(mode: AspectMode) {
        val view = playerView ?: return
        view.resizeMode = when (mode) {
            AspectMode.ORIGINAL -> AspectRatioFrameLayout.RESIZE_MODE_FIT
            AspectMode.FILL -> AspectRatioFrameLayout.RESIZE_MODE_FILL
            AspectMode.RATIO_16_9 -> AspectRatioFrameLayout.RESIZE_MODE_FIT
            AspectMode.RATIO_4_3 -> AspectRatioFrameLayout.RESIZE_MODE_FIT
            AspectMode.CROP -> AspectRatioFrameLayout.RESIZE_MODE_ZOOM
        }
        val lp = view.layoutParams ?: return
        lp.width = ViewGroup.LayoutParams.MATCH_PARENT
        lp.height = ViewGroup.LayoutParams.MATCH_PARENT
        if (lp is FrameLayout.LayoutParams) {
            lp.gravity = Gravity.CENTER
        }
        val ratio = when (mode) {
            AspectMode.RATIO_16_9 -> 16f / 9f
            AspectMode.RATIO_4_3 -> 4f / 3f
            else -> 0f
        }
        view.setAspectRatioOverride(ratio)
        view.layoutParams = lp
    }

    override fun selectTrack(track: TrackItem) {
        val player = exoPlayer ?: return
        if (track.kind == TrackKind.TEXT && track.id == TrackManager.OFF_TRACK_ID) {
            trackManager.disableTextOnExo(player)
            val updated = trackManager.collectFromTracks(player.currentTracks)
            tracks = updated
            listener?.onTracksChanged(updated)
            return
        }
        trackManager.selectOnExo(player, track)
    }

    override fun addExternalSubtitle(source: ExternalSubSource) {
        if (externalSubs.any { it.url == source.url || it.localFilePath == source.localFilePath && !source.localFilePath.isNullOrBlank() }) {
            return
        }
        externalSubs += source
        val pos = getCurrentPositionMs()
        if (currentUrl.isNotBlank()) {
            loadInternal(currentUrl, currentHeaders, pos, currentTitle, currentFileName, externalSubs.toList())
        }
    }

    override fun setSubtitleOffsetMs(offsetMs: Long) {
        subtitleOffsetMs = offsetMs
        // Media3 1.5.1 无公开 textOffset API；偏移交给 HUD 的 Cue 展示层消费。
        applySubtitleAppearance()
    }

    override fun setSubtitleTextSizeSp(sizeSp: Float) {
        subtitleTextSizeSp = sizeSp.coerceIn(12f, 48f)
        applySubtitleAppearance()
    }

    private fun applySubtitleAppearance() {
        playerView?.subtitleView?.setFixedTextSize(TypedValue.COMPLEX_UNIT_SP, subtitleTextSizeSp)
        playerView?.subtitleView?.setBottomPaddingFraction(0.08f)
    }

    override fun setHdmiPassthrough(enabled: Boolean) {
        if (hdmiPassthrough == enabled) return
        hdmiPassthrough = enabled
        rebuildKeepingPosition()
    }

    override fun setDecodeMode(mode: DecodeMode) {
        if (decodeMode == mode) return
        decodeMode = mode
        rebuildKeepingPosition()
        emitMediaInfo()
    }

    override fun getCurrentPositionMs(): Long {
        val pos = exoPlayer?.currentPosition ?: 0L
        return if (pos < 0) 0L else pos
    }

    override fun getDurationMs(): Long {
        val duration = exoPlayer?.duration ?: 0L
        return if (duration < 0) 0L else duration
    }

    override fun getBufferedPositionMs(): Long {
        val buf = exoPlayer?.bufferedPosition ?: 0L
        return if (buf < 0) 0L else buf
    }

    override fun getBufferPercent(): Int {
        return (exoPlayer?.bufferedPercentage ?: 100).coerceIn(0, 100)
    }

    override fun isPlaying(): Boolean = exoPlayer?.isPlaying == true

    override fun expectsProgress(): Boolean = exoPlayer?.let {
        it.playWhenReady && (it.isPlaying || it.playbackState == Player.STATE_BUFFERING)
    } == true

    override fun getMediaInfo(): MediaInfoSnapshot = snapshot()

    override fun getTracks(): List<TrackItem> = tracks

    override fun getSpeed(): Float = playbackSpeed

    override fun getAspect(): AspectMode = aspectMode

    override fun getDecodeMode(): DecodeMode = decodeMode

    override fun isLooping(): Boolean = looping

    override fun setLooping(looping: Boolean) {
        this.looping = looping
        exoPlayer?.repeatMode = if (looping) Player.REPEAT_MODE_ONE else Player.REPEAT_MODE_OFF
    }

    override fun release() {
        if (released) return
        released = true
        listener = null
        onCues = null
        detachView()
        releasePlayerOnly()
        mainHandler.removeCallbacksAndMessages(null)
    }

    override fun onRenderedFirstFrame() {
        if (firstFrameMs < 0 && loadStartedMs > 0) {
            firstFrameMs = android.os.SystemClock.elapsedRealtime() - loadStartedMs
        }
    }

    override fun onPlayWhenReadyChanged(playWhenReady: Boolean, reason: Int) {
        if (exoPlayer?.playbackState == Player.STATE_BUFFERING) {
            listener?.onPlaybackStateChanged(false, true)
        }
    }

    override fun onPlaybackStateChanged(playbackState: Int) {
        val player = exoPlayer ?: return
        val buffering = playbackState == Player.STATE_BUFFERING
        if (buffering && firstFrameMs >= 0L && bufferingSince == 0L) {
            bufferingSince = android.os.SystemClock.elapsedRealtime()
            rebufferCount++
        } else if (!buffering && bufferingSince > 0L) {
            bufferedWaitMs += android.os.SystemClock.elapsedRealtime() - bufferingSince
            bufferingSince = 0L
        }
        val playing = player.playWhenReady && playbackState == Player.STATE_READY
        listener?.onPlaybackStateChanged(playing, buffering)
        if (playbackState == Player.STATE_ENDED) {
            listener?.onPlaybackEnded()
        }
        if (playbackState == Player.STATE_READY) {
            emitMediaInfo()
        }
    }

    override fun onIsPlayingChanged(isPlaying: Boolean) {
        val buffering = exoPlayer?.playbackState == Player.STATE_BUFFERING
        listener?.onPlaybackStateChanged(isPlaying, buffering)
    }

    override fun onTracksChanged(tracks: Tracks) {
        if (config.tvPlayback && config.dolbyVisionPolicy == DolbyVisionPolicy.AUTO &&
            !tracks.isTypeSelected(C.TRACK_TYPE_VIDEO)) {
            val videoGroups = tracks.groups.filter { it.type == C.TRACK_TYPE_VIDEO }
            if (videoGroups.isNotEmpty() && videoGroups.all { group ->
                    (0 until group.length).all { group.getTrackFormat(it).sampleMimeType == MimeTypes.VIDEO_DOLBY_VISION }
                }) maybeRequestMpvFallbackForDv()
        }
        val list = trackManager.collectFromTracks(tracks)
        this.tracks = list
        captureFormatInfo()
        listener?.onTracksChanged(list)
        emitMediaInfo()
    }

    override fun onPlayerError(error: PlaybackException) {
        val http = generateSequence(error as Throwable) { it.cause }
            .filterIsInstance<HttpDataSource.InvalidResponseCodeException>()
            .firstOrNull()
        val message = buildString {
            append(error.errorCodeName)
            http?.let {
                append(" HTTP ").append(it.responseCode)
                append(" ").append(it.dataSpec.uri.host)
            }
            val causeMsg = error.cause?.message?.takeIf { it.isNotBlank() }
            if (causeMsg != null && causeMsg != error.errorCodeName) {
                append(" | ").append(causeMsg)
            }
        }
        Log.e(TAG, "ExoPlayer error: $message", error)
        val renderer = error as? ExoPlaybackException
        val mime = renderer?.rendererFormat?.sampleMimeType
        val fault = when (error.errorCode) {
            in 2000..2999, in 3000..3999 -> PlaybackFault.SOURCE
            in 5000..5999 -> PlaybackFault.AUDIO
            in 4000..4999 -> when {
                mime?.startsWith("audio/") == true || renderer?.rendererName?.contains("Audio") == true ->
                    PlaybackFault.AUDIO
                mime?.startsWith("video/") == true || renderer?.rendererName?.contains("Video") == true ->
                    PlaybackFault.VIDEO
                else -> PlaybackFault.OTHER
            }
            else -> PlaybackFault.OTHER
        }
        listener?.onPlayerError(message, fault)
    }

    override fun onVideoInputFormatChanged(
        eventTime: AnalyticsListener.EventTime,
        format: Format,
        decoderReuseEvaluation: DecoderReuseEvaluation?
    ) {
        if (format.frameRate > 0) frameRate = format.frameRate
        val dv = format.sampleMimeType == MimeTypes.VIDEO_DOLBY_VISION
        dynamicRange = when {
            dv -> "Dolby Vision"
            format.colorInfo?.colorTransfer == C.COLOR_TRANSFER_ST2084 -> "HDR · PQ"
            format.colorInfo?.colorTransfer == C.COLOR_TRANSFER_HLG -> "HDR · HLG"
            format.colorInfo?.colorTransfer == C.COLOR_TRANSFER_SDR -> "SDR"
            else -> ""
        }
        emitMediaInfo()
        if (dv && config.dolbyVisionPolicy == DolbyVisionPolicy.AUTO) {
            val caps = DolbyVisionCapability.detect(appContext)
            val native = caps.supportsTrueDolbyVision && (!config.tvPlayback || runCatching {
                MediaCodecUtil.getDecoderInfos(MimeTypes.VIDEO_DOLBY_VISION, false, false)
                    .any { it.hardwareAccelerated && it.isFormatSupported(format) }
            }.getOrDefault(true))
            if (!native) {
                maybeRequestMpvFallbackForDv()
            }
        }
    }

    private fun maybeRequestMpvFallbackForDv() {
        if (dvFallbackTriggered) return
        // 来自已识别的 Dolby Vision 轨道，无需依赖文件名。
        val source = currentUrl
        dvFallbackTriggered = true
        mainHandler.post {
            if (!released && source == currentUrl && dvFallbackTriggered) onRequestMpvFallback?.invoke()
        }
    }

    override fun onVideoSizeChanged(videoSize: VideoSize) {
        if (videoSize.width > 0 && videoSize.height > 0) {
            videoWidth = videoSize.width
            videoHeight = videoSize.height
            pixelWidthHeightRatio = if (videoSize.pixelWidthHeightRatio > 0f) {
                videoSize.pixelWidthHeightRatio
            } else {
                1f
            }
            listener?.onVideoSizeChanged(VideoSizeInfo(videoSize.width, videoSize.height))
            emitMediaInfo()
            applyAspect(aspectMode)
        }
    }

    override fun onCues(cueGroup: CueGroup) {
        val text = cueGroup.cues.mapNotNull { it.text }.joinToString("\n")
        onCues?.invoke(text)
    }

    override fun onVideoDecoderInitialized(
        eventTime: AnalyticsListener.EventTime,
        decoderName: String,
        initializedTimestampMs: Long,
        initializationDurationMs: Long
    ) {
        videoDecoder = decorateDecoderName(decoderName)
        emitMediaInfo()
    }

    override fun onAudioDecoderInitialized(
        eventTime: AnalyticsListener.EventTime,
        decoderName: String,
        initializedTimestampMs: Long,
        initializationDurationMs: Long
    ) {
        audioDecoder = decorateDecoderName(decoderName)
        emitMediaInfo()
    }

    override fun onBandwidthEstimate(
        eventTime: AnalyticsListener.EventTime,
        totalLoadTimeMs: Int,
        totalBytesLoaded: Long,
        bitrateEstimate: Long
    ) {
        val bytesPerSec = (bitrateEstimate / 8L).coerceAtLeast(0L)
        listener?.onNetworkSpeed(bytesPerSec)
    }

    private fun captureFormatInfo() {
        val player = exoPlayer ?: return
        player.currentTracks.groups.forEach { group ->
            for (i in 0 until group.length) {
                if (!group.isTrackSelected(i)) continue
                val format = group.getTrackFormat(i)
                when (group.type) {
                    C.TRACK_TYPE_VIDEO -> {
                        videoCodec = format.codecs
                            ?: format.sampleMimeType?.substringAfter('/')
                            ?: videoCodec
                        if (format.frameRate > 0f) {
                            frameRate = format.frameRate
                        }
                        if (format.bitrate != Format.NO_VALUE && format.bitrate > 0) {
                            bitrate = format.bitrate.toLong()
                        }
                        if (format.width > 0) videoWidth = format.width
                        if (format.height > 0) videoHeight = format.height
                    }
                    C.TRACK_TYPE_AUDIO -> {
                        audioCodec = format.codecs
                            ?: format.sampleMimeType?.substringAfter('/')
                            ?: audioCodec
                    }
                }
            }
        }
    }

    private fun decorateDecoderName(name: String): String {
        val lower = name.lowercase(Locale.ROOT)
        val tag = when {
            "ffmpeg" in lower -> "FFmpeg 软解"
            lower.startsWith("c2.android") || "omx.google" in lower || "swcodec" in lower -> "软解"
            else -> "硬解"
        }
        return "$name [$tag]"
    }

    private fun snapshot(): MediaInfoSnapshot {
        val dur = getDurationMs()
        val effectiveBitrate = when {
            bitrate > 0L -> bitrate
            currentFileSize > 0L && dur > 1000L -> (currentFileSize * 8000L) / dur
            else -> 0L
        }
        return MediaInfoSnapshot(
            title = currentTitle,
            fileName = currentFileName,
            width = videoWidth,
            height = videoHeight,
            videoCodec = videoCodec,
            audioCodec = audioCodec,
            frameRate = frameRate,
            bitrate = effectiveBitrate,
            container = currentContainer,
            decoderVideo = videoDecoder,
            decoderAudio = audioDecoder,
            streamMode = currentStreamMode,
            kernel = kernel.label,
            decodeMode = decodeMode.label,
            fileSize = currentFileSize
        )
    }

    private fun emitMediaInfo() {
        listener?.onMediaInfo(snapshot())
    }

    private fun guessContainer(fileName: String, url: String): String {
        val source = fileName.ifBlank { url }
        val ext = source.substringAfterLast('.', "").substringBefore('?').lowercase(Locale.ROOT)
        return ext.takeIf { it.length in 2..5 }.orEmpty()
    }

    private fun ExternalSubSource.toSubtitleConfig(): MediaItem.SubtitleConfiguration {
        val uri = localFilePath?.takeIf { it.isNotBlank() }?.let { Uri.fromFile(java.io.File(it)) }
            ?: Uri.parse(url)
        val mime = mimeType?.takeIf { it.isNotBlank() }
            ?: TrackFormatter.subtitleMimeFromPath(localFilePath ?: url)
        return MediaItem.SubtitleConfiguration.Builder(uri)
            .setMimeType(mime)
            .setLabel(title)
            .build()
    }

    private fun PlayerView.setAspectRatioOverride(ratio: Float) {
        // 16:9 / 4:3 通过强制 contentFrame 比例实现；<=0 表示交还视频原始比例。
        val frame = getChildAt(0) as? AspectRatioFrameLayout ?: return
        if (ratio > 0f) {
            frame.setAspectRatio(ratio)
        } else if (videoWidth > 0 && videoHeight > 0) {
            val natural = (videoWidth.toFloat() * pixelWidthHeightRatio) / videoHeight.toFloat()
            frame.setAspectRatio(natural)
        }
    }

    companion object {
        private const val TAG = "MoonCastExo"
    }
}
