package com.mooncast.app.tv

import android.content.Context
import android.content.Intent
import android.os.Bundle
import android.widget.Button
import android.widget.TextView
import androidx.appcompat.app.AppCompatActivity
import androidx.lifecycle.lifecycleScope
import com.mooncast.app.R
import com.mooncast.app.BuildConfig
import com.mooncast.app.update.AppUpdateManager
import com.mooncast.app.update.UpdateCheckResult
import com.mooncast.app.update.UpdateDialog
import android.view.View
import android.view.KeyEvent
import com.mooncast.player.PlayerKernel
import kotlinx.coroutines.launch

/**
 * 大屏设置：当前线路、默认内核 EXO/MPV、HDMI 音频直通、退出登录。
 * 绝不出现「切换手机/TV 形态」。
 */
class TvSettingsActivity : AppCompatActivity() {

    private val services by lazy { tvServices() }
    private val updateManager by lazy { AppUpdateManager(this, services.prefs, services.api.httpClient) }
    private val updateDialog by lazy { UpdateDialog(this, services.prefs, updateManager, this) }

    private lateinit var lineView: TextView
    private lateinit var accountView: TextView
    private lateinit var lanBtn: Button
    private lateinit var syncBtn: Button
    private lateinit var exoBtn: Button
    private lateinit var mpvBtn: Button
    private lateinit var hdmiBtn: Button
    private lateinit var threadsBtn: Button
    private lateinit var colorToneBtn: Button
    private lateinit var logoutBtn: Button
    private lateinit var checkUpdateBtn: Button
    private lateinit var autoUpdateBtn: Button

    private var section = 0
    private lateinit var categories: List<Button>
    private lateinit var options: List<List<Button>>
    private var accountJob: kotlinx.coroutines.Job? = null
    private var reconnecting = false

    override fun attachBaseContext(newBase: android.content.Context) {
        super.attachBaseContext(TvDisplayScale.wrap(newBase))
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_tv_settings)
        fadeInContent()
        applyTvInsets(findViewById(R.id.settings_root))
        val menu = findViewById<View>(R.id.settings_menu)
        val designWidth = resources.getDimensionPixelSize(R.dimen.tv_search_left_width)
        findViewById<View>(R.id.settings_columns).addOnLayoutChangeListener { v, _, _, _, _, _, _, _, _ ->
            val width = TvRail.sidePanelWidth(
                v.width - v.paddingStart - v.paddingEnd, v.height - v.paddingBottom, designWidth
            )
            if (width > 0 && menu.layoutParams.width != width) {
                menu.layoutParams = menu.layoutParams.apply { this.width = width }
            }
        }
        TvRail.bind(this, TvRail.TAB_SETTINGS) { categories[section].requestFocus() }

        lineView = findViewById(R.id.settings_line)
        accountView = findViewById(R.id.settings_account)
        lanBtn = findViewById(R.id.settings_lan)
        syncBtn = findViewById(R.id.settings_sync)
        exoBtn = findViewById(R.id.settings_kernel_exo)
        mpvBtn = findViewById(R.id.settings_kernel_mpv)
        hdmiBtn = findViewById(R.id.settings_hdmi)
        threadsBtn = findViewById(R.id.settings_threads)
        colorToneBtn = findViewById(R.id.settings_color_tone)
        logoutBtn = findViewById(R.id.settings_logout)
        checkUpdateBtn = findViewById(R.id.settings_check_update)
        autoUpdateBtn = findViewById(R.id.settings_auto_update)
        val buildLabel = if (BuildConfig.BUILD_NUMBER > 0) BuildConfig.BUILD_NUMBER.toString() else "本地构建"
        findViewById<TextView>(R.id.settings_version).text = "当前版本：v${BuildConfig.VERSION_NAME} · Build $buildLabel"
        findViewById<TextView>(R.id.settings_commit).text = "Git Commit：${BuildConfig.GIT_COMMIT.take(12)}"
        checkUpdateBtn.setOnClickListener { checkUpdate() }
        autoUpdateBtn.setOnClickListener {
            services.prefs.autoUpdateEnabled = !services.prefs.autoUpdateEnabled
            if (services.prefs.autoUpdateEnabled) services.prefs.lastUpdateCheckMs = 0L
            bindAutoUpdate()
        }
        bindAutoUpdate()

        if (BuildConfig.IS_LEGACY_TV) {
            mpvBtn.visibility = View.GONE
            colorToneBtn.visibility = View.GONE
        }

        lanBtn.setOnClickListener {
            TvPairingActivity.start(this, showLanManual = true)
        }
        syncBtn.setOnClickListener { reconnect() }
        exoBtn.setOnClickListener { setKernel(PlayerKernel.EXO) }
        mpvBtn.setOnClickListener { setKernel(PlayerKernel.MPV) }
        hdmiBtn.setOnClickListener { toggleHdmi() }
        val rateBtn = findViewById<Button>(R.id.settings_rate_match)
        fun bindRate() {
            rateBtn.text = "自动匹配刷新率：" + if (services.prefs.tvMatchFrameRate) "开" else "关"
        }
        bindRate()
        rateBtn.setOnClickListener {
            services.prefs.tvMatchFrameRate = !services.prefs.tvMatchFrameRate
            bindRate()
            if (services.prefs.tvMatchFrameRate) tvToast("仅匹配同分辨率模式，切换时电视可能短暂黑屏")
        }
        val audioBtn = findViewById<Button>(R.id.settings_audio_preference)
        fun bindAudio() {
            audioBtn.text = "音轨偏好：" + com.mooncast.player.track.AudioTrackPolicy.optionLabel(services.prefs.preferredAudioKeyword)
        }
        bindAudio()
        audioBtn.setOnClickListener {
            val options = com.mooncast.player.track.AudioTrackPolicy.options
            androidx.appcompat.app.AlertDialog.Builder(this)
                .setTitle("全局音轨偏好")
                .setSingleChoiceItems(options.map { it.second }.toTypedArray(),
                    options.indexOfFirst { it.first == services.prefs.preferredAudioKeyword }) { dialog, which ->
                    services.prefs.preferredAudioKeyword = options[which].first
                    bindAudio()
                    dialog.dismiss()
                }.setNegativeButton("取消", null).show()
        }
        threadsBtn.setOnClickListener { cycleThreads() }
        colorToneBtn.setOnClickListener {
            services.prefs.colorToneMode = services.prefs.colorToneMode.toggle()
            colorToneBtn.text = "MPV 色彩映射：${services.prefs.colorToneMode.label}"
            tvToast("MPV 色彩映射已切换为 ${services.prefs.colorToneMode.label}")
        }
        logoutBtn.setOnClickListener {
            val dialog = androidx.appcompat.app.AlertDialog.Builder(this)
                .setTitle("退出当前账号？")
                .setMessage("退出后需要重新登录才能继续观看。")
                .setNegativeButton("取消", null)
                .setPositiveButton("退出登录") { _, _ -> logout() }
                .show()
            dialog.getButton(android.content.DialogInterface.BUTTON_NEGATIVE).requestFocus()
        }

        bindKernel()
        bindHdmi()
        bindThreads()
        colorToneBtn.text = "MPV 色彩映射：${services.prefs.colorToneMode.label}"
        categories = listOf(R.id.section_account, R.id.section_engine, R.id.section_advanced,
            R.id.section_version, R.id.section_exit).map { findViewById<Button>(it) }
        options = listOf(listOf(lanBtn, syncBtn), listOf(exoBtn, mpvBtn),
            listOf(hdmiBtn, rateBtn, audioBtn, threadsBtn, colorToneBtn), listOf(checkUpdateBtn, autoUpdateBtn),
            listOf(logoutBtn))
        bindSections(savedInstanceState?.getInt("section") ?: 0)
        if (intent.getBooleanExtra(EXTRA_FOCUS_RAIL, false) && savedInstanceState == null) {
            findViewById<View>(R.id.rail_settings).requestFocus()
        } else {
            categories[section].requestFocus()
        }
    }

    private fun bindSections(initial: Int) {
        val panels = listOf(R.id.panel_account, R.id.panel_engine, R.id.panel_advanced,
            R.id.panel_version, R.id.panel_exit).map { findViewById<View>(it) }
        val scroll = findViewById<android.widget.ScrollView>(R.id.settings_options)
        val remembered = arrayOfNulls<Button>(panels.size)
        fun select(index: Int) {
            val changed = index != section
            section = index
            categories.forEachIndexed { i, button ->
                button.isSelected = i == index
                panels[i].visibility = if (i == index) View.VISIBLE else View.GONE
            }
            if (changed) {
                scroll.scrollTo(0, 0)
                val panel = panels[index]
                panel.animate().cancel()
                panel.translationX = 10f * resources.displayMetrics.density
                panel.animate().translationX(0f).setDuration(145L).start()
            }
        }
        categories.forEachIndexed { index, tab ->
            tab.setOnFocusChangeListener { _, focused -> if (focused) select(index) }
            tab.setOnClickListener {
                select(index)
                val candidate = remembered[index]?.takeIf { it.isEnabled && it.visibility == View.VISIBLE }
                    ?: options[index].firstOrNull { it.isSelected && it.visibility == View.VISIBLE && it.isEnabled }
                    ?: options[index].firstOrNull { it.visibility == View.VISIBLE && it.isEnabled }
                candidate?.requestFocus()
            }
            tab.setOnKeyListener { _, key, event ->
                if (event.action != KeyEvent.ACTION_DOWN) return@setOnKeyListener false
                when (key) {
                    KeyEvent.KEYCODE_DPAD_RIGHT -> {
                        if (event.repeatCount == 0) tab.performClick()
                        true
                    }
                    KeyEvent.KEYCODE_DPAD_UP -> if (index == 0) TvRail.focusCurrent(this, R.id.rail_settings)
                        else categories[index - 1].requestFocus()
                    KeyEvent.KEYCODE_DPAD_DOWN -> categories.getOrNull(index + 1)?.requestFocus() ?: true
                    else -> false
                }
            }
            options[index].forEach { option ->
                option.setOnFocusChangeListener { _, focused -> if (focused) remembered[index] = option }
                option.setOnKeyListener { _, key, event ->
                    if (event.action != KeyEvent.ACTION_DOWN) return@setOnKeyListener false
                    when (key) {
                        KeyEvent.KEYCODE_DPAD_LEFT -> if (option === mpvBtn) exoBtn.requestFocus() else tab.requestFocus()
                        KeyEvent.KEYCODE_DPAD_RIGHT -> if (option === exoBtn && mpvBtn.isShown) mpvBtn.requestFocus() else true
                        else -> false
                    }
                }
            }
        }
        select(initial.coerceIn(categories.indices))
    }

    override fun onSaveInstanceState(outState: Bundle) {
        outState.putInt("section", section)
        super.onSaveInstanceState(outState)
    }

    override fun onBackPressed() {
        if (options[section].any { it.hasFocus() }) {
            categories[section].requestFocus()
            return
        }
        if (TvRail.focusCurrent(this, R.id.rail_settings)) return
        super.onBackPressed()
    }

    override fun onResume() {
        super.onResume()
        updateDialog.onResumeRetryInstall()
        bindLine()
        loadAccount()
    }

    override fun onDestroy() {
        updateDialog.dismiss()
        super.onDestroy()
    }

    private fun bindAutoUpdate() {
        val enabled = services.prefs.autoUpdateEnabled
        autoUpdateBtn.isSelected = enabled
        autoUpdateBtn.text = if (enabled) "自动检查更新：开启" else "自动检查更新：关闭"
    }

    private fun checkUpdate() {
        if (!checkUpdateBtn.isEnabled) return
        checkUpdateBtn.isEnabled = false
        checkUpdateBtn.text = "正在检查更新…"
        lifecycleScope.launch {
            try {
                val result = updateManager.check(manual = true)
                if (isFinishing || isDestroyed) return@launch
                when (result) {
                    is UpdateCheckResult.Available -> updateDialog.showAvailable(result.info)
                    is UpdateCheckResult.UpToDate -> tvToast(result.note ?: "当前已是最新版本 v${result.currentVersionName}")
                    is UpdateCheckResult.Failed -> updateDialog.showFailed(result.message) { checkUpdate() }
                }
            } finally {
                if (!isDestroyed) {
                    checkUpdateBtn.text = "检查更新"
                    checkUpdateBtn.isEnabled = true
                }
            }
        }
    }

    private fun bindLine() {
        val url = services.prefs.resolveEffectiveBaseUrl().ifBlank { getString(R.string.tv_line_unknown) }
        lineView.text = "当前线路：$url"
    }

    private fun loadAccount() {
        accountJob?.cancel()
        if (!services.hasSession()) {
            accountView.text = "账号：未登录"
            return
        }
        accountJob = lifecycleScope.launch {
            runCatching { services.api.me() }
                .onSuccess { me ->
                    val name = me.displayName.ifBlank { me.username }.ifBlank { "已登录" }
                    accountView.text = "账号：$name"
                }
                .onFailure {
                    if (it is kotlinx.coroutines.CancellationException) throw it
                    accountView.text = "账号：已登录"
                }
        }
    }

    private fun setKernel(kernel: PlayerKernel) {
        if (BuildConfig.IS_LEGACY_TV && kernel == PlayerKernel.MPV) return
        services.prefs.defaultPlayerKernel = kernel
        bindKernel()
        tvToast("默认内核已设为 ${kernel.label}")
    }

    private fun bindKernel() {
        val current = services.prefs.defaultPlayerKernel
        exoBtn.isSelected = current == PlayerKernel.EXO
        mpvBtn.isSelected = current == PlayerKernel.MPV
        exoBtn.text = if (current == PlayerKernel.EXO) "✓ EXO" else "EXO"
        mpvBtn.text = if (current == PlayerKernel.MPV) "✓ MPV" else "MPV"
    }

    private fun toggleHdmi() {
        val next = !services.prefs.hdmiPassthrough
        services.prefs.hdmiPassthrough = next
        bindHdmi()
    }

    private fun bindHdmi() {
        val on = services.prefs.hdmiPassthrough
        hdmiBtn.isSelected = on
        hdmiBtn.text = getString(R.string.tv_hdmi) + "：" +
            getString(if (on) R.string.tv_hdmi_on else R.string.tv_hdmi_off)
    }

    private fun cycleThreads() {
        val cycle = intArrayOf(0, 4, 6, 8, 12)
        val idx = cycle.indexOf(services.prefs.proxyThreads)
        services.prefs.proxyThreads = cycle[(idx + 1) % cycle.size]
        bindThreads()
    }

    private fun bindThreads() {
        val saved = services.prefs.proxyThreads
        val eff = services.prefs.effectiveProxyThreads(this)
        threadsBtn.text = if (saved <= 0) {
            "并发拉流：自动（${eff} 线程）"
        } else {
            "并发拉流：${saved} 线程"
        }
    }

    private fun reconnect() {
        if (reconnecting) return
        reconnecting = true
        syncBtn.text = "正在连接…"
        lifecycleScope.launch {
            try {
                when (val result = services.resolver.resolveOnStartup()) {
                    is com.mooncast.app.api.EndpointResolveResult.Success -> {
                        bindLine()
                        tvToast("已连接 ${result.baseUrl}")
                    }
                    is com.mooncast.app.api.EndpointResolveResult.NeedsFallback -> tvToast(result.reason)
                }
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Exception) {
                tvToast(e.message ?: "连接失败，请重试")
            } finally {
                reconnecting = false
                syncBtn.setText(R.string.tv_sync_key)
            }
        }
    }

    private fun logout() {
        services.prefs.clearSession()
        tvToast("已退出登录")
        // 交给 TvMainActivity.onResume 打开配对页，避免叠两层
        finish()
    }

    companion object {
        private const val EXTRA_FOCUS_RAIL = "focus_rail"

        fun start(context: Context, focusRail: Boolean = false) {
            context.startActivity(Intent(context, TvSettingsActivity::class.java)
                .putExtra(EXTRA_FOCUS_RAIL, focusRail))
        }
    }
}
