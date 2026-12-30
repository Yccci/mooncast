package com.mooncast.app.data

import android.content.Context
import android.content.SharedPreferences
import androidx.security.crypto.EncryptedSharedPreferences
import androidx.security.crypto.MasterKey
import com.mooncast.app.BuildConfig
import com.mooncast.player.AspectMode
import com.mooncast.player.ColorToneMode
import com.mooncast.player.DecodeMode
import com.mooncast.player.PlayerKernel
import com.mooncast.player.engine.DolbyVisionPolicy

/**
 * 月映客户端本地偏好。
 *
 * JWT / Cookie 走 EncryptedSharedPreferences；
 * 播放器内核与 [com.mooncast.player.PlayerKernel] 对齐，存 EXO / MPV。
 * 手机版与电视版已经分开打包，不再提供「切换客户端形态」。
 */
class PrefsStore(context: Context) {
    private val appContext = context.applicationContext

    private val plainPrefs: SharedPreferences =
        appContext.getSharedPreferences("mooncast_prefs", Context.MODE_PRIVATE)

    private val securePrefs: SharedPreferences = createSecurePrefs(appContext, plainPrefs)

    private fun createSecurePrefs(ctx: Context, fallback: SharedPreferences): SharedPreferences {
        return try {
            val masterKey = MasterKey.Builder(ctx)
                .setKeyScheme(MasterKey.KeyScheme.AES256_GCM)
                .build()
            EncryptedSharedPreferences.create(
                ctx,
                "mooncast_secure_prefs",
                masterKey,
                EncryptedSharedPreferences.PrefKeyEncryptionScheme.AES256_SIV,
                EncryptedSharedPreferences.PrefValueEncryptionScheme.AES256_GCM
            )
        } catch (_: Throwable) {
            fallback
        }
    }

    var subscriptionUrl: String
        get() = plainPrefs.getString(KEY_SUBSCRIPTION_URL, "") ?: ""
        set(value) = plainPrefs.edit().putString(KEY_SUBSCRIPTION_URL, value.trim()).apply()

    var subscriptionUserTouched: Boolean
        get() = plainPrefs.getBoolean(KEY_SUB_USER_TOUCHED, false)
        set(value) = plainPrefs.edit().putBoolean(KEY_SUB_USER_TOUCHED, value).apply()

    var manualServerUrl: String
        get() {
            if (!plainPrefs.contains(KEY_MANUAL_SERVER_URL)) {
                return normalizeBaseUrl(BuildConfig.DEFAULT_MANUAL_SERVER_URL)
            }
            return plainPrefs.getString(KEY_MANUAL_SERVER_URL, "") ?: ""
        }
        set(value) = plainPrefs.edit().putString(KEY_MANUAL_SERVER_URL, normalizeBaseUrl(value)).apply()

    fun hasStoredManualServerUrl(): Boolean = plainPrefs.contains(KEY_MANUAL_SERVER_URL)

    var lastActiveServerUrl: String
        get() = plainPrefs.getString(KEY_LAST_ACTIVE_SERVER_URL, "") ?: ""
        set(value) = plainPrefs.edit().putString(KEY_LAST_ACTIVE_SERVER_URL, normalizeBaseUrl(value)).apply()

    /** 上次成功解密的线路清单，Gitee 拉不到订阅时走缓存。 */
    var cachedEndpointsJson: String
        get() = plainPrefs.getString(KEY_CACHED_ENDPOINTS, "") ?: ""
        set(value) = plainPrefs.edit().putString(KEY_CACHED_ENDPOINTS, value).apply()

    var autoUpdateEnabled: Boolean
        get() = plainPrefs.getBoolean(KEY_AUTO_UPDATE_ENABLED, true)
        set(value) = plainPrefs.edit().putBoolean(KEY_AUTO_UPDATE_ENABLED, value).apply()

    var ignoredUpdateVersionCode: Int
        get() = plainPrefs.getInt(KEY_IGNORED_UPDATE_CODE, 0)
        set(value) = plainPrefs.edit().putInt(KEY_IGNORED_UPDATE_CODE, value).apply()

    var lastUpdateCheckMs: Long
        get() = plainPrefs.getLong(KEY_LAST_UPDATE_CHECK_MS, 0L)
        set(value) = plainPrefs.edit().putLong(KEY_LAST_UPDATE_CHECK_MS, value).apply()

    var authToken: String
        get() = securePrefs.getString(KEY_AUTH_TOKEN, "") ?: ""
        set(value) = securePrefs.edit().putString(KEY_AUTH_TOKEN, value.trim()).apply()

    var cookieHeader: String
        get() = securePrefs.getString(KEY_COOKIE_HEADER, "") ?: ""
        set(value) = securePrefs.edit().putString(KEY_COOKIE_HEADER, value.trim()).apply()

    /**
     * 默认播放内核。兼容 v1 存过的 media3 / libmpv。
     */
    var defaultPlayerKernel: PlayerKernel
        get() = if (BuildConfig.IS_LEGACY_TV) PlayerKernel.EXO else parseKernel(plainPrefs.getString(KEY_PLAYER_KERNEL, PlayerKernel.EXO.name))
        set(value) = plainPrefs.edit().putString(KEY_PLAYER_KERNEL, (if (BuildConfig.IS_LEGACY_TV) PlayerKernel.EXO else value).name).apply()

    var decodeMode: DecodeMode
        get() {
            // 一次性迁移：清理旧版本自动降级误写死为 SOFTWARE 的异常状态，恢复默认硬解优先
            if (!plainPrefs.getBoolean(KEY_DECODE_AUTO_MIGRATED, false)) {
                plainPrefs.edit()
                    .putBoolean(KEY_DECODE_AUTO_MIGRATED, true)
                    .putString(KEY_DECODE_MODE, DecodeMode.HARDWARE.name)
                    .apply()
                return DecodeMode.HARDWARE
            }
            return DecodeMode.entries.firstOrNull {
                it.name.equals(plainPrefs.getString(KEY_DECODE_MODE, null), ignoreCase = true)
            } ?: DecodeMode.HARDWARE
        }
        set(value) = plainPrefs.edit()
            .putBoolean(KEY_DECODE_AUTO_MIGRATED, true)
            .putString(KEY_DECODE_MODE, value.name)
            .apply()

    var colorToneMode: ColorToneMode
        get() = ColorToneMode.entries.firstOrNull {
            it.name.equals(plainPrefs.getString(KEY_COLOR_TONE_MODE, null), ignoreCase = true)
        } ?: ColorToneMode.BRIGHT
        set(value) = plainPrefs.edit().putString(KEY_COLOR_TONE_MODE, value.name).apply()

    var aspectMode: AspectMode
        get() = AspectMode.entries.firstOrNull {
            it.name.equals(plainPrefs.getString(KEY_ASPECT, null), ignoreCase = true)
        } ?: AspectMode.ORIGINAL
        set(value) = plainPrefs.edit().putString(KEY_ASPECT, value.name).apply()

    var playbackSpeed: Float
        get() = plainPrefs.getFloat(KEY_SPEED, 1.0f).coerceIn(0.25f, 3.0f)
        set(value) = plainPrefs.edit().putFloat(KEY_SPEED, value.coerceIn(0.25f, 3.0f)).apply()

    var skipIntroSec: Int
        get() = plainPrefs.getInt(KEY_SKIP_INTRO, 0).coerceAtLeast(0)
        set(value) = plainPrefs.edit().putInt(KEY_SKIP_INTRO, value.coerceAtLeast(0)).apply()

    var skipOutroSec: Int
        get() = plainPrefs.getInt(KEY_SKIP_OUTRO, 0).coerceAtLeast(0)
        set(value) = plainPrefs.edit().putInt(KEY_SKIP_OUTRO, value.coerceAtLeast(0)).apply()

    var subtitleOffsetMs: Long
        get() = plainPrefs.getLong(KEY_SUB_OFFSET, 0L)
        set(value) = plainPrefs.edit().putLong(KEY_SUB_OFFSET, value).apply()

    var tvAudioDelayMs: Int
        get() = plainPrefs.getInt("tv_audio_delay_ms", 0).coerceIn(-500, 500)
        set(value) = plainPrefs.edit().putInt("tv_audio_delay_ms", value.coerceIn(-500, 500)).apply()

    var tvMatchFrameRate: Boolean
        get() = plainPrefs.getBoolean("tv_match_frame_rate", false)
        set(value) = plainPrefs.edit().putBoolean("tv_match_frame_rate", value).apply()

    var hdmiPassthrough: Boolean
        get() = plainPrefs.getBoolean(KEY_HDMI_PASSTHROUGH, false)
        set(value) = plainPrefs.edit().putBoolean(KEY_HDMI_PASSTHROUGH, value).apply()

    var preferredAudioKeyword: String
        get() = plainPrefs.getString(KEY_AUDIO_KEYWORD, "") ?: ""
        set(value) = plainPrefs.edit().putString(KEY_AUDIO_KEYWORD, value.trim()).apply()

    var subtitleTextSizeSp: Float
        get() = plainPrefs.getFloat(KEY_SUB_SIZE_SP, 20f)
        set(value) = plainPrefs.edit().putFloat(KEY_SUB_SIZE_SP, value.coerceIn(12f, 42f)).apply()

    var dolbyVisionPolicy: DolbyVisionPolicy
        get() = if (BuildConfig.IS_LEGACY_TV) DolbyVisionPolicy.NATIVE_EXO else DolbyVisionPolicy.fromStored(plainPrefs.getString(KEY_DV_POLICY, null))
        set(value) = plainPrefs.edit().putString(KEY_DV_POLICY, (if (BuildConfig.IS_LEGACY_TV) DolbyVisionPolicy.NATIVE_EXO else value).name).apply()

    var defaultQuality: String
        get() = normalizeDefaultQuality(plainPrefs.getString(KEY_DEFAULT_QUALITY, null))
        set(value) = plainPrefs.edit().putString(KEY_DEFAULT_QUALITY, normalizeDefaultQuality(value)).apply()

    /** Local overlay toggle only. Danmaku API URL is configured on the MoonCast web admin. */
    var danmakuEnabled: Boolean
        get() = plainPrefs.getBoolean(KEY_DANMAKU_ENABLED, true)
        set(value) = plainPrefs.edit().putBoolean(KEY_DANMAKU_ENABLED, value).apply()

    var seekPreviewTier: String
        get() = if (plainPrefs.getString("seek_preview_tier", null) == "low") "low" else "high"
        set(value) = plainPrefs.edit().putString("seek_preview_tier", value).apply()

    var tvDanmakuFps: Int
        get() = if (plainPrefs.getInt("tv_danmaku_fps", 60) == 30) 30 else 60
        set(value) = plainPrefs.edit().putInt("tv_danmaku_fps", value).apply()

    var danmakuDensity: Int
        get() = plainPrefs.getInt(KEY_DANMAKU_DENSITY, 1).coerceIn(0, 4)
        set(value) = plainPrefs.edit().putInt(KEY_DANMAKU_DENSITY, value.coerceIn(0, 4)).apply()

    var danmakuFontScale: Float
        get() = clampedFloat(KEY_DANMAKU_FONT_SCALE, 1f, 0.6f, 2f)
        set(value) = plainPrefs.edit().putFloat(KEY_DANMAKU_FONT_SCALE, value.coerceIn(0.6f, 2f)).apply()

    var danmakuArea: Float
        get() = clampedFloat(KEY_DANMAKU_AREA, 0.5f, 0.25f, 1f)
        set(value) = plainPrefs.edit().putFloat(KEY_DANMAKU_AREA, value.coerceIn(0.25f, 1f)).apply()

    var danmakuSpeed: Float
        get() = clampedFloat(KEY_DANMAKU_SPEED, 1f, 0.5f, 2f)
        set(value) = plainPrefs.edit().putFloat(KEY_DANMAKU_SPEED, value.coerceIn(0.5f, 2f)).apply()

    var danmakuOpacity: Float
        get() = clampedFloat(KEY_DANMAKU_OPACITY, 0.9f, 0.2f, 1f)
        set(value) = plainPrefs.edit().putFloat(KEY_DANMAKU_OPACITY, value.coerceIn(0.2f, 1f)).apply()

    /** 0 表示自动（常规手机 8 线程，低内存或 TV 6 线程），否则为手动指定 4/6/8/12。 */
    var proxyThreads: Int
        get() = plainPrefs.getInt(KEY_PROXY_THREADS, 0).let {
            if (it == 0) 0 else it.coerceIn(4, 16)
        }
        set(value) = plainPrefs.edit().putInt(
            KEY_PROXY_THREADS,
            if (value <= 0) 0 else value.coerceIn(4, 16)
        ).apply()

    fun effectiveProxyThreads(context: Context): Int {
        val manual = proxyThreads
        if (manual > 0) return manual
        val am = context.getSystemService(Context.ACTIVITY_SERVICE) as? android.app.ActivityManager
        val info = android.app.ActivityManager.MemoryInfo()
        am?.getMemoryInfo(info)
        val lowRam = am?.isLowRamDevice == true || info.totalMem < 5_500_000_000L
        return if (lowRam || BuildConfig.IS_TV) 6 else 8
    }

    // Explicit global setting is independent of per-title manual choices.
    fun getAudioTrackMemory(mediaKey: String): String =
        if (mediaKey.isBlank()) "" else plainPrefs.getString("audio_track_memory_v2_$mediaKey", "").orEmpty()

    fun setAudioTrackMemory(mediaKey: String, value: String) {
        if (mediaKey.isNotBlank() && value.isNotBlank()) {
            plainPrefs.edit().putString("audio_track_memory_v2_$mediaKey", value).apply()
        }
    }

    fun subtitleMemoryKey(mediaKey: String, videoFid: String): String =
        "mooncast.sub.${mediaKey.trim()}.${videoFid.trim()}"

    fun getSubtitleMemory(mediaKey: String, videoFid: String): String {
        if (videoFid.isBlank()) return ""
        return plainPrefs.getString(subtitleMemoryKey(mediaKey, videoFid), "").orEmpty()
    }

    fun setSubtitleMemory(mediaKey: String, videoFid: String, value: String) {
        if (videoFid.isBlank() || value.isBlank()) return
        plainPrefs.edit().putString(subtitleMemoryKey(mediaKey, videoFid), value).apply()
    }

    fun getScopedAudioPreference(mediaKey: String): String =
        if (mediaKey.isBlank()) "" else plainPrefs.getString("$KEY_MEDIA_AUDIO_PREFIX$mediaKey", "").orEmpty()

    fun getMediaAudioPreference(mediaKey: String): String {
        if (mediaKey.isBlank()) return preferredAudioKeyword
        val scoped = plainPrefs.getString("$KEY_MEDIA_AUDIO_PREFIX$mediaKey", "") ?: ""
        return scoped.ifBlank { preferredAudioKeyword }
    }

    fun setMediaAudioPreference(mediaKey: String, keyword: String) {
        val clean = keyword.trim()
        if (clean.isEmpty()) return
        preferredAudioKeyword = clean
        if (mediaKey.isNotBlank()) {
            plainPrefs.edit().putString("$KEY_MEDIA_AUDIO_PREFIX$mediaKey", clean).apply()
        }
    }

    fun getSearchHistory(): List<String> {
        val raw = plainPrefs.getString(KEY_SEARCH_HISTORY, "") ?: ""
        if (raw.isBlank()) return emptyList()
        return raw.split("\n").map { it.trim() }.filter { it.isNotEmpty() }.distinct().take(12)
    }

    fun addSearchHistory(query: String) {
        val q = query.trim()
        if (q.isEmpty()) return
        val updated = (listOf(q) + getSearchHistory()).distinct().take(12)
        plainPrefs.edit().putString(KEY_SEARCH_HISTORY, updated.joinToString("\n")).apply()
    }

    fun clearSearchHistory() {
        plainPrefs.edit().remove(KEY_SEARCH_HISTORY).apply()
    }

    fun clearSession() {
        authToken = ""
        cookieHeader = ""
    }

    fun resolveEffectiveBaseUrl(): String {
        return lastActiveServerUrl.ifBlank { manualServerUrl }
    }

    /** 由 productFlavor 的 BuildConfig.IS_TV 决定，不再提供运行时切换。 */
    fun isTvMode(): Boolean = BuildConfig.IS_TV

    private fun clampedFloat(key: String, default: Float, min: Float, max: Float): Float {
        val v = plainPrefs.getFloat(key, default)
        return if (v.isFinite()) v.coerceIn(min, max) else default
    }

    companion object {
        private const val KEY_SUBSCRIPTION_URL = "subscription_url"
        private const val KEY_SUB_USER_TOUCHED = "subscription_user_touched"
        private const val KEY_MANUAL_SERVER_URL = "manual_server_url"
        private const val KEY_LAST_ACTIVE_SERVER_URL = "last_active_server_url"
        private const val KEY_CACHED_ENDPOINTS = "cached_endpoints_json"
        private const val KEY_AUTH_TOKEN = "auth_token"
        private const val KEY_COOKIE_HEADER = "cookie_header"
        private const val KEY_PLAYER_KERNEL = "default_player_kernel"
        private const val KEY_DECODE_MODE = "decode_mode"
        private const val KEY_ASPECT = "aspect_mode"
        private const val KEY_SPEED = "playback_speed"
        private const val KEY_SKIP_INTRO = "skip_intro_sec"
        private const val KEY_SKIP_OUTRO = "skip_outro_sec"
        private const val KEY_SUB_OFFSET = "subtitle_offset_ms"
        private const val KEY_HDMI_PASSTHROUGH = "hdmi_passthrough"
        private const val KEY_AUDIO_KEYWORD = "preferred_audio_keyword"
        private const val KEY_MEDIA_AUDIO_PREFIX = "media_audio_pref_"
        private const val KEY_SUB_SIZE_SP = "subtitle_text_size_sp"
        private const val KEY_SEARCH_HISTORY = "tv_search_history"
        private const val KEY_AUTO_UPDATE_ENABLED = "auto_update_enabled"
        private const val KEY_IGNORED_UPDATE_CODE = "ignored_update_version_code"
        private const val KEY_LAST_UPDATE_CHECK_MS = "last_update_check_ms"
        private const val KEY_DV_POLICY = "dolby_vision_policy"
        private const val KEY_COLOR_TONE_MODE = "color_tone_mode"
        private const val KEY_DECODE_AUTO_MIGRATED = "decode_mode_auto_migrated_v153"
        private const val KEY_PROXY_THREADS = "proxy_threads"
        private const val KEY_DEFAULT_QUALITY = "default_quality"
        private const val KEY_DANMAKU_ENABLED = "danmaku_overlay_enabled"
        private const val KEY_DANMAKU_DENSITY = "danmaku_density"
        private const val KEY_DANMAKU_FONT_SCALE = "danmaku_font_scale"
        private const val KEY_DANMAKU_AREA = "danmaku_area"
        private const val KEY_DANMAKU_SPEED = "danmaku_speed"
        private const val KEY_DANMAKU_OPACITY = "danmaku_opacity"

        fun normalizeDefaultQuality(raw: String?): String {
            return when (raw?.trim()?.lowercase()) {
                "4k" -> "4k"
                "1080p", "1080" -> "1080p"
                else -> "original"
            }
        }

        fun parseKernel(raw: String?): PlayerKernel {
            return when (raw?.trim()?.uppercase()) {
                "MPV", "LIBMPV" -> PlayerKernel.MPV
                else -> PlayerKernel.EXO
            }
        }

        fun normalizeBaseUrl(raw: String): String {
            var s = raw.trim()
            if (s.isEmpty()) return ""
            if (!s.startsWith("http://", ignoreCase = true) &&
                !s.startsWith("https://", ignoreCase = true)
            ) {
                s = "http://$s"
            }
            return s.trimEnd('/')
        }
    }
}
