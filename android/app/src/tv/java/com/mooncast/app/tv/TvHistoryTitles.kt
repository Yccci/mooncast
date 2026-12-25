package com.mooncast.app.tv

import com.mooncast.app.api.WatchHistoryItem

/** Preserve library titles; remove obvious share release/quality suffixes for older clients. */
internal object TvHistoryTitles {
    private val suffix = Regex("""(?i)[\s._\-【\[（(]*(?:全\s*\d+\s*集|更(?:新至)?\s*\d+\s*集|第\s*\d+\s*集|S\d{1,2}E\d{1,3}|(?:2160|1080|720|4320)p|[48]K|HDR(?:10\+?)?|WEB[- ]?DL|HEVC|H[.]?26[45]|杜比(?:视界|全景声)?|高码率|蓝光|内封中字|国语中字|双语字幕).*$""")
    private val yearSuffix = Regex("""[\s._-]+(?:19|20)\d{2}$""")
    private val bracketYear = Regex("""\s*[(（](?:19|20)\d{2}[)）]\s*$""")
    private val videoExt = Regex("""(?i)\.(mkv|mp4|avi|ts|mov|m2ts)$""")

    fun clean(raw: String, known: String = ""): String {
        val source = raw.trim()
        val hint = known.trim()
        if (hint.length >= 2 && (source.equals(hint, true) ||
                source.startsWith(hint + " ", true) || source.startsWith(hint + "【", true) ||
                source.startsWith(hint + "（", true) || source.startsWith(hint + "(", true))) return hint
        val stripped = source.replace(videoExt, "").replace(suffix, "").trim(' ', '.', '_', '-', '【', '】', '[', ']', '（', '）', '(', ')')
        return stripped.replace(bracketYear, "").replace(yearSuffix, "").trim().ifBlank { source }
    }

    fun display(item: WatchHistoryItem): String {
        if (item.mediaKey.startsWith("lib:") || item.mediaKey.startsWith("library:")) return item.title
        return item.displayTitle.ifBlank { clean(item.title) }
    }
}
