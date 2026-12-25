package douban

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// The recommendation API accepts the same media tags and selected categories
// as Douban's discovery UI. Public collection IDs remain a separate mode.
// Only allow known values: the category route must never accept an arbitrary
// upstream URL, query fragment, or local cache path.
var movieGenres = strings.Fields("剧情 喜剧 爱情 动作 科幻 动画 悬疑 犯罪 惊悚 冒险 奇幻 恐怖 战争 武侠 灾难 传记 历史 家庭 音乐 运动 歌舞 西部")
var tvGenres = strings.Fields("剧情 爱情 喜剧 悬疑 武侠 古装 家庭 犯罪 科幻 恐怖 历史 战争 动作 冒险 传记 奇幻 惊悚 灾难")
var showGenres = strings.Fields("真人秀 脱口秀 音乐 选秀 访谈 美食 旅行 喜剧")
var regions = strings.Fields("华语 中国大陆 中国香港 中国台湾 欧美 美国 英国 法国 德国 意大利 西班牙 日本 韩国 印度 泰国 俄罗斯 加拿大 澳大利亚 爱尔兰 瑞典 巴西 丹麦")
var platforms = strings.Fields("腾讯视频 爱奇艺 优酷 芒果TV 湖南卫视 Netflix")

func filterAllowed(value string, choices []string) bool {
	if value == "" { return true }
	for _, choice := range choices {
		if value == choice { return true }
	}
	return false
}

func recommendationQuery(id string, start int) (string, url.Values, error) {
	// filter|mode|genre|region|year|sort|platform
	parts := strings.Split(id, "|")
	if len(parts) != 7 || parts[0] != "filter" {
		return "", nil, fmt.Errorf("invalid douban filter")
	}
	mode, genre, region, year, sort, platform := parts[1], parts[2], parts[3], parts[4], parts[5], parts[6]
	media := "tv"
	genres := tvGenres
	form, fixedGenre := "", ""
	switch mode {
	case "movie":
		media, genres = "movie", movieGenres
	case "tv":
		form = "电视剧"
	case "anime_tv":
		form, fixedGenre, genres = "电视剧", "动画", nil
	case "anime_movie":
		media, fixedGenre, genres = "movie", "动画", nil
	case "show":
		form, genres = "综艺", showGenres
	case "doc_tv":
		form, fixedGenre, genres = "电视剧", "纪录片", nil
	case "doc_movie":
		media, fixedGenre, genres = "movie", "纪录片", nil
	default:
		return "", nil, fmt.Errorf("invalid douban filter media")
	}
	if !filterAllowed(genre, genres) || !filterAllowed(region, regions) ||
		!filterAllowed(platform, platforms) || (media == "movie" && platform != "") {
		return "", nil, fmt.Errorf("invalid douban filter tag")
	}
	if year != "" && !filterAllowed(year, []string{"2010年代","2000年代","90年代","80年代","70年代","60年代","更早"}) {
		n, err := strconv.Atoi(year)
		if err != nil || strconv.Itoa(n) != year || n < 2019 || n > time.Now().Year() {
			return "", nil, fmt.Errorf("invalid douban filter year")
		}
	}
	if sort == "" { sort = "recommend" }
	// Keep MoonCast's public filter IDs stable. Frodo /recommend uses a
	// different sort vocabulary from the older /j/search_subjects API.
	upstreamSort, ok := map[string]string{
		"recommend": "U", // recent popularity
		"time":      "R", // release/premiere date
		"rank":      "S", // rating
	}[sort]
	if !ok {
		return "", nil, fmt.Errorf("invalid douban filter sort")
	}
	selected := map[string]string{"类型": genre}
	tags := make([]string, 0, 5)
	if fixedGenre != "" {
		selected["类型"] = fixedGenre
		tags = append(tags, fixedGenre)
	} else if genre != "" {
		tags = append(tags, genre)
	}
	if form != "" {
		selected["形式"] = form
		if mode == "tv" || mode == "show" { tags = append(tags, form) }
	}
	if region != "" {
		selected["地区"] = region
		tags = append(tags, region)
	}
	if year != "" { tags = append(tags, year) }
	if platform != "" { tags = append(tags, platform) }
	categoryJSON, _ := json.Marshal(selected)
	query := url.Values{
		"apikey": {frodoAPIKey},
		"start": {strconv.Itoa(start)},
		"count": {strconv.Itoa(pageSize)},
		"refresh": {"0"},
		"selected_categories": {string(categoryJSON)},
		"tags": {strings.Join(tags, ",")},
		"sort": {upstreamSort},
		"uncollect": {"false"},
		"score_range": {"0,10"},
	}
	return "/" + media + "/recommend", query, nil
}
