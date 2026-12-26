package com.mooncast.app.player

/**
 * Native sidecar picker matching web/src/utils/subtitle.ts pickBestSubtitle.
 *
 * Order: preferred fid, preferred name, filename stem, episode tag,
 * prefix similarity, then quality score. Multi-episode files with no match
 * return null so playback stays closed.
 */
object SubtitlePicker {

    data class Candidate(
        val id: String,
        val label: String,
        val fid: String = "",
        val shareFid: String = ""
    )

    data class Options(
        val preferredFid: String? = null,
        val preferredName: String? = null,
        val isSingleMovie: Boolean? = null
    )

    private val STOP_WORDS = setOf(
        "4k", "2160p", "1080p", "720p", "uhd", "hdr", "hdr10", "dv", "remux",
        "bluray", "blu", "ray", "bdrip", "webrip", "web", "dl", "proper", "repack",
        "x265", "x264", "h265", "h264", "hevc", "avc", "aac", "ac3", "dts", "truehd",
        "atmos", "10bit", "8bit", "mkv", "mp4", "ts", "m2ts"
    )

    private val SXE_RE = Regex("""s(\d{1,2})[\s._-]*e(\d{1,4})""", RegexOption.IGNORE_CASE)
    private val EP_RE = Regex(
        """(?:^|[\s._\-\[\](【])(?:ep?|第)\s*0*(\d{1,4})\s*(?:集|话|回)?(?:$|[\s._\-\[\])】])""",
        RegexOption.IGNORE_CASE
    )
    private val STEM_RE = Regex("""\.[^.]+$""")
    private val TOKEN_SPLIT_RE = Regex("""[._\s\-【】\[\]()&+]+""")

    fun fileStem(name: String): String =
        STEM_RE.replace(name, "").trim().lowercase()

    fun extractEpisodeTag(name: String): Pair<Int?, Int>? {
        val sxe = SXE_RE.find(name)
        if (sxe != null) {
            return sxe.groupValues[1].toInt() to sxe.groupValues[2].toInt()
        }
        val epMatch = EP_RE.find(name) ?: return null
        return null to epMatch.groupValues[1].toInt()
    }

    fun subtitleQualityScore(label: String): Int {
        val name = label
        val low = name.lowercase()
        var score = 0

        val isBilingual =
            Regex("简英|中英|双语|特效").containsMatchIn(name) ||
                Regex("""(?:^|[^a-z])(?:chs|sc|zh)[&._\-\s]*(?:eng|en)(?:[^a-z]|$)""", RegexOption.IGNORE_CASE)
                    .containsMatchIn(low) ||
                Regex("""(?:^|[^a-z])(?:eng|en)[&._\-\s]*(?:chs|sc|zh)(?:[^a-z]|$)""", RegexOption.IGNORE_CASE)
                    .containsMatchIn(low)
        val isSimplified =
            Regex("简|中字|国语").containsMatchIn(name) ||
                Regex("""(?:^|[^a-z])(?:chs|sc|zh(?:-?(?:cn|hans))?)(?:[^a-z]|$)""", RegexOption.IGNORE_CASE)
                    .containsMatchIn(low)
        val isTraditional =
            Regex("繁").containsMatchIn(name) ||
                Regex("""(?:^|[^a-z])(?:cht|tc|zh(?:-?(?:tw|hk|hant))?)(?:[^a-z]|$)""", RegexOption.IGNORE_CASE)
                    .containsMatchIn(low)

        score += when {
            isBilingual -> 40
            isSimplified -> 30
            isTraditional -> 20
            else -> 0
        }

        score += when {
            Regex("""\.(ass|ssa)$""", RegexOption.IGNORE_CASE).containsMatchIn(low) -> 8
            Regex("""\.srt$""", RegexOption.IGNORE_CASE).containsMatchIn(low) -> 5
            Regex("""\.vtt$""", RegexOption.IGNORE_CASE).containsMatchIn(low) -> 2
            else -> 0
        }
        return score
    }

    fun pickBestSubtitle(
        subs: List<Candidate>,
        videoFileName: String,
        opts: Options = Options()
    ): Candidate? {
        if (subs.isEmpty()) return null

        val preferredFid = opts.preferredFid?.trim().orEmpty()
        if (preferredFid.isNotEmpty()) {
            val hitByFid = subs.find { s ->
                s.id == preferredFid ||
                    s.fid == preferredFid ||
                    s.shareFid == preferredFid ||
                    s.id == "cloud:$preferredFid" ||
                    s.id == "share-sub:$preferredFid"
            }
            if (hitByFid != null) return hitByFid
        }
        val preferredName = opts.preferredName?.trim().orEmpty()
        if (preferredName.isNotEmpty()) {
            val hitByName = subs.find { it.label == preferredName }
            if (hitByName != null) return hitByName
        }

        val vStem = fileStem(videoFileName)
        if (vStem.isNotEmpty()) {
            val stemMatches = subs.filter { s ->
                val sStem = fileStem(s.label)
                sStem.isNotEmpty() && (sStem.contains(vStem) || vStem.contains(sStem))
            }
            if (stemMatches.isNotEmpty()) return pickHighestQuality(stemMatches)
        }

        val vEp = extractEpisodeTag(videoFileName)
        if (vEp != null) {
            val epMatches = subs.filter { s ->
                val sEp = extractEpisodeTag(s.label) ?: return@filter false
                if (sEp.second != vEp.second) return@filter false
                if (vEp.first != null && sEp.first != null) vEp.first == sEp.first else true
            }
            if (epMatches.isNotEmpty()) return pickHighestQuality(epMatches)
        }

        if (videoFileName.isNotEmpty()) {
            var bestSim = 0
            val simMatches = mutableListOf<Candidate>()
            for (s in subs) {
                val sim = prefixSimilarity(videoFileName, s.label)
                if (sim > bestSim) {
                    bestSim = sim
                    simMatches.clear()
                    simMatches += s
                } else if (sim > 0 && sim == bestSim) {
                    simMatches += s
                }
            }
            if (simMatches.isNotEmpty()) return pickHighestQuality(simMatches)
        }

        val isSingleMovie = opts.isSingleMovie
        if (isSingleMovie == true || subs.size == 1 || (isSingleMovie != false && vEp == null)) {
            return pickHighestQuality(subs)
        }
        return null
    }

    fun matchesTrack(trackName: String, candidate: Candidate): Boolean {
        val track = trackName.trim()
        if (track.isEmpty()) return false
        if (track.equals(candidate.label, ignoreCase = true)) return true
        val trackStem = fileStem(track)
        val subStem = fileStem(candidate.label)
        return trackStem.isNotEmpty() && subStem.isNotEmpty() &&
            (trackStem == subStem || trackStem.contains(subStem) || subStem.contains(trackStem))
    }

    private fun pickHighestQuality(candidates: List<Candidate>): Candidate =
        candidates.maxByOrNull { subtitleQualityScore(it.label) } ?: candidates[0]

    private fun coreTokens(name: String): List<String> {
        val rawTokens = fileStem(name)
            .split(TOKEN_SPLIT_RE)
            .map { it.trim() }
            .filter { it.isNotEmpty() }
        val out = mutableListOf<String>()
        for (t in rawTokens) {
            if (STOP_WORDS.contains(t)) break
            out += t
        }
        return if (out.isNotEmpty()) out else rawTokens
    }

    private fun prefixSimilarity(videoName: String, subName: String): Int {
        val vt = coreTokens(videoName)
        val st = coreTokens(subName)
        if (vt.isEmpty() || st.isEmpty()) return 0

        var commonPrefix = 0
        val maxPrefix = minOf(vt.size, st.size)
        while (commonPrefix < maxPrefix && vt[commonPrefix] == st[commonPrefix]) {
            commonPrefix++
        }
        if (commonPrefix >= 2) return commonPrefix * 10
        if (commonPrefix == 1 && vt.size == 1) return 10

        val vHead = vt.take(6)
        val sHead = st.take(6).toSet()
        val overlap = vHead.count { sHead.contains(it) }
        if (overlap >= 2 && overlap.toDouble() / minOf(vHead.size, 6) >= 0.5) {
            return overlap * 6
        }
        return 0
    }
}
