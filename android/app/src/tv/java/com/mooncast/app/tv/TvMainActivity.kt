package com.mooncast.app.tv

import android.content.Intent
import android.os.Bundle
import android.view.KeyEvent
import android.view.View
import android.widget.TextView
import androidx.activity.OnBackPressedCallback
import androidx.activity.result.contract.ActivityResultContracts
import androidx.appcompat.app.AppCompatActivity
import androidx.fragment.app.Fragment
import androidx.lifecycle.lifecycleScope
import com.mooncast.app.R
import com.mooncast.app.api.EndpointResolveResult
import com.mooncast.app.ui.ServerFallbackDialog
import com.mooncast.app.update.AppUpdateManager
import com.mooncast.app.update.UpdateCheckResult
import com.mooncast.app.update.UpdateDialog
import kotlinx.coroutines.launch

/**
 * 电视主界面：顶部导航栏（发现 / 影库 / 历史 / 搜索 / 设置）+ 全屏内容区。
 *
 * 启动静默走 [com.mooncast.app.api.EndpointResolver]，全部线路失败才弹极简兜底框；
 * 未登录则进入双二维码配对页。首页、影库与历史用 Fragment 切换，搜片/设置开独立 Activity。
 */
class TvMainActivity : AppCompatActivity(), TvHost {

    override lateinit var services: TvServices
        private set

    private lateinit var connecting: View
    private lateinit var connectingText: TextView
    private lateinit var content: View
    private lateinit var fragmentHost: View
    private lateinit var railHome: View
    private lateinit var railLibrary: View
    private lateinit var railHistory: View
    private lateinit var railSearch: View
    private lateinit var railSettings: View

    /** 导航栏项，顺序与 TvRail.TAB_* 常量一致。 */
    private val railItems: List<View>
        get() = listOf(railHome, railLibrary, railHistory, railSearch, railSettings)

    private lateinit var home: TvHomeFragment
    private lateinit var library: TvLibraryFragment
    private lateinit var history: TvHistoryFragment

    private var tabsReady = false
    private var externalPageOpen = false
    private var changingContent = false
    private var activeTab = TvRail.TAB_HOME
    private var pendingInitialTab = -1
    /** 本次启动自动订阅是否失败，用于配对页是否展开局域网推送。 */
    private var autoSubscribeFailed = false
    private var pairingInFlight = false
    private var fallbackDialog: ServerFallbackDialog? = null

    private val updateManager by lazy { AppUpdateManager(this, services.prefs, services.api.httpClient) }
    private val updateDialog by lazy { UpdateDialog(this, services.prefs, updateManager, this) }

    private val pairingLauncher = registerForActivityResult(
        ActivityResultContracts.StartActivityForResult()
    ) { result ->
        pairingInFlight = false
        if (result.resultCode == RESULT_OK || services.hasSession()) {
            enterHome()
        } else {
            finish()
        }
    }

    override fun attachBaseContext(newBase: android.content.Context) {
        super.attachBaseContext(TvDisplayScale.wrap(newBase))
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_tv_main)
        services = TvServices.from(this)

        val root = findViewById<View>(R.id.tv_root)
        applyTvInsets(root)

        connecting = findViewById(R.id.tv_connecting)
        connectingText = findViewById(R.id.tv_connecting_text)
        content = findViewById(R.id.tv_content)
        fragmentHost = findViewById(R.id.tv_fragment_host)
        railHome = findViewById(R.id.rail_home)
        railLibrary = findViewById(R.id.rail_library)
        railHistory = findViewById(R.id.rail_history)
        railSearch = findViewById(R.id.rail_search)
        railSettings = findViewById(R.id.rail_settings)

        bindRail()

        onBackPressedDispatcher.addCallback(this, object : OnBackPressedCallback(true) {
            override fun handleOnBackPressed() {
                // Stay on the current page. Only Back from its navigation
                // button exits the main screen.
                if (tabsReady && !isInsideRail(currentFocus ?: fragmentHost)) {
                    if (activeTab == TvRail.TAB_HOME) home.leaveContent()
                    if (activeTab == TvRail.TAB_LIBRARY) library.leaveContent()
                    railItems[activeTab].requestFocus()
                } else if (tabsReady && !railItems[activeTab].hasFocus()) {
                    railItems[activeTab].requestFocus()
                } else {
                    finish()
                }
            }
        })

        val restoredHome = supportFragmentManager.findFragmentByTag(TAG_HOME) as? TvHomeFragment
        if (restoredHome != null) {
            home = restoredHome
            // 进程重建时 TAG_LIBRARY / TAG_HISTORY 理论上存在，但不要假设一定在，避免强转崩溃
            library = supportFragmentManager.findFragmentByTag(TAG_LIBRARY) as? TvLibraryFragment
                ?: TvLibraryFragment().also { newLib ->
                    supportFragmentManager.beginTransaction()
                        .add(R.id.tv_fragment_host, newLib, TAG_LIBRARY)
                        .hide(newLib)
                        .commitNowAllowingStateLoss()
                }
            history = supportFragmentManager.findFragmentByTag(TAG_HISTORY) as? TvHistoryFragment
                ?: TvHistoryFragment().also { newHistory ->
                    supportFragmentManager.beginTransaction()
                        .add(R.id.tv_fragment_host, newHistory, TAG_HISTORY)
                        .hide(newHistory)
                        .commitNowAllowingStateLoss()
                }
            val savedTab = savedInstanceState?.getInt(KEY_ACTIVE_TAB, TvRail.TAB_HOME) ?: TvRail.TAB_HOME
            activeTab = if (savedTab == TvRail.TAB_LIBRARY || savedTab == TvRail.TAB_HISTORY) {
                savedTab
            } else {
                TvRail.TAB_HOME
            }
            tabsReady = true
            connecting.visibility = View.GONE
            content.visibility = View.VISIBLE
            val targetFragment: Fragment = when (activeTab) {
                TvRail.TAB_LIBRARY -> library
                TvRail.TAB_HISTORY -> history
                else -> home
            }
            switchFragment(targetFragment)
            highlightRail(activeTab)
            return
        }
        val requestedTab = intent.getIntExtra(EXTRA_TAB, -1)
        if (requestedTab == TvRail.TAB_HOME || requestedTab == TvRail.TAB_LIBRARY || requestedTab == TvRail.TAB_HISTORY) {
            pendingInitialTab = requestedTab
        }
        home = TvHomeFragment()
        library = TvLibraryFragment()
        history = TvHistoryFragment()
        resolveAndEnter()
    }

    override fun onSaveInstanceState(outState: Bundle) {
        super.onSaveInstanceState(outState)
        outState.putInt(KEY_ACTIVE_TAB, activeTab)
    }

    override fun onDestroy() {
        fallbackDialog?.dismiss()
        fallbackDialog = null
        updateDialog.dismiss()
        super.onDestroy()
    }

    override fun onResume() {
        super.onResume()
        updateDialog.onResumeRetryInstall()
        if (!tabsReady) return
        highlightRail(activeTab)
        if (externalPageOpen) {
            externalPageOpen = false
            railItems[activeTab].requestFocus()
        }
        if (activeTab == TvRail.TAB_HISTORY) {
            history.reload(force = true)
        }
        if (!services.hasSession() && !pairingInFlight) {
            launchPairing(showLanManual = autoSubscribeFailed)
        }
    }

    private fun resolveAndEnter() {
        connecting.visibility = View.VISIBLE
        connectingText.setText(R.string.tv_connecting)
        lifecycleScope.launch {
            val result = runCatching { services.resolver.resolveOnStartup() }
                .getOrElse { EndpointResolveResult.NeedsFallback(it.message ?: "连接失败") }
            when (result) {
                is EndpointResolveResult.Success -> {
                    if (isFinishing || isDestroyed) return@launch
                    autoSubscribeFailed = false
                    afterConnected()
                }
                is EndpointResolveResult.NeedsFallback -> {
                    if (isFinishing || isDestroyed) return@launch
                    autoSubscribeFailed = true
                    connecting.visibility = View.GONE
                    val dialog = ServerFallbackDialog(
                        this@TvMainActivity,
                        services.prefs,
                        services.resolver,
                        result.reason
                    ) { _ -> afterConnected() }
                    dialog.setOnCancelListener {
                        // 用户不想手填地址：改走局域网扫码推送
                        launchPairing(showLanManual = true)
                    }
                    fallbackDialog = dialog
                    dialog.show()
                }
            }
        }
    }

    private fun afterConnected() {
        silentOtaCheck()
        if (services.hasSession()) {
            enterHome()
        } else {
            launchPairing(showLanManual = autoSubscribeFailed)
        }
    }

    private fun silentOtaCheck() {
        lifecycleScope.launch {
            if (isFinishing || isDestroyed) return@launch
            when (val r = updateManager.check(manual = false)) {
                is UpdateCheckResult.Available -> if (!isFinishing && !isDestroyed && services.prefs.autoUpdateEnabled) updateDialog.showAvailable(r.info)
                else -> Unit
            }
        }
    }

    private fun launchPairing(showLanManual: Boolean) {
        if (pairingInFlight) return
        pairingInFlight = true
        pairingLauncher.launch(
            TvPairingActivity.intent(this, showLanManual = showLanManual)
        )
    }

    private fun enterHome() {
        connecting.visibility = View.GONE
        content.visibility = View.VISIBLE
        if (tabsReady) {
            home.reload()
            library.reload(force = true)
            history.reload(force = true)
            return
        }
        supportFragmentManager.beginTransaction()
            .add(R.id.tv_fragment_host, home, TAG_HOME)
            .add(R.id.tv_fragment_host, library, TAG_LIBRARY)
            .add(R.id.tv_fragment_host, history, TAG_HISTORY)
            .hide(library)
            .hide(history)
            .commitNowAllowingStateLoss()
        tabsReady = true
        val initialTab = pendingInitialTab
        pendingInitialTab = -1
        when (initialTab) {
            TvRail.TAB_LIBRARY -> {
                showLibrary()
                railLibrary.requestFocus()
            }
            TvRail.TAB_HISTORY -> {
                showHistory()
                railHistory.requestFocus()
            }
            else -> {
                showHome()
                railHome.requestFocus()
            }
        }
    }

    private fun showHome() {
        if (!tabsReady) return
        activeTab = TvRail.TAB_HOME
        switchFragment(home)
        highlightRail(TvRail.TAB_HOME)
    }

    private fun showLibrary() {
        if (!tabsReady) return
        activeTab = TvRail.TAB_LIBRARY
        switchFragment(library)
        highlightRail(TvRail.TAB_LIBRARY)
        library.reload()
    }

    private fun showHistory() {
        if (!tabsReady) return
        activeTab = TvRail.TAB_HISTORY
        switchFragment(history)
        highlightRail(TvRail.TAB_HISTORY)
        history.reload(force = true)
    }

    private fun switchFragment(target: Fragment) {
        val tx = supportFragmentManager.beginTransaction()
        listOf(home, library, history).forEach { f ->
            if (f.isAdded) {
                if (f === target) tx.show(f) else tx.hide(f)
            }
        }
        changingContent = true
        try { tx.commitNowAllowingStateLoss() } finally { changingContent = false }
        // 页面切换淡入 180ms：直接硬切会像"闪一下"，加一层缓入更像 MarcoMovie
        target.view?.let { view ->
            view.animate().cancel()
            view.alpha = 0f
            view.animate()
                .alpha(1f)
                .setDuration(PAGE_FADE_MS)
                .setInterpolator(android.view.animation.PathInterpolator(0.22f, 1f, 0.36f, 1f))
                .start()
        }
    }

    /** 内容页 Tab 随焦点切换；搜索、设置仅确认进入；下键进入当前内容。 */
    private fun bindRail() {
        railItems.forEachIndexed { index, item ->
            item.setOnClickListener { activateRail(index) }
            item.setOnFocusChangeListener { v, hasFocus ->
                v.animate()
                    .scaleX(if (hasFocus) 1.04f else 1f)
                    .scaleY(if (hasFocus) 1.04f else 1f)
                    .setDuration(120L)
                    .start()
                if (hasFocus && isContentTab(index) && tabsReady && !externalPageOpen && !changingContent) {
                    // Defer Fragment transactions until focus dispatch finishes. If another
                    // tab gained focus meanwhile, ignore this obsolete selection.
                    v.post {
                        if (v.hasFocus() && !isFinishing && !isDestroyed) selectRail(index)
                    }
                }
            }
            item.setOnKeyListener { _, keyCode, event ->
                if (event.action != KeyEvent.ACTION_DOWN) return@setOnKeyListener false
                when (keyCode) {
                    KeyEvent.KEYCODE_DPAD_LEFT -> {
                        moveRail(index, -1)
                        true
                    }
                    KeyEvent.KEYCODE_DPAD_RIGHT -> {
                        moveRail(index, 1)
                        true
                    }
                    KeyEvent.KEYCODE_DPAD_DOWN -> {
                        if (event.repeatCount == 0 && tabsReady && !externalPageOpen && !changingContent) {
                            if (isContentTab(index)) selectRail(index)
                            enterContent()
                        }
                        true
                    }
                    KeyEvent.KEYCODE_DPAD_CENTER, KeyEvent.KEYCODE_ENTER -> {
                        if (event.repeatCount == 0) activateRail(index)
                        true
                    }
                    else -> false
                }
            }
        }
    }

    private fun moveRail(index: Int, direction: Int) {
        if (!tabsReady || externalPageOpen) return
        val target = TvRail.adjacentTab(index, direction)
        railItems[target].requestFocus()
    }
    private fun isContentTab(index: Int): Boolean =
        index == TvRail.TAB_HOME || index == TvRail.TAB_LIBRARY || index == TvRail.TAB_HISTORY

    // 内容页随焦点切换；确认键仍可进入内容区或打开搜索、设置。
    private fun activateRail(index: Int) {
        if (!tabsReady || externalPageOpen || changingContent) return
        selectRail(index)
        if (index == activeTab) enterContent()
    }

    private fun selectRail(index: Int) {
        if (!tabsReady || externalPageOpen || changingContent) return
        if (index == activeTab) return
        when (index) {
            TvRail.TAB_HOME -> showHome()
            TvRail.TAB_LIBRARY -> showLibrary()
            TvRail.TAB_HISTORY -> showHistory()
            TvRail.TAB_SEARCH -> openSearch("")
            TvRail.TAB_SETTINGS -> openSettings()
        }
    }

    private fun highlightRail(index: Int) {
        railItems.forEachIndexed { i, item -> item.isSelected = i == index }
    }

    /** 优先回到上次离开的内容位置。 */
    private fun enterContent() {
        if (activeTab == TvRail.TAB_HOME && tabsReady && home.enterContent()) return
        if (activeTab == TvRail.TAB_LIBRARY && tabsReady && library.enterContent()) return
        if (activeTab == TvRail.TAB_HISTORY && tabsReady && history.focusTop()) return
        if (!fragmentHost.requestFocus()) {
            fragmentHost.focusSearch(View.FOCUS_FORWARD)?.requestFocus()
        }
    }

    private fun isInsideRail(view: View): Boolean {
        var p: Any? = view
        while (p is View) {
            if (p.id == R.id.tv_rail) return true
            p = p.parent
        }
        return false
    }

    /**
     * 内容区最左列按左键时，系统找不到焦点会「吃掉」按键。
     * 这里兜底把焦点送回顶部导航栏当前页对应项，避免遥控器在左边卡住。
     */
    override fun dispatchKeyEvent(event: KeyEvent): Boolean {
        if (event.action == KeyEvent.ACTION_DOWN) {
            if (tabsReady && activeTab == TvRail.TAB_HISTORY && history.handleVerticalKey(event.keyCode)) return true
            if (event.keyCode == KeyEvent.KEYCODE_DPAD_LEFT) {
                val focused = currentFocus
                if (focused != null && content.visibility == View.VISIBLE && !isInsideRail(focused)) {
                    val next = focused.focusSearch(View.FOCUS_LEFT)
                    if (next == null || next === focused) {
                        val target = railItems.getOrNull(activeTab) ?: railHome
                        if (activeTab == TvRail.TAB_HOME) home.leaveContent()
                        if (activeTab == TvRail.TAB_LIBRARY) library.leaveContent()
                        target.requestFocus()
                        return true
                    }
                }
            }
        }
        return super.dispatchKeyEvent(event)
    }

    /** 从搜索页/设置页的导航栏跳回来时，直接落到目标 Tab。 */
    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        val tab = intent.getIntExtra(EXTRA_TAB, -1)
        // 只处理「回到内容页」的跳转，搜索/设置有自己的 Activity
        if (tab != TvRail.TAB_HOME && tab != TvRail.TAB_LIBRARY && tab != TvRail.TAB_HISTORY) return
        if (tabsReady) {
            externalPageOpen = false
            selectRail(tab)
            railItems.getOrNull(tab)?.requestFocus()
        } else {
            pendingInitialTab = tab
        }
    }

    override fun openSearch(keyword: String) {
        if (externalPageOpen) return
        externalPageOpen = true
        highlightRail(TvRail.TAB_SEARCH)
        TvSearchActivity.start(this, keyword)
    }

    override fun openDetail(mediaId: Long) {
        TvDetailActivity.start(this, mediaId)
    }

    override fun openSettings() {
        if (externalPageOpen) return
        externalPageOpen = true
        highlightRail(TvRail.TAB_SETTINGS)
        TvSettingsActivity.start(this)
    }

    override fun onKeyDown(keyCode: Int, event: KeyEvent?): Boolean {
        // 菜单键直接进设置，符合电视遥控器习惯
        if (keyCode == KeyEvent.KEYCODE_MENU) {
            openSettings()
            return true
        }
        return super.onKeyDown(keyCode, event)
    }

    companion object {
        private const val TAG_HOME = "tv_home"
        private const val TAG_LIBRARY = "tv_library"
        private const val TAG_HISTORY = "tv_history"
        private const val KEY_ACTIVE_TAB = "tv_active_tab"
        const val EXTRA_TAB = "tv_extra_tab"
        /** 页面切换淡入时长（MarcoMovie DURATION_TV_PAGE_FADE_MS） */
        const val PAGE_FADE_MS = 180L
    }
}
