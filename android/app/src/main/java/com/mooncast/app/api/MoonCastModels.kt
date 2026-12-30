package com.mooncast.app.api

import java.io.Serializable

data class UserMe(
    val authenticated: Boolean,
    val id: Long = 0,
    val username: String = "",
    val displayName: String = "",
    val role: String = "guest",
    val token: String = ""
)

/**
 * TV 扫码登录开局结果。
 *
 * 字段 [token] 实际存放后端返回的 `code`（不是 JWT）。
 * Go 接口：`POST /api/v1/auth/tv-qr/start` → `data.{code, expires_in}`。
 */
data class TvQrStartResult(
    val token: String,
    val qrUrl: String,
    val qrImage: String = "",
    val expiresIn: Int = 300
)

data class TvQrPollResult(
    val status: String, // waiting | confirmed | expired
    val token: String = "",
    val username: String = "",
    val displayName: String = "",
    val message: String = ""
)

data class DoubanTab(
    val id: String,
    val name: String
)

data class DoubanItem(
    val id: String,
    val title: String,
    val posterUrl: String,
    val rating: Double,
    val remarks: String,
    val year: String,
    val subtitle: String,
    val mediaType: String
)

data class DiscoveryCastMember(val name: String, val avatarPath: String = "")

data class DiscoveryDetail(
    val title: String,
    val year: String,
    val overview: String,
    val posterPath: String,
    val genres: String,
    val rating: Double,
    val director: String,
    val cast: String,
    val source: String = "",
    val fieldSources: Map<String, String> = emptyMap(),
    val hasMoreSources: Boolean = false,
    val castMembers: List<DiscoveryCastMember> = emptyList(),
    val backdropPath: String = ""
)

data class DoubanCategoryPage(
    val items: List<DoubanItem>,
    val page: Int,
    val hasMore: Boolean
)

data class DoubanHome(
    val tabs: List<DoubanTab>,
    val activeTab: String,
    val items: List<DoubanItem>
)

data class MediaEpisode(
    val id: Long,
    val mediaItemId: Long,
    val seasonNum: Int,
    val episodeNum: Int,
    val title: String,
    val quarkFid: String,
    val fileName: String,
    val fileSize: Long
) : Serializable

data class MediaItem(
    val id: Long,
    val tmdbId: Long,
    val mediaType: String,
    val title: String,
    val originalTitle: String,
    val year: String,
    val overview: String,
    val posterPath: String,
    val backdropPath: String,
    val rating: Double,
    val genres: String,
    val episodeCount: Int,
    val episodes: List<MediaEpisode>
) : Serializable

data class WatchHistoryItem(
    val id: Long,
    val mediaKey: String,
    val title: String,
    val posterPath: String,
    val quarkFid: String,
    val shareUrl: String,
    val sharePwd: String,
    val tmdbId: Long,
    val episodeName: String,
    val positionSec: Double,
    val durationSec: Double,
    val updatedAt: Long,
    val shareFid: String = "",
    val displayTitle: String = ""
)

data class SearchItem(
    val url: String,
    val password: String,
    val title: String,
    val source: String,
    val datetime: String,
    val tags: List<String>,
    val score: Double,
    val verified: Boolean,
    val episodeLabel: String = "",
    val displayTitle: String = "",
    val displayDetail: String = "",
    val panType: String = "",
    val shareSize: Long = 0L,
    val seasonSpan: Int = 0
) {
    val displayTags: List<String>
        get() = tags.filterNot { EPISODE_DISPLAY_TAG.matches(it.trim()) } +
            (if (episodeLabel.isNotBlank()) listOf(episodeLabel) else emptyList())

    companion object {
        private val EPISODE_DISPLAY_TAG = Regex("""^(?:(?:全|更(?:至)?|实|共|第)\s*\d{1,4}[集话期話]|\d{1,4}[-~～]\d{1,4}[集话期話]|\d+个文件)$""")
    }
}

data class OriginalStream(
    val url: String,
    val stream302Url: String,
    val webPlayable: Boolean,
    val directUrl: String = "",
    val directHeaders: Map<String, String> = emptyMap(),
    val directNoCookie: Boolean = true
) : Serializable

data class TranscodeStream(
    val resolution: String,
    val label: String,
    val format: String,
    val width: Int,
    val height: Int,
    val size: Long,
    val bitrate: Double,
    val url: String,
    val stream302Url: String,
    val m3u8Url: String
) : Serializable

data class PlayInfo(
    val fileId: String,
    val fileName: String,
    val fileSize: Long,
    val container: String,
    val recommendedMode: String,
    val recommendedResolution: String,
    val original: OriginalStream?,
    val transcodes: List<TranscodeStream>
) : Serializable

data class CloudSubtitle(
    val fid: String,
    val fileName: String,
    val url: String
) : Serializable

data class DanmakuComment(
    val time: Double,
    val mode: Int,
    val color: Int,
    val text: String
)

data class DanmakuLoadResult(
    val enabled: Boolean,
    val configured: Boolean,
    val matched: Boolean,
    val animeTitle: String,
    val episodeTitle: String,
    val episodeId: Long,
    val count: Int,
    val comments: List<DanmakuComment>,
    val message: String
)

data class OnlineSubtitleCandidate(
    val url: String,
    val name: String,
    val ext: String,
    val language: String,
    val releaseTag: String,
    val provider: String,
    val score: Double,
    val versionMatch: Boolean
)

data class AdoptedSubtitle(
    val id: Long,
    val subtitleName: String,
    val ext: String,
    val language: String,
    val offsetSec: Double,
    val content: String
)

data class PlayerEpisodeArg(
    val fid: String,
    val title: String,
    val fileName: String = "",
    val episodeName: String = "",
    val episodeId: Long = 0L,
    val shareFid: String = ""
) : Serializable

data class ShareFileItem(
    val fid: String,
    val fileName: String,
    val relPath: String,
    val size: Long,
    val isVideo: Boolean,
    val isSubtitle: Boolean
)

data class PlayerLaunchArgs(
    val fid: String,
    val title: String,
    val mode: String = "library", // library | preview
    val mediaKey: String = "",
    val mediaItemId: Long = 0L,
    val sessionId: String = "",
    val episodeId: Long = 0L,
    val posterPath: String = "",
    val resumeSec: Double = 0.0,
    val currentIndex: Int = 0,
    val episodes: List<PlayerEpisodeArg> = emptyList(),
    val subtitles: List<CloudSubtitle> = emptyList(),
    val shareUrl: String = "",
    val sharePwd: String = "",
    val preferredSubtitleFid: String = "",
    val preferredSubtitleName: String = "",
    val shareDirectoryReady: Boolean = false,
    val cachedOnly: Boolean = false
) : Serializable

data class SubtitleBinding(
    val mediaKey: String = "",
    val videoFid: String = "",
    val subtitleFid: String = "",
    val subtitleName: String = "",
    val source: String = ""
)

data class PreparePreviewResult(
    val sessionId: String,
    val primaryFid: String,
    val fileName: String,
    val mediaType: String,
    val play: PlayInfo,
    val subtitles: List<CloudSubtitle>
)

data class SavedPreviewFile(
    val fid: String,
    val fileName: String,
    val relPath: String = "",
    val size: Long = 0L,
    val isVideo: Boolean = true,
    val isSubtitle: Boolean = false
)

data class PreviewSessionInfo(
    val id: String,
    val primaryFid: String = "",
    val fileName: String = "",
    val mediaType: String = "",
    val shareUrl: String = "",
    val sharePwd: String = "",
    val files: List<SavedPreviewFile> = emptyList(),
    val shareFidMap: Map<String, SavedPreviewFile> = emptyMap()
)

data class ResumeHistoryResponse(
    val mode: String,
    val history: WatchHistoryItem? = null,
    val play: PlayInfo? = null,
    val session: PreviewSessionInfo? = null,
    val subtitles: List<CloudSubtitle> = emptyList(),
    val libraryItemId: Long = 0L,
    val shareDirectoryReady: Boolean = false,
    val shareFiles: List<ShareFileItem> = emptyList(),
    val shareFidMap: Map<String, SavedPreviewFile> = emptyMap(),
    val cachedOnly: Boolean = false
)
