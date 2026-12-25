package com.mooncast.app.update

/**
 * Match the server updater's GitHub acceleration nodes.
 * Never send arbitrary custom update endpoints through a public proxy.
 */
internal object UpdateSources {
    private val mirrors = listOf("https://ghfast.top/", "https://gh-proxy.com/")
    private val githubPrefixes = listOf(
        "https://github.com/", "https://raw.githubusercontent.com/"
    )

    fun candidates(url: String): List<String> {
        val input = url.trim()
        if (input.isEmpty()) return emptyList()
        val direct = mirrors.firstOrNull { input.startsWith(it) }?.let { input.removePrefix(it) } ?: input
        if (githubPrefixes.none { direct.startsWith(it) }) return listOf(input)
        return (mirrors.map { it + direct } + direct).distinct()
    }

    fun manifestCandidates(url: String, now: Long = System.currentTimeMillis()): List<String> =
        candidates(url).map { candidate ->
            if (candidate.contains("/releases/latest/download/version.json") &&
                (candidate.startsWith("https://github.com/") || mirrors.any { candidate.startsWith(it + "https://github.com/") })) {
                candidate + (if (candidate.contains("?")) "&" else "?") + "t=" + now
            } else candidate
        }
}
