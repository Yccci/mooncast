package com.mooncast.app.update

import com.mooncast.app.BuildConfig
import com.mooncast.app.data.PrefsStore
import org.json.JSONException
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import java.io.File

@RunWith(RobolectricTestRunner::class)
class AppUpdateManagerTest {

    private val ctx = RuntimeEnvironment.getApplication()
    private val prefs = PrefsStore(ctx)
    private val manager = AppUpdateManager(ctx, prefs)

    @Test
    fun tv_manifest_carries_build_number_and_version_code() {
        val json = """{"tv":{"version_name":"2.0.3","version_code":1000003,"build_number":3,"apk_url":"https://example.com/tv.apk"},"tv_legacy":{"version_name":"2.0.3","version_code":1000003,"build_number":3,"apk_url":"https://example.com/legacy.apk"}}"""
        val standard = requireNotNull(manager.parseFlavorNode(json, "tv"))
        val legacy = requireNotNull(manager.parseFlavorNode(json, "tv_legacy"))
        assertEquals(3, standard.buildNumber)
        assertEquals(1000003, standard.versionCode)
        assertEquals(3, legacy.buildNumber)
        assertEquals("https://example.com/legacy.apk", legacy.apkUrl)
    }

    @Test
    fun auto_update_preference_persists() {
        val previous = prefs.autoUpdateEnabled
        try {
            prefs.autoUpdateEnabled = false
            assertFalse(PrefsStore(ctx).autoUpdateEnabled)
            prefs.autoUpdateEnabled = true
            assertTrue(PrefsStore(ctx).autoUpdateEnabled)
        } finally {
            prefs.autoUpdateEnabled = previous
        }
    }

    @Test
    fun parse_mobile_node() {
        val json = """
            {
              "mobile": {
                "version_code": 20205,
                "version_name": "2.2.5",
                "apk_url": "https://example.com/a.apk",
                "sha256": "abc"
              }
            }
        """.trimIndent()
        val info = manager.parseFlavorNode(json, "mobile")
        requireNotNull(info)
        assertEquals(20205, info.versionCode)
        assertEquals("2.2.5", info.versionName)
    }

    @Test
    fun parse_tv_empty_apk_preserves_empty_url() {
        val json = """{"tv":{"version_code":1,"apk_url":""}}"""
        val info = manager.parseFlavorNode(json, "tv")
        requireNotNull(info)
        assertEquals(1, info.versionCode)
        assertEquals("", info.apkUrl)
    }

    @Test
    fun invalid_manifest_json_parse_returns_null() {
        assertThrows(JSONException::class.java) {
            manager.parseFlavorNode("{ broken", "mobile")
        }
        assertEquals(null, manager.parseFlavorNode("""{"tv":{}}""", "mobile"))
    }

    @Test
    fun default_update_url_is_fork_github_not_upstream_gitee() {
        val url = BuildConfig.DEFAULT_UPDATE_URL
        assertTrue(url.contains("Yccci/mooncast"))
        assertFalse(url.contains("yueguang145"))
        assertFalse(url.contains("mooncast-endpoints"))
        assertFalse(url.contains("gitee.com"))
    }

    @Test
    fun github_release_json_maps_to_mobile_and_tv_apk() {
        val json = """
            {
              "tag_name": "v1.1.1",
              "body": "notes",
              "assets": [
                {
                  "name": "mooncast-mobile-v1.1.1-debug.apk",
                  "browser_download_url": "https://github.com/Yccci/mooncast/releases/download/v1.1.1/mooncast-mobile-v1.1.1-debug.apk",
                  "size": 11
                },
                {
                  "name": "mooncast-tv-v1.1.1-debug.apk",
                  "browser_download_url": "https://github.com/Yccci/mooncast/releases/download/v1.1.1/mooncast-tv-v1.1.1-debug.apk",
                  "size": 22
                }
              ]
            }
        """.trimIndent()
        val manifest = manager.githubReleaseToManifest(json)
        requireNotNull(manifest)
        val mobile = manager.parseFlavorNode(manifest, "mobile")
        requireNotNull(mobile)
        assertEquals(101001, mobile.versionCode)
        assertEquals("1.1.1", mobile.versionName)
        assertTrue(mobile.apkUrl.contains("Yccci/mooncast"))
        assertFalse(mobile.apkUrl.contains("yueguang145"))
        val tv = manager.parseFlavorNode(manifest, "tv")
        requireNotNull(tv)
        assertEquals("1.1.1", tv.versionName)
        assertTrue(tv.apkUrl.contains("mooncast-tv-v1.1.1-debug.apk"))
    }

    @Test
    fun legacy_tv_updates_are_isolated_from_standard_tv() {
        val json = """
            {"tag_name":"v2.0.3","assets":[
              {"name":"mooncast-tv-v2.0.3.apk","browser_download_url":"https://example.com/standard.apk"},
              {"name":"mooncast-legacy-tv-v2.0.3.apk","browser_download_url":"https://example.com/legacy.apk"}
            ]}
        """.trimIndent()
        val manifest = requireNotNull(manager.githubReleaseToManifest(json))
        assertEquals("https://example.com/standard.apk", manager.parseFlavorNode(manifest, "tv")?.apkUrl)
        assertEquals("https://example.com/legacy.apk", manager.parseFlavorNode(manifest, "tv_legacy")?.apkUrl)
        val onlyStandard = requireNotNull(manager.githubReleaseToManifest(
            """{"tag_name":"v2.0.4","assets":[{"name":"mooncast-tv-v2.0.4.apk","browser_download_url":"https://example.com/standard.apk"}]}"""
        ))
        assertEquals("", manager.parseFlavorNode(onlyStandard, "tv_legacy")?.apkUrl)
    }

    @Test
    fun flavor_manifest_is_not_treated_as_github_release() {
        val json = """{"mobile":{"version_code":1,"apk_url":"https://example.com/a.apk"}}"""
        assertNull(manager.githubReleaseToManifest(json))
        assertNull(manager.githubReleaseToManifest("{ broken"))
    }

    @Test
    fun sha256_verify() {
        val file = File.createTempFile("mooncast-test", ".apk")
        file.writeText("mooncast")
        val digest = java.security.MessageDigest.getInstance("SHA-256")
            .digest("mooncast".toByteArray())
            .joinToString("") { "%02x".format(it) }
        assertTrue(manager.verifySha256(file, digest))
        assertFalse(manager.verifySha256(file, "deadbeef"))
        file.delete()
    }

    @Test
    fun github_update_prefers_docker_acceleration_nodes() {
        val url = "https://github.com/Yccci/mooncast/releases/download/v2.0.3/tv.apk"
        val expected = listOf("https://ghfast.top/$url", "https://gh-proxy.com/$url", url)
        assertEquals(expected, UpdateSources.candidates(url))
        assertEquals(expected, UpdateSources.candidates("https://gh-proxy.com/$url"))
        assertEquals(listOf("https://example.com/update.apk"), UpdateSources.candidates("https://example.com/update.apk"))
        assertEquals(listOf("https://github.com.evil.example/a"), UpdateSources.candidates("https://github.com.evil.example/a"))
    }

    @Test
    fun github_manifest_cache_buster_applies_to_each_source() {
        val url = "https://github.com/Yccci/mooncast/releases/latest/download/version.json"
        assertEquals(
            listOf("https://ghfast.top/$url?t=42", "https://gh-proxy.com/$url?t=42", "$url?t=42"),
            UpdateSources.manifestCandidates(url, 42)
        )
    }
}