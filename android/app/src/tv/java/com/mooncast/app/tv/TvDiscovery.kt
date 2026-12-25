package com.mooncast.app.tv

/** Same stable filter IDs as the Web client; Frodo translation stays on the server. */
internal data class TvDiscoveryFilter(
    val mode: String,
    val genre: String = "",
    val region: String = "",
    val year: String = "",
    val sort: String = "recommend",
    val platform: String = ""
) {
    fun queryId(): String = listOf("filter", mode, genre, region, year, sort, platform).joinToString("|")
    val movie: Boolean get() = mode == "movie" || mode == "anime_movie" || mode == "doc_movie"
}

internal object TvDiscovery {
    val groups = linkedMapOf("tv" to "剧集", "movie" to "电影", "animation" to "动漫", "show" to "综艺", "documentary" to "纪录片")
    val boards = mapOf(
        "tv" to listOf("tv_hot", "tv_real_time_hotest", "tv_chinese_best_weekly", "tv_global_best_weekly", "tv_coming_soon", "tv_domestic", "tv_american", "tv_japanese", "tv_korean"),
        "movie" to listOf("movie_hot", "movie_real_time_hotest", "movie_weekly_best", "movie_top250", "movie_showing", "movie_coming_soon_domestic", "movie_coming_soon_international"),
        "animation" to listOf("tv_animation"),
        "show" to listOf("show_hot", "show_domestic", "show_foreign", "show_chinese_best_weekly"),
        "documentary" to listOf("tv_documentary")
    )
    val sorts = linkedMapOf("recommend" to "近期热度", "time" to "最新上映", "rank" to "高分优先")
    val regions = "华语 中国大陆 中国香港 中国台湾 欧美 美国 英国 法国 德国 意大利 西班牙 日本 韩国 印度 泰国 俄罗斯 加拿大 澳大利亚 爱尔兰 瑞典 巴西 丹麦".split(" ")
    val platforms = "腾讯视频 爱奇艺 优酷 芒果TV 湖南卫视 Netflix".split(" ")
    val years: List<String> get() = (java.util.Calendar.getInstance().get(java.util.Calendar.YEAR) downTo 2019).map { it.toString() } + listOf("2010年代", "2000年代", "90年代", "80年代", "70年代", "60年代", "更早")
    fun default(group: String) = TvDiscoveryFilter(when (group) {
        "animation" -> "anime_tv"
        "documentary" -> "doc_tv"
        else -> group
    })
    fun genres(mode: String): List<String> = when (mode) {
        "movie" -> "剧情 喜剧 爱情 动作 科幻 动画 悬疑 犯罪 惊悚 冒险 奇幻 恐怖 战争 武侠 灾难 传记 历史 家庭 音乐 运动 歌舞 西部".split(" ")
        "tv" -> "剧情 爱情 喜剧 悬疑 武侠 古装 家庭 犯罪 科幻 恐怖 历史 战争 动作 冒险 传记 奇幻 惊悚 灾难".split(" ")
        "show" -> "真人秀 脱口秀 音乐 选秀 访谈 美食 旅行 喜剧".split(" ")
        else -> emptyList()
    }
}
