/*
 * Copyright (C) 2024 FongMi
 * SPDX-License-Identifier: GPL-3.0-only
 *
 * Adapted from FongMi/TV leanback VideoActivity HUD（方向键快进退、菜单键抽屉、焦点控制）.
 * Modifications © MoonCast.
 */
package com.mooncast.player.ui

import android.view.KeyEvent
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.SeekBar
import android.widget.ImageView
import android.widget.TextView
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.isVisible
import androidx.fragment.app.FragmentActivity
import com.mooncast.player.BuildConfig
import com.mooncast.player.PlayerConfig
import com.mooncast.player.PlayerEngine
import com.mooncast.player.R
import com.mooncast.player.TrackKind
import com.mooncast.player.engine.ExoEngine

/**
 * TV 专用双层遥控器 HUD：常用操作 + 高级播放设置。
 *
 * 确认键播放/暂停，左右短按 ±10s，长按连进退，菜单键/下键呼出底栏。
 */
class TvVodController(
    activity: FragmentActivity,
    private val overlay: ViewGroup
) : BasePlayerController(activity) {

    private val root: View = LayoutInflater.from(activity)
        .inflate(R.layout.view_player_tv_control, overlay, true)
        .let { overlay.findViewById(R.id.tv_root) }

    private val settingsRow: View = root.findViewById(R.id.tv_settings_row)
    private val btnSettings: TextView = root.findViewById(R.id.tv_player_settings)
    private val btnInfo: TextView = root.findViewById(R.id.tv_player_info)
    private val btnDelay: TextView = root.findViewById(R.id.tv_audio_delay)
    private val btnDanmakuSettings: TextView = root.findViewById(R.id.tv_danmaku_settings)
    private val btnRefresh: TextView = root.findViewById(R.id.btn_refresh)
    private val btnQuality: TextView = root.findViewById(R.id.btn_quality)
    private val btnSubtitle: TextView = root.findViewById(R.id.btn_subtitle)
    private val btnDanmaku: TextView? = root.findViewById(R.id.btn_danmaku)
    private val btnAudio: TextView = root.findViewById(R.id.btn_audio)
    private val btnVideo: TextView = root.findViewById(R.id.btn_video)
    private val btnEpisode: TextView = root.findViewById(R.id.btn_episode)
    private val txtGesture: TextView = root.findViewById(R.id.txt_gesture)
    private val hideGesture = Runnable { txtGesture.isVisible = false }

    override val tvControls: Boolean get() = true
    private var lastPrimary: View? = null
    private var danmakuDownAt: Long? = null
    var onSeekCommitted: (() -> Unit)? = null
    private val preview = TvSeekPreview()
    private var pendingKey = KeyEvent.KEYCODE_UNKNOWN
    private val commitSeek = Runnable { finishKeySeek(true) }

    /** 焦点是否停在底部操作条（音轨 / 选集 / 清晰度 …）上。 */
    private var actionFocused: Boolean = false
    private var controlTopInset: Int = -1
    private var controlBottomInset: Int = -1

    private val primaryViews: List<View> by lazy {
        listOfNotNull(btnPrev, btnPlay, btnNext, btnEpisode, btnQuality, btnSpeed,
            btnSubtitle, btnAudio, btnDanmaku, btnSettings, btnInfo)
    }
    private val advancedViews: List<View> by lazy {
        listOfNotNull(btnKernel?.takeIf { BuildConfig.HAS_MPV }, btnDecode, btnAspect,
            btnRefresh, btnLoop, btnVideo, btnDelay, btnDanmakuSettings)
    }
    private val actionViews: List<View> by lazy { primaryViews + advancedViews }

    private fun closeSettings() {
        settingsRow.isVisible = false
        btnSettings.isSelected = false
    }

    private fun toggleSettings() {
        if (settingsRow.isVisible) {
            closeSettings()
            btnSettings.requestFocus()
        } else {
            settingsRow.isVisible = true
            btnSettings.isSelected = true
            advancedViews.firstOrNull { it.isShown && it.isEnabled }?.requestFocus()
        }
    }

    init {
        txtTitle = root.findViewById(R.id.txt_title)
        txtResolution = root.findViewById(R.id.txt_resolution)
        txtClock = root.findViewById(R.id.txt_clock)
        txtPosition = root.findViewById(R.id.txt_position)
        txtDuration = root.findViewById(R.id.txt_duration)
        txtNetSpeed = root.findViewById(R.id.txt_net_speed)
        txtSubtitle = root.findViewById(R.id.txt_subtitle)
        seekBar = root.findViewById(R.id.seek_bar)
        progressLoading = root.findViewById(R.id.progress_loading)
        btnPrev = root.findViewById<ImageView>(R.id.btn_prev)
        btnPlay = root.findViewById<ImageView>(R.id.btn_play)
        btnNext = root.findViewById<ImageView>(R.id.btn_next)
        btnKernel = root.findViewById(R.id.btn_kernel)
        if (!BuildConfig.HAS_MPV) btnKernel?.isVisible = false
        btnDecode = root.findViewById(R.id.btn_decode)
        btnSpeed = root.findViewById(R.id.btn_speed)
        btnAspect = root.findViewById(R.id.btn_aspect)
        btnLoop = root.findViewById(R.id.btn_loop)
        controlTop = root.findViewById(R.id.control_top)
        controlBottom = root.findViewById(R.id.control_bottom)
        applyWindowInsets(root)
        bindClicks()
        bindSeek()
        bindActionFocus()
        root.isFocusableInTouchMode = true
        root.requestFocus()
    }

    /** 记录操作条焦点，焦点在操作条上时不抢遥控器方向键与确认键。 */
    private fun bindActionFocus() {
        val listener = View.OnFocusChangeListener { view, focused ->
            if (focused && view in primaryViews) lastPrimary = view
            actionFocused = focused || actionViews.any { it.isFocused }
            if (focused && !hudVisible) setHudVisible(true)
            if (!actionFocused && hudVisible) scheduleHide()
        }
        actionViews.forEach { it.setOnFocusChangeListener(listener) }
    }

    override fun canAutoHideHud(): Boolean = !actionFocused

    override fun applyWindowInsets(root: View) {
        ViewCompat.setOnApplyWindowInsetsListener(root) { _, insets ->
            val bars = insets.getInsets(WindowInsetsCompat.Type.systemBars())
            // TV 沉浸式全屏下保留原有 XML padding，状态栏 insets 只做叠加，避免顶部标题被裁切
            controlTop?.let { top ->
                if (controlTopInset < 0) controlTopInset = top.paddingTop
                val padTop = controlTopInset + bars.top
                if (top.paddingTop != padTop) {
                    top.setPadding(top.paddingLeft, padTop, top.paddingRight, top.paddingBottom)
                }
            }
            controlBottom?.let { bottom ->
                if (controlBottomInset < 0) controlBottomInset = bottom.paddingBottom
                bottom.setPadding(
                    bottom.paddingLeft,
                    bottom.paddingTop,
                    bottom.paddingRight,
                    controlBottomInset + bars.bottom
                )
            }
            insets
        }
        root.requestApplyInsets()
    }

    override fun bind(engine: PlayerEngine, callbacks: Callbacks) {
        super.bind(engine, callbacks)
        // EXO 已通过 PlayerView.subtitleView 渲染文字与 PGS 字幕，移除重复 txtSubtitle 叠加。
        txtSubtitle?.text = ""
        txtSubtitle?.isVisible = false
        if (engine is ExoEngine) {
            engine.onCues = null
        }
    }

    /**
     * 由宿主 Activity 在 dispatchKeyEvent / onKeyDown 中转发。
     * @return true 表示已消费。
     */
    fun onKeyEvent(event: KeyEvent): Boolean {
        if (event.action != KeyEvent.ACTION_DOWN && event.action != KeyEvent.ACTION_UP) {
            return false
        }
        val confirm = event.keyCode == KeyEvent.KEYCODE_DPAD_CENTER || event.keyCode == KeyEvent.KEYCODE_ENTER
        if (!confirm && event.action == KeyEvent.ACTION_DOWN) danmakuDownAt = null
        if (confirm && btnDanmaku?.isFocused == true && hudVisible) {
            if (event.action == KeyEvent.ACTION_DOWN) {
                if (event.repeatCount == 0) danmakuDownAt = event.eventTime
            } else {
                val start = danmakuDownAt
                danmakuDownAt = null
                if (!event.isCanceled && start != null) {
                    if (event.eventTime - start >= android.view.ViewConfiguration.getLongPressTimeout()) {
                        btnDanmaku.performLongClick()
                    } else btnDanmaku.performClick()
                }
            }
            return true
        }
        if (event.action == KeyEvent.ACTION_UP) {
            if (event.keyCode == pendingKey && preview.target != null) {
                finishKeySeek(!event.isCanceled)
                return true
            }
            // 操作条上的确认键已在下按时直接触发点击，抬起不再交给焦点项，避免重复触发
            if (hudVisible && actionFocused &&
                (event.keyCode == KeyEvent.KEYCODE_DPAD_CENTER || event.keyCode == KeyEvent.KEYCODE_ENTER)
            ) {
                return true
            }
            return false
        }
        if (preview.target != null && event.keyCode != pendingKey) {
            finishKeySeek(event.keyCode != KeyEvent.KEYCODE_BACK)
        }
        if (event.repeatCount > 0 && (event.keyCode == KeyEvent.KEYCODE_BACK ||
                event.keyCode == KeyEvent.KEYCODE_DPAD_UP || event.keyCode == KeyEvent.KEYCODE_MENU)) return true
        // 焦点在底部操作条上时，方向键交给焦点系统、确认键交给按钮自己，
        // 否则左右会被当成快进快退、确认会被当成播放暂停，操作项永远点不动。
        if (hudVisible && actionFocused) {
            when (event.keyCode) {
                KeyEvent.KEYCODE_DPAD_LEFT, KeyEvent.KEYCODE_DPAD_RIGHT -> {
                    val row = if (advancedViews.any { it.isFocused }) advancedViews else primaryViews
                    val visible = row.filter { it.isShown && it.isEnabled }
                    val index = visible.indexOfFirst { it.isFocused }
                    if (index >= 0 && visible.isNotEmpty()) {
                        val step = if (event.keyCode == KeyEvent.KEYCODE_DPAD_RIGHT) 1 else -1
                        visible[(index + step + visible.size) % visible.size].requestFocus()
                    }
                    return true
                }
                KeyEvent.KEYCODE_DPAD_DOWN -> {
                    if (settingsRow.isVisible && primaryViews.any { it.isFocused }) {
                        advancedViews.firstOrNull { it.isShown && it.isEnabled }?.requestFocus()
                    }
                    return true
                }
                KeyEvent.KEYCODE_DPAD_CENTER,
                KeyEvent.KEYCODE_ENTER -> {
                    // 直接触发焦点项点击：走系统默认链路在部分固件上不会回调 onClick
                    if (event.repeatCount == 0) {
                        actionViews.firstOrNull { it.isFocused }?.performClick()
                    }
                    return true
                }
                KeyEvent.KEYCODE_DPAD_UP, KeyEvent.KEYCODE_BACK -> {
                    if (settingsRow.isVisible) {
                        closeSettings()
                        btnSettings.requestFocus()
                    } else {
                        root.requestFocus()
                        setHudVisible(false)
                    }
                    return true
                }
            }
        }
        when (event.keyCode) {
            KeyEvent.KEYCODE_DPAD_CENTER,
            KeyEvent.KEYCODE_ENTER,
            KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE -> {
                if (event.repeatCount == 0) {
                    if (!hudVisible) setHudVisible(true)
                    onPlayPause()
                }
                return true
            }
            KeyEvent.KEYCODE_MEDIA_PLAY -> {
                engine?.play()
                return true
            }
            KeyEvent.KEYCODE_MEDIA_PAUSE -> {
                engine?.pause()
                return true
            }
            KeyEvent.KEYCODE_DPAD_LEFT,
            KeyEvent.KEYCODE_MEDIA_REWIND -> {
                seekByKey(-PlayerConfig.SEEK_STEP_MS, event)
                return true
            }
            KeyEvent.KEYCODE_DPAD_RIGHT,
            KeyEvent.KEYCODE_MEDIA_FAST_FORWARD -> {
                seekByKey(PlayerConfig.SEEK_STEP_MS, event)
                return true
            }
            KeyEvent.KEYCODE_DPAD_DOWN,
            KeyEvent.KEYCODE_MENU -> {
                setHudVisible(true)
                (lastPrimary?.takeIf { it.isShown && it.isEnabled } ?: btnPlay)?.requestFocus()
                return true
            }
            KeyEvent.KEYCODE_DPAD_UP -> {
                setHudVisible(true)
                return true
            }
            KeyEvent.KEYCODE_BACK -> {
                if (hudVisible) {
                    closeSettings()
                    root.requestFocus()
                    setHudVisible(false)
                    return true
                }
                callbacks?.onBack()
                return true
            }
            KeyEvent.KEYCODE_INFO -> {
                showMediaInfo()
                return true
            }
        }
        return false
    }

    // 连按期间只更新预览。松键后一次提交，固件漏发抬键时由超时兜底。
    private fun seekByKey(deltaMs: Long, event: KeyEvent) {
        val player = engine ?: return
        val duration = player.getDurationMs()
        val base = preview.target ?: player.getCurrentPositionMs()
        val target = preview.advance(base, duration, deltaMs, event.repeatCount, event.eventTime) ?: return
        if (!hudVisible) setHudVisible(true)
        if (!seeking) onSeekStart()
        pendingKey = event.keyCode
        val formatted = formatTime(target)
        txtGesture.text = (if (deltaMs > 0) "▶  " else "◀  ") + formatted
        txtGesture.isVisible = true
        txtPosition?.text = formatted
        if (duration > 0L) seekBar?.progress = (target * 1000L / duration).toInt()
        handler.removeCallbacks(hideGesture)
        handler.removeCallbacks(commitSeek)
        handler.postDelayed(commitSeek, if (event.repeatCount == 0) 850L else 350L)
    }

    private fun finishKeySeek(commit: Boolean) {
        if (preview.target == null) return
        val target = preview.finish(commit)
        handler.removeCallbacks(commitSeek)
        pendingKey = KeyEvent.KEYCODE_UNKNOWN
        seeking = false
        invalidateProgressTime()
        if (target != null) {
            engine?.seekTo(target)
            onSeekCommitted?.invoke()
        }
        if (commit) handler.postDelayed(hideGesture, 400L) else hideGesture.run()
        scheduleHide()
    }

    fun cancelKeySeek() {
        danmakuDownAt = null
        finishKeySeek(false)
        handler.removeCallbacks(hideGesture)
        hideGesture.run()
    }

    override fun release() {
        onSeekCommitted = null
        cancelKeySeek()
        controlBottom?.animate()?.cancel()
        super.release()
    }

    private fun bindClicks() {
        btnPlay?.setOnClickListener { onPlayPause() }
        btnPrev?.setOnClickListener { callbacks?.onPrev() }
        btnNext?.setOnClickListener { callbacks?.onNext() }
        btnSettings.setOnClickListener { toggleSettings() }
        btnInfo.setOnClickListener { showMediaInfo() }
        btnDelay.setOnClickListener { callbacks?.onAudioDelay() }
        btnDanmakuSettings.text = "弹幕与跳过"
        btnDanmakuSettings.setOnClickListener { callbacks?.onDanmakuSettings() }
        btnKernel?.setOnClickListener { engine?.kernel?.let { callbacks?.onKernelToggle(it) } }
        btnDecode?.setOnClickListener { toggleDecode() }
        btnSpeed?.setOnClickListener { cycleSpeed() }
        btnAspect?.setOnClickListener { cycleAspect() }
        btnRefresh.setOnClickListener { callbacks?.onRefresh() }
        btnLoop?.setOnClickListener { toggleLoop() }
        btnQuality.setOnClickListener { callbacks?.onQuality() }
        btnSubtitle.setOnClickListener { showTracks(TrackKind.TEXT) }
        btnDanmaku?.setOnClickListener { callbacks?.onDanmakuToggle() }
        btnDanmaku?.setOnLongClickListener {
            callbacks?.onDanmakuSettings()
            true
        }
        btnAudio.setOnClickListener { showTracks(TrackKind.AUDIO) }
        btnVideo.setOnClickListener { showTracks(TrackKind.VIDEO) }
        btnEpisode.setOnClickListener { callbacks?.onEpisode() }
    }

    override fun setDanmakuLabel(on: Boolean) {
        btnDanmaku?.text = activity.getString(
            if (on) R.string.player_danmaku_on else R.string.player_danmaku_off
        )
    }

    private fun bindSeek() {
        seekBar?.setOnSeekBarChangeListener(object : SeekBar.OnSeekBarChangeListener {
            override fun onProgressChanged(seekBar: SeekBar?, progress: Int, fromUser: Boolean) {
                onSeekChanged(progress, fromUser)
            }

            override fun onStartTrackingTouch(seekBar: SeekBar?) = onSeekStart()
            override fun onStopTrackingTouch(seekBar: SeekBar?) = onSeekStop(seekBar?.progress ?: 0)
        })
    }
}
