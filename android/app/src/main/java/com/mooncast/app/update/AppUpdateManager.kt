package com.mooncast.app.update

import android.app.Activity
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.provider.Settings
import android.util.Base64
import com.mooncast.app.BuildConfig
import com.mooncast.app.api.EndpointResolver
import com.mooncast.app.data.PrefsStore
import com.mooncast.app.debug.DiagnosticLog
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.withContext
import okhttp3.OkHttpClient
import okhttp3.Request
import org.json.JSONObject
import java.io.File
import java.security.MessageDigest
import java.util.concurrent.TimeUnit
import kotlin.coroutines.coroutineContext

class AppUpdateManager(
    private val context: Context,
    private val prefs: PrefsStore,
    private val client: OkHttpClient = OkHttpClient.Builder()
        .connectTimeout(10, TimeUnit.SECONDS)
        .readTimeout(10, TimeUnit.SECONDS)
        .followRedirects(true)
        .build()
) {
    private val flavorKey: String = when {
        BuildConfig.IS_LEGACY_TV -> "tv_legacy"
        BuildConfig.IS_TV -> "tv"
        else -> "mobile"
    }

    suspend fun check(manual: Boolean): UpdateCheckResult = withContext(Dispatchers.IO) {
        val currentCode = BuildConfig.VERSION_CODE
        val currentName = BuildConfig.VERSION_NAME
        if (!manual) {
            if (!prefs.autoUpdateEnabled) return@withContext UpdateCheckResult.UpToDate(currentName, currentCode)
            val elapsed = System.currentTimeMillis() - prefs.lastUpdateCheckMs
            if (elapsed in 0 until CHECK_INTERVAL_MS) {
                return@withContext UpdateCheckResult.UpToDate(currentName, currentCode)
            }
        }
        prefs.lastUpdateCheckMs = System.currentTimeMillis()

        val url = BuildConfig.DEFAULT_UPDATE_URL.trim()
        DiagnosticLog.i("ota", "check start manual=$manual flavor=$flavorKey current=$currentName($currentCode) url=$url")
        if (url.isBlank()) {
            DiagnosticLog.w("ota", "skip: DEFAULT_UPDATE_URL is blank")
            return@withContext UpdateCheckResult.UpToDate(currentName, currentCode)
        }
        when (val fetched = fetchManifestBody(url)) {
            is ManifestFetch.NotFound -> {
                DiagnosticLog.i("ota", "manifest 404 not published yet")
                val note = if (manual) "暂未发布在线更新清单" else null
                return@withContext UpdateCheckResult.UpToDate(currentName, currentCode, note)
            }
            is ManifestFetch.Network -> {
                DiagnosticLog.w("ota", "manifest network error: ${fetched.message}")
                if (!manual) return@withContext UpdateCheckResult.UpToDate(currentName, currentCode)
                return@withContext UpdateCheckResult.Failed(fetched.message)
            }
            is ManifestFetch.BadJson -> {
                DiagnosticLog.w("ota", "manifest bad json: ${fetched.message}")
                if (!manual) return@withContext UpdateCheckResult.UpToDate(currentName, currentCode)
                return@withContext UpdateCheckResult.Failed(fetched.message)
            }
            is ManifestFetch.Ok -> {
                val manifest = githubReleaseToManifest(fetched.body) ?: fetched.body
                val info = parseFlavorNode(manifest, flavorKey)
                if (info == null) {
                    DiagnosticLog.w("ota", "missing flavor node '$flavorKey' in manifest")
                    if (!manual) return@withContext UpdateCheckResult.UpToDate(currentName, currentCode)
                    return@withContext UpdateCheckResult.Failed("更新清单缺少 $flavorKey 节点")
                }
                DiagnosticLog.i(
                    "ota",
                    "manifest parsed remote=${info.versionName}(${info.versionCode}) current=$currentCode apkUrlPresent=${info.apkUrl.isNotBlank()} force=${info.force}"
                )
                if (info.versionCode <= currentCode) {
                    DiagnosticLog.i("ota", "up to date: remote(${info.versionCode}) <= current($currentCode)")
                    return@withContext UpdateCheckResult.UpToDate(currentName, currentCode)
                }
                if (!manual && !info.force && info.versionCode == prefs.ignoredUpdateVersionCode) {
                    DiagnosticLog.i("ota", "ignored versionCode=${info.versionCode}")
                    return@withContext UpdateCheckResult.UpToDate(currentName, currentCode)
                }
                if (info.apkUrl.isBlank()) {
                    DiagnosticLog.w("ota", "remote version ${info.versionName}(${info.versionCode}) has empty apk_url")
                    val note = if (manual) "暂未发布可下载的安装包" else null
                    return@withContext UpdateCheckResult.UpToDate(currentName, currentCode, note)
                }
                DiagnosticLog.i("ota", "update available: ${info.versionName}(${info.versionCode})")
                return@withContext UpdateCheckResult.Available(info)
            }
        }
    }

    internal sealed class ManifestFetch {
        data class Ok(val body: String) : ManifestFetch()
        data object NotFound : ManifestFetch()
        data class Network(val message: String) : ManifestFetch()
        data class BadJson(val message: String) : ManifestFetch()
    }

    internal fun fetchManifestBody(url: String): ManifestFetch {
        val bodies = linkedSetOf<String>()
        fun pullOnce(u: String): Result<String> {
            val req = Request.Builder()
                .url(u)
                .header("User-Agent", "MoonCastAndroid/${BuildConfig.VERSION_NAME}")
                .header("Cache-Control", "no-cache")
                .get()
                .build()
            return runCatching {
                client.newCall(req).execute().use { resp ->
                    when (resp.code) {
                        404 -> throw NotFoundException()
                        in 200..299 -> resp.body?.string().orEmpty()
                        else -> throw IllegalStateException("HTTP ${resp.code}")
                    }
                }
            }
        }
        var rawResult: Result<String> = Result.failure(IllegalStateException("无法拉取更新清单"))
        fun accept(result: Result<String>) {
            result.onSuccess { raw ->
                val valid = runCatching {
                    val parsed = JSONObject(githubReleaseToManifest(raw) ?: raw)
                    parsed.optJSONObject(flavorKey) != null
                }.getOrDefault(false)
                if (valid) bodies.add(raw)
                else DiagnosticLog.w("ota", "manifest response not usable")
            }.onFailure {
                DiagnosticLog.w("ota", "manifest source fail: ${it.javaClass.simpleName}: ${it.message}")
            }
        }
        for (candidate in UpdateSources.manifestCandidates(url)) {
            rawResult = pullOnce(candidate)
            accept(rawResult)
            if (bodies.isNotEmpty()) break
        }
        if (bodies.isEmpty() && url.contains("github.com/Yccci/mooncast/releases/latest/download/version.json")) {
            // Last resort: GitHub official API (same fallback as Docker updater).
            rawResult = pullOnce("https://api.github.com/repos/Yccci/mooncast/releases/latest")
            accept(rawResult)
        }
        val apiUrl = EndpointResolver.giteeContentsApiUrl(url)
        if (bodies.isEmpty() && apiUrl != null) {
            pullOnce(apiUrl).onSuccess { raw ->
                runCatching {
                    val content = JSONObject(raw).optString("content").orEmpty()
                    val decoded = String(Base64.decode(content.replace("\n", ""), Base64.DEFAULT), Charsets.UTF_8)
                    if (decoded.trimStart().startsWith("{")) {
                        DiagnosticLog.i("ota", "gitee api fallback ok len=${decoded.length}")
                        bodies.add(decoded)
                    }
                }.onFailure {
                    DiagnosticLog.w("ota", "gitee api decode fail: ${it.message}")
                }
            }.onFailure {
                DiagnosticLog.w("ota", "gitee api fail: ${it.javaClass.simpleName}: ${it.message}")
            }
        }
        if (bodies.isEmpty()) {
            val err = rawResult.exceptionOrNull()
            return when (err) {
                is NotFoundException -> ManifestFetch.NotFound
                is java.net.SocketTimeoutException, is java.io.InterruptedIOException ->
                    ManifestFetch.Network("网络连接超时，请检查网络后重试")
                else -> ManifestFetch.Network(err?.message ?: "无法拉取更新清单")
            }
        }
        val body = bodies.first()
        return runCatching {
            val manifest = githubReleaseToManifest(body) ?: body
            JSONObject(manifest)
            ManifestFetch.Ok(manifest)
        }.getOrElse {
            DiagnosticLog.e("ota", "bad manifest: ${body.take(120)}")
            ManifestFetch.BadJson("更新清单格式异常")
        }
    }

    private class NotFoundException : Exception()

    internal fun githubReleaseToManifest(json: String): String? {
        val root = try {
            JSONObject(json.trim())
        } catch (_: org.json.JSONException) {
            return null
        }
        if (!root.has("tag_name") || !root.has("assets")) return null
        val versionName = root.optString("tag_name", "").trim().removePrefix("v")
        if (versionName.isEmpty()) return null
        val parts = versionName.substringBefore('-').substringBefore('+').split('.')
        val versionCode = (parts.getOrNull(0)?.toIntOrNull() ?: 0) * 100_000 +
            (parts.getOrNull(1)?.toIntOrNull() ?: 0) * 1_000 +
            (parts.getOrNull(2)?.toIntOrNull() ?: 0)
        val assets = root.optJSONArray("assets") ?: return null
        fun pickApk(prefix: String): JSONObject? {
            var debug: JSONObject? = null
            var release: JSONObject? = null
            for (i in 0 until assets.length()) {
                val asset = assets.optJSONObject(i) ?: continue
                val name = asset.optString("name")
                if (!name.startsWith(prefix) || !name.endsWith(".apk")) continue
                if (name.contains("-debug")) debug = asset else release = asset
            }
            return release ?: debug
        }
        val changelog = root.optString("body", "")
        fun node(asset: JSONObject?): JSONObject {
            val n = JSONObject()
            n.put("version_code", versionCode)
            n.put("version_name", versionName)
            n.put("changelog", changelog)
            n.put("force", false)
            n.put("apk_url", asset?.optString("browser_download_url", "") ?: "")
            n.put("size_bytes", asset?.optLong("size", 0L) ?: 0L)
            n.put("sha256", "")
            return n
        }
        return JSONObject()
            .put("mobile", node(pickApk("mooncast-mobile-")))
            .put("tv", node(pickApk("mooncast-tv-v")))
            .put("tv_legacy", node(pickApk("mooncast-legacy-tv-v")))
            .toString()
    }

    internal fun parseFlavorNode(json: String, flavor: String): AppUpdateInfo? {
        val root = JSONObject(json.trim())
        val node = root.optJSONObject(flavor) ?: return null
        val apkUrl = node.optString("apk_url", "").trim()
        val fallbacks = node.optJSONArray("fallback_urls")?.let { arr ->
            buildList {
                for (i in 0 until arr.length()) {
                    val u = arr.optString(i).trim()
                    if (u.isNotEmpty()) add(u)
                }
            }
        }.orEmpty()
        return AppUpdateInfo(
            versionCode = node.optInt("version_code", 0),
            buildNumber = node.optInt("build_number", 0),
            versionName = node.optString("version_name", ""),
            force = node.optBoolean("force", false),
            changelog = node.optString("changelog", ""),
            apkUrl = apkUrl,
            fallbackUrls = fallbacks,
            sha256 = node.optString("sha256", "").lowercase(),
            sizeBytes = node.optLong("size_bytes", 0L)
        )
    }

    suspend fun downloadApk(
        info: AppUpdateInfo,
        onProgress: (DownloadProgress) -> Unit
    ): File = withContext(Dispatchers.IO) {
        val dir = File(context.cacheDir, "updates").apply { mkdirs() }
        pruneOldDownloads(dir, info.versionCode)
        val finalApk = File(dir, "mooncast-${info.versionCode}.apk")
        val partFile = File(dir, "mooncast-${info.versionCode}.apk.part")
        val urls = (listOf(info.apkUrl) + info.fallbackUrls).flatMap(UpdateSources::candidates).distinct()
        var lastError: Throwable? = null
        for (url in urls) {
            coroutineContext.ensureActive()
            runCatching {
                DiagnosticLog.i("ota", "download source=${runCatching { java.net.URI(url).host }.getOrNull()}")
                downloadOne(url, partFile, info.sizeBytes, onProgress)
                if (info.sizeBytes > 0 && partFile.length() != info.sizeBytes) {
                    throw IllegalStateException("安装包大小校验失败")
                }
                if (!verifySha256(partFile, info.sha256)) {
                    throw IllegalStateException("安装包完整性校验失败")
                }
            }.onSuccess {
                if (finalApk.exists()) finalApk.delete()
                if (!partFile.renameTo(finalApk)) {
                    partFile.copyTo(finalApk, overwrite = true)
                    partFile.delete()
                }
                return@withContext finalApk
            }.onFailure { t ->
                partFile.delete()
                if (t is kotlinx.coroutines.CancellationException) throw t
                lastError = t
            }
        }
        throw lastError ?: IllegalStateException("下载失败")
    }

    private suspend fun downloadOne(
        url: String,
        partFile: File,
        knownTotal: Long,
        onProgress: (DownloadProgress) -> Unit
    ) {
        val req = Request.Builder().url(url).get().build()
        client.newCall(req).execute().use { resp ->
            if (!resp.isSuccessful) throw IllegalStateException("HTTP ${resp.code}")
            val body = resp.body ?: throw IllegalStateException("空响应体")
            val total = when {
                knownTotal > 0 -> knownTotal
                body.contentLength() >= 0 -> body.contentLength()
                else -> 0L
            }
            var downloaded = 0L
            var lastReport = 0L
            var lastBytes = 0L
            body.byteStream().use { input ->
                partFile.outputStream().use { output ->
                    val buf = ByteArray(64 * 1024)
                    while (true) {
                        coroutineContext.ensureActive()
                        val n = input.read(buf)
                        if (n < 0) break
                        output.write(buf, 0, n)
                        downloaded += n
                        val now = System.currentTimeMillis()
                        if (now - lastReport >= 200) {
                            val dt = (now - lastReport).coerceAtLeast(1)
                            val speed = ((downloaded - lastBytes) * 1000L) / dt
                            onProgress(DownloadProgress(downloaded, total, speed))
                            lastReport = now
                            lastBytes = downloaded
                        }
                    }
                }
            }
            onProgress(DownloadProgress(downloaded, total.coerceAtLeast(downloaded), 0L))
        }
    }

    private fun pruneOldDownloads(dir: File, keepVersionCode: Int) {
        dir.listFiles()?.forEach { f ->
            val name = f.name
            if (name.endsWith(".apk") || name.endsWith(".part")) {
                if (!name.contains("mooncast-$keepVersionCode")) {
                    f.delete()
                }
            }
        }
    }

    internal fun verifySha256(file: File, expected: String): Boolean {
        if (expected.isBlank()) return true
        val digest = MessageDigest.getInstance("SHA-256")
        file.inputStream().use { input ->
            val buf = ByteArray(64 * 1024)
            while (true) {
                val n = input.read(buf)
                if (n < 0) break
                digest.update(buf, 0, n)
            }
        }
        val hex = digest.digest().joinToString("") { "%02x".format(it) }
        return hex.equals(expected.trim().lowercase(), ignoreCase = true)
    }

    fun canInstallPackages(): Boolean =
        Build.VERSION.SDK_INT < Build.VERSION_CODES.O ||
            context.packageManager.canRequestPackageInstalls()

    fun createUnknownSourcesIntent(): Intent =
        Intent(
            Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES,
            Uri.parse("package:${context.packageName}")
        )

    fun installApk(activity: Activity, apkFile: File) {
        val uri = androidx.core.content.FileProvider.getUriForFile(
            activity,
            "${activity.packageName}.fileprovider",
            apkFile
        )
        val intent = Intent(Intent.ACTION_VIEW).apply {
            setDataAndType(uri, "application/vnd.android.package-archive")
            addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_ACTIVITY_NEW_TASK)
        }
        activity.startActivity(intent)
    }

    companion object {
        private const val CHECK_INTERVAL_MS = 24L * 60 * 60 * 1000
    }
}