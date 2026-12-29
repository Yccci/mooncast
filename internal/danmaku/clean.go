package danmaku

import (
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

const (
	minEpisodeBudget      = 6000
	maxEpisodeBudget      = 30000
	commentsPerSecond     = 4
	maxCommentTextRunes   = 80
)

var (
	commentWhitespace = strings.NewReplacer("\r", " ", "\n", " ", "\t", " ")
	reHTMLTag         = regexp.MustCompile(`<[^>]+>`)
	reYearInText      = regexp.MustCompile(`(?:^|[\s._\-\(\[（【])((?:19[3-9]\d)|(?:20[0-3]\d))(?:$|[\s._\-\)\]）】])`)
	reSeasonCN        = regexp.MustCompile(`第\s*([一二三四五六七八九十百\d]{1,3})\s*[季部]`)
	reSeasonEN        = regexp.MustCompile(`(?i)(?:^|[\s._\-])(?:S|Season[\s._\-]*)0?(\d{1,2})(?:$|[\s._\-E])`)
	reSeasonEp        = regexp.MustCompile(`(?i)S0?(\d{1,2})[\s._\-]*E0?(\d{1,4})`)
	reEpisodeOnly     = regexp.MustCompile(`(?i)(?:第\s*0?(\d{1,4})\s*[集话話期回]|(?:^|[\s._\-])(?:EP?|SP)0?(\d{1,4})(?:$|[\s._\-]))`)
	reVideoExt        = regexp.MustCompile(`(?i)\.(mkv|mp4|avi|ts|m2ts|mov|flv|rmvb|wmv|m4v|webm)$`)
	rePureNumericEp   = regexp.MustCompile(`^[\[\(（【\s]*0*(\d{1,4})[\]\)）】\s]*$`)
	reLeadingNumEp    = regexp.MustCompile(`^[\[\(（【\s]*0*(\d{1,4})(?:[\]\)）】\s._\-]+|$)`)
	reTrailingSepEp   = regexp.MustCompile(`(?:[\s._\-]+|[\[\(（【])0*(\d{1,4})[\]\)）】\s]*$`)
	reBracketEp       = regexp.MustCompile(`(?i)[\[\(（【]\s*0*(\d{1,4})(?:v\d)?\s*[\]\)）】]`)
	reTrailingNum     = regexp.MustCompile(`\s+([2-9])$`)
	reSpecialBrackets = regexp.MustCompile(`[\(\[（【][^)\]）】]{1,40}[\)\]）】]`)
	reNoiseTokens     = regexp.MustCompile(`(?i)\b(2160p|1080p|720p|4k|8k|hdr10\+?|hdr|dv|dolby|vision|web[-.]?dl|webrip|bluray|blu-ray|remux|hq|60fps|120fps|hevc|h\.?265|h\.?264|x265|x264|aac|ddp[\d.]*|atmos|dts|truehd|flac|mp4|mkv|avi|ts|國粵雙語|国粤双语|国语|粤语|中字|双字|简繁|特效字幕|内封|修复版|导演剪辑版|加长版|未删减版|完整版|高清|超清|蓝光|原盘|全集|完结|更新至\d+集?)\b`)
	reMultiSpace      = regexp.MustCompile(`\s+`)
)

// junkKeywords 用于第一重防错配硬门禁：一票否决片花、预告、解说、花絮等非正片。
var junkKeywords = []string{
	"片花", "预告", "先导片", "花絮", "幕后", "彩蛋", "解说", "解读", "剧情揭秘", "幕后揭秘", "速看",
	"剪辑", "精彩看点", "看点", "纯享", "reaction", "抢先看", "特辑",
	"mv", "ost", "主题曲", "片头曲", "片尾曲", "发布会", "首映礼",
	"采访", "专访", "宣发", "定档", "超前点映预告", "终极预告",
}

// ParsedQuery 保存清洗后的标准化检索要素。
type ParsedQuery struct {
	edition episodeEdition
	original string
	absolute int
	part int
	manualEpisode bool
	RawTitle    string
	CleanTitle  string
	SearchQuery string // 带季号/后缀的友好搜索词（如 "庆余年第二季" / "流浪地球2"）
	NormCore    string // 去掉标点/季号后的主标题核心（如 "庆余年"）
	MediaType   string // movie | tv | anime | ""
	Year        int
	Season      int
	Episode     int
	DurationSec float64
	IsSpecial   bool     // 用户本身在看花絮/预告
	softKind    bool     // 版本标签仅来自作品标题（如「XX 特别篇」），只作偏好而非硬过滤
	AltTitles   []string // 标题桥解析出的多语言别名（仅参与候选匹配，不进国内源搜索词）
}

// ParseMatchQuery 清洗并提取标准化片名、季号、集号、年份和类型。
func ParseMatchQuery(req MatchRequest) ParsedQuery {
	rawTitle := strings.TrimSpace(req.Title)
	rawFile := strings.TrimSpace(req.FileName)
	combined := rawTitle
	if combined == "" {
		combined = rawFile
	}
	pq := ParsedQuery{
		RawTitle:    combined,
		MediaType:   normalizeMediaType(req.MediaType),
		Year:        req.Year,
		Season:      req.Season,
		Episode:     req.Episode,
		DurationSec: req.DurationSec,
		AltTitles:   append([]string(nil), req.AltTitles...),
	}

	// 1. 提取年份（优先入参，其次标题，再次文件名）
	if pq.Year <= 0 {
		pq.Year = extractYear(rawTitle)
	}
	if pq.Year <= 0 && rawFile != "" {
		pq.Year = extractYear(rawFile)
	}

	// 2. 提取季号与集号：文件名显式包含 SxxEyy / 第N集 / EPxx / 纯数字文件名(如 20.mkv) 时优先于列表序号
	if rawFile != "" {
		if m := reSeasonEp.FindStringSubmatch(rawFile); len(m) >= 3 {
			if pq.Season <= 0 {
				if s, err := strconv.Atoi(m[1]); err == nil && s > 0 {
					pq.Season = s
				}
			}
			if e, err := strconv.Atoi(m[2]); err == nil && e > 0 {
				pq.Episode = e
			}
		} else if e := extractEpisodeFromFileName(rawFile, pq.MediaType); e > 0 {
			pq.Episode = e
		}
	}
	if pq.Season <= 0 {
		if s := extractSeasonNumber(rawTitle); s > 0 {
			pq.Season = s
		} else if s := extractSeasonNumber(rawFile); s > 0 {
			pq.Season = s
		}
	}
	if pq.Episode <= 0 {
		if e := extractEpisodeNumber(rawTitle); e > 0 {
			pq.Episode = e
		}
	}
	// 手动集数校准或跨集偏移覆盖
	if req.EpisodeOverride > 0 {
		pq.Episode = req.EpisodeOverride
	} else if req.BindEpisodeOffset != 0 && pq.Episode > 0 {
		if adj := pq.Episode + req.BindEpisodeOffset; adj > 0 {
			pq.Episode = adj
		} else {
			pq.Episode = 1
		}
	}

	// 3. 检测用户是否在播花絮/预告
	pq.IsSpecial = containsJunkKeyword(rawTitle) || containsJunkKeyword(rawFile)

	// 4. 清洗主片名
	clean := cleanMediaTitle(rawTitle)
	if clean == "" {
		clean = cleanMediaTitle(rawFile)
	}
	pq.CleanTitle = clean
	pq.NormCore = normalizeTitleCore(clean)

	// 5. 构造搜索词：如果是第2季及以上且干净片名里还没带季号，补充中文季号以提高搜准率
	pq.SearchQuery = clean
	if pq.Season >= 2 && extractSeasonNumber(clean) == 0 && !strings.HasSuffix(clean, strconv.Itoa(pq.Season)) {
		if pq.MediaType != "movie" {
			pq.SearchQuery = clean + " 第" + strconv.Itoa(pq.Season) + "季"
		}
	}

	// 6. 推断媒体类型（若入参未明确指定）
	if pq.MediaType == "" {
		if pq.Episode > 0 || pq.Season >= 2 {
			pq.MediaType = "tv"
		} else if req.DurationSec >= 4800 {
			pq.MediaType = "movie"
		}
	}
	addEpisodeHints(&pq, req)
	return pq
}

func normalizeMediaType(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "movie", "film", "电影":
		return "movie"
	case "tv", "series", "drama", "电视剧", "剧集", "网剧":
		return "tv"
	case "anime", "animation", "cartoon", "bangumi", "动漫", "动画", "番剧", "国创":
		return "anime"
	case "variety", "综艺":
		return "variety"
	default:
		return ""
	}
}

func extractYear(s string) int {
	if s == "" {
		return 0
	}
	m := reYearInText.FindStringSubmatch(s)
	if len(m) < 2 {
		return 0
	}
	y, _ := strconv.Atoi(m[1])
	return y
}

func cnToInt(s string) int {
	if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
		return n
	}
	digits := map[rune]int{
		'零': 0, '一': 1, '二': 2, '两': 2, '三': 3, '四': 4,
		'五': 5, '六': 6, '七': 7, '八': 8, '九': 9,
	}
	total, cur := 0, 0
	for _, r := range s {
		if r == '十' {
			if cur == 0 {
				cur = 1
			}
			total += cur * 10
			cur = 0
		} else if v, ok := digits[r]; ok {
			cur = v
		}
	}
	return total + cur
}

func extractSeasonNumber(s string) int {
	if s == "" {
		return 0
	}
	if m := reSeasonCN.FindStringSubmatch(s); len(m) >= 2 {
		if n := cnToInt(m[1]); n > 0 && n < 50 {
			return n
		}
	}
	if m := reSeasonEN.FindStringSubmatch(s); len(m) >= 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 && n < 50 {
			return n
		}
	}
	return 0
}

func extractEpisodeNumber(s string) int {
	if s == "" {
		return 0
	}
	if m := reSeasonEp.FindStringSubmatch(s); len(m) >= 3 {
		if n, err := strconv.Atoi(m[2]); err == nil && n > 0 {
			return n
		}
	}
	if m := reEpisodeOnly.FindStringSubmatch(s); len(m) >= 3 {
		for _, g := range m[1:] {
			if g != "" {
				if n, err := strconv.Atoi(g); err == nil && n > 0 {
					return n
				}
			}
		}
	}
	return 0
}

func isPlausibleEpisodeNum(n int) bool {
	if n <= 0 || n > 1999 {
		return false
	}
	// 排除年份与常见视频分辨率
	if n >= 1930 && n <= 2039 {
		return false
	}
	switch n {
	case 360, 480, 540, 720, 1080, 1440, 2160:
		return false
	}
	return true
}

// extractBracketEpisode 从「[Group] Title [01][WebRip 2160p]」这类字幕组/季番命名中提取括号集号。
// 取第一个落在合理集数范围内的括号纯数字，自动跳过 1080/2160 等分辨率与 19xx/20xx 年份。
func extractBracketEpisode(s string) int {
	for _, m := range reBracketEp.FindAllStringSubmatch(s, -1) {
		if len(m) < 2 {
			continue
		}
		if n, err := strconv.Atoi(m[1]); err == nil && isPlausibleEpisodeNum(n) {
			return n
		}
	}
	return 0
}

// extractEpisodeFromFileName 从网盘文件名中高精度提取真实集号：
// 1) 优先显式格式 SxxEyy / 第N集 / EPxx / Eyy；
// 2) 纯数字文件名（如 20.mkv / 020.mp4 / [20].mkv）；
// 3) 剥离技术噪音后的纯数字开头（如 20.2160p.WEB-DL.mkv / 020 4K HDR.mp4）；
// 4) 非电影场景下的「片名 + 分隔符 + 独立尾随集号」（如 云初令 - 20.mkv / 云初令.20.4K.mp4），绝不误判电影续集号（如 流浪地球2.mkv）。
func extractEpisodeFromFileName(fileName, mediaType string) int {
	if e := extractEpisodeNumber(fileName); e > 0 {
		return e
	}
	base := strings.TrimSpace(fileName)
	if idx := strings.LastIndexAny(base, `/\`); idx >= 0 {
		base = base[idx+1:]
	}
	stem := strings.TrimSpace(reVideoExt.ReplaceAllString(base, ""))
	if stem == "" {
		return 0
	}
	// 场景 A：纯数字文件名（如 20.mkv / 020.mp4 / [20].mkv）
	if m := rePureNumericEp.FindStringSubmatch(stem); len(m) >= 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && isPlausibleEpisodeNum(n) {
			return n
		}
	}
	// 场景 A2：字幕组/季番方括号集号（如 [MAI] Tenmaku no Jaadugar [01][WebRip 2160p].mkv / 作品名 (01).mp4）
	if mediaType != "movie" {
		if n := extractBracketEpisode(stem); n > 0 {
			return n
		}
	}
	// 剥离年份与常见视频编码/分辨率噪音后再尝试提取
	cleaned := reNoiseTokens.ReplaceAllString(stem, " ")
	cleaned = reYearInText.ReplaceAllString(cleaned, " ")
	cleaned = strings.TrimSpace(reMultiSpace.ReplaceAllString(cleaned, " "))
	cleaned = strings.TrimRight(cleaned, " ._-\t")
	if cleaned == "" {
		return 0
	}
	if m := rePureNumericEp.FindStringSubmatch(cleaned); len(m) >= 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && isPlausibleEpisodeNum(n) {
			return n
		}
	}
	// 场景 B：数字开头 + 技术标签（如 20.4K.HDR.mkv / 020_H265.mp4）
	if mediaType != "movie" {
		if m := reLeadingNumEp.FindStringSubmatch(stem); len(m) >= 2 {
			if n, err := strconv.Atoi(m[1]); err == nil && isPlausibleEpisodeNum(n) {
				rest := strings.TrimSpace(stem[len(m[0]):])
				restClean := strings.TrimSpace(reNoiseTokens.ReplaceAllString(reYearInText.ReplaceAllString(rest, " "), " "))
				restClean = strings.Trim(restClean, " ._-\t[]()（）【】")
				if restClean == "" {
					return n
				}
			}
		}
		// 场景 C：非电影「片名 + 分隔符 + 独立尾随数字」（如 云初令 - 20.mkv / 云初令 20 4K.mp4）
		if m := reTrailingSepEp.FindStringSubmatch(cleaned); len(m) >= 2 {
			if n, err := strconv.Atoi(m[1]); err == nil && isPlausibleEpisodeNum(n) {
				return n
			}
		}
	}
	return 0
}

func containsJunkKeyword(s string) bool {
	if s == "" {
		return false
	}
	low := strings.ToLower(s)
	for _, kw := range junkKeywords {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

// cleanMediaTitle 清理文件名与标题中的画质/编码/扩展名/年份/括号噪声，保留有辨识度的中文主片名与续集编号。
func cleanMediaTitle(raw string) string {
	s := reHTMLTag.ReplaceAllString(strings.TrimSpace(raw), "")
	if s == "" {
		return ""
	}
	// 去掉扩展名
	for _, ext := range []string{".mkv", ".mp4", ".avi", ".mov", ".ts", ".m2ts", ".flv", ".wmv", ".rmvb", ".webm"} {
		if strings.HasSuffix(strings.ToLower(s), ext) {
			s = s[:len(s)-len(ext)]
			break
		}
	}
	// 去除括号注释（如 [4K HDR] / (2024)）
	s = reSpecialBrackets.ReplaceAllString(s, " ")
	// 将常见分隔符换成空格
	s = strings.NewReplacer(".", " ", "_", " ", "·", " ", "：", " ", ":", " ", "—", " ").Replace(s)
	// 如果既有中文又有大段英文（如 "Dune Part Two 沙丘2 2024 2160p"），优先提取中文+数字主片名
	if hasCJK(s) {
		s = extractPreferredCJKTitle(s)
	}
	// 去掉 S01E05 / EP10 / 第10集 等集数标识
	s = regexp.MustCompile(`(?i)\bS\d{1,2}E\d{1,4}\b`).ReplaceAllString(s, " ")
	s = reEpisodeOnly.ReplaceAllString(s, " ")
	// 去掉年份和画质词
	s = reYearInText.ReplaceAllString(s, " ")
	s = reNoiseTokens.ReplaceAllString(s, " ")
	// 去掉残留单独年份或分辨率数字
	s = reMultiSpace.ReplaceAllString(strings.TrimSpace(s), " ")
	return strings.Trim(s, " -_·:：")
}

func hasCJK(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

// extractPreferredCJKTitle 从中英混排文件名提取干净的中文标题段（保留续集数字如 "沙丘2"、"流浪地球2"）。
func extractPreferredCJKTitle(s string) string {
	// 切掉画质/编码/集数之后的所有尾巴
	cutRe := regexp.MustCompile(`(?i)\b(2160p|1080p|720p|4k|hdr|web[-.]?dl|bluray|remux|x265|x264|hevc|h265|h264|s\d{1,2}e\d{1,4}|ep?\d{1,4})\b`)
	if loc := cutRe.FindStringIndex(s); loc != nil && loc[0] > 0 {
		prefix := strings.TrimSpace(s[:loc[0]])
		if hasCJK(prefix) {
			s = prefix
		}
	}
	// 分词保留含汉字的词以及紧跟汉字后的季/续集数字
	tokens := strings.Fields(s)
	var kept []string
	for _, tok := range tokens {
		if hasCJK(tok) {
			kept = append(kept, tok)
			continue
		}
		if len(kept) > 0 && isShortSequelToken(tok) {
			kept = append(kept, tok)
		}
	}
	if len(kept) > 0 {
		return strings.Join(kept, " ")
	}
	return s
}

func isShortSequelToken(tok string) bool {
	t := strings.ToUpper(strings.TrimSpace(tok))
	switch t {
	case "2", "3", "4", "5", "II", "III", "IV":
		return true
	}
	return false
}

// normalizeTitleCore 将片名归一化为用于精确对比的核心字符串（去标点、去空白、去季号、转小写、常见别名归一化）。
func normalizeTitleCore(s string) string {
	s = reHTMLTag.ReplaceAllString(s, "")
	s = reSeasonCN.ReplaceAllString(s, "")
	s = reSeasonEN.ReplaceAllString(s, "")
	s = reSpecialBrackets.ReplaceAllString(s, "")
	s = reYearInText.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "年番", "")
	s = strings.ReplaceAll(s, "最终季", "")
	s = strings.ReplaceAll(s, "特别篇", "")
	s = strings.ReplaceAll(s, "剧场版", "")
	s = strings.ReplaceAll(s, "后宫甄嬛传", "甄嬛传")
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.Is(unicode.Han, r) || unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// episodeBudget 控制整集传输量，播放器仍独立控制同屏密度。
func episodeBudget(duration float64, sorted []Comment) int {
	if duration <= 0 || math.IsNaN(duration) || math.IsInf(duration, 0) {
		duration = 0
		if len(sorted) > 0 {
			// 未知时长时忽略末端离群时间戳。
			duration = sorted[(len(sorted)-1)*99/100].TimeSec
		}
	}
	if duration >= maxEpisodeBudget/commentsPerSecond {
		return maxEpisodeBudget
	}
	return max(minEpisodeBudget, int(math.Ceil(duration*commentsPerSecond)))
}

// CleanAndSampleComments 保留显式指定数量的调用方式。
func CleanAndSampleComments(raw []Comment, maxCount int) []Comment {
	return cleanEpisode(raw, maxCount, 0)
}

func cleanEpisode(raw []Comment, maxCount int, duration float64) []Comment {
	if len(raw) == 0 {
		return []Comment{}
	}

	cleaned := make([]Comment, 0, len(raw))
	for _, c := range raw {
		if c.TimeSec < 0 || c.TimeSec > 86400 || math.IsNaN(c.TimeSec) || math.IsInf(c.TimeSec, 0) {
			continue
		}
		txt := strings.TrimSpace(commentWhitespace.Replace(c.Text))
		if txt == "" {
			continue
		}
		runes := []rune(txt)
		if len(runes) > maxCommentTextRunes {
			txt = string(runes[:maxCommentTextRunes])
		}
		mode := c.Mode
		if mode != ModeBottom && mode != ModeTop {
			mode = ModeScroll
		}
		color := c.Color
		if color <= 0 || color > 0xFFFFFF {
			color = DefaultColorRGB
		}
		cleaned = append(cleaned, Comment{
			TimeSec: math.Round(c.TimeSec*100) / 100,
			Mode:    mode,
			Color:   color,
			Text:    txt,
			Like:    c.Like,
		})
	}
	if len(cleaned) == 0 {
		return []Comment{}
	}

	sort.Slice(cleaned, func(i, j int) bool {
		if cleaned[i].TimeSec != cleaned[j].TimeSec {
			return cleaned[i].TimeSec < cleaned[j].TimeSec
		}
		return cleaned[i].Like > cleaned[j].Like
	})

	// 2 秒时间窗内完全相同文案最多保留 2 条，防刷屏糊脸
	type dedupKey struct {
		slot int64
		text string
	}
	seen := make(map[dedupKey]int, len(cleaned))
	deduped := make([]Comment, 0, len(cleaned))
	for _, c := range cleaned {
		k := dedupKey{slot: int64(c.TimeSec / 2.0), text: strings.ToLower(c.Text)}
		if seen[k] >= 2 {
			continue
		}
		seen[k]++
		deduped = append(deduped, c)
	}

	if maxCount <= 0 {
		maxCount = episodeBudget(duration, deduped)
	}
	if len(deduped) <= maxCount {
		return deduped
	}

	// 只记录非空时间片的边界，避免按最大时间戳分配大量空桶。
	ends := make([]int, 0, 256)
	for i := 1; i < len(deduped); i++ {
		if int(deduped[i].TimeSec/10) != int(deduped[i-1].TimeSec/10) {
			ends = append(ends, i)
		}
	}
	ends = append(ends, len(deduped))

	// 每片先保留一条，剩余按数量比例累计分配，避免独立取整后截断片尾。
	reserve := 0
	if len(ends) <= maxCount {
		reserve = 1
	}
	budget := int64(maxCount - reserve*len(ends))
	total := int64(len(deduped) - reserve*len(ends))
	sampled := make([]Comment, 0, maxCount)
	start, assigned := 0, int64(0)
	for i, end := range ends {
		b := deduped[start:end]
		start = end
		target := (int64(end-reserve*(i+1))*budget + total/2) / total
		quota := reserve + int(target-assigned)
		assigned = target
		if quota == 0 {
			continue
		}
		if quota < len(b) {
			sort.SliceStable(b, func(i, j int) bool { return b[i].Like > b[j].Like })
			b = b[:quota]
			sort.SliceStable(b, func(i, j int) bool { return b[i].TimeSec < b[j].TimeSec })
		}
		sampled = append(sampled, b...)
	}
	return sampled
}

// ComputeQualityStats 计算覆盖率与分布集中度（吸收并强化猫窝 dmQuality 逻辑）。
func ComputeQualityStats(items []Comment, durationSec float64) QualityStats {
	st := QualityStats{Count: len(items)}
	if len(items) == 0 {
		return st
	}
	times := make([]float64, 0, len(items))
	for _, c := range items {
		switch c.Mode {
		case ModeTop:
			st.Top++
		case ModeBottom:
			st.Bottom++
		default:
			st.Scroll++
		}
		if c.TimeSec > st.MaxTime {
			st.MaxTime = c.TimeSec
		}
		if c.TimeSec >= 0 {
			times = append(times, c.TimeSec)
		}
	}
	sort.Float64s(times)
	if len(times) > 0 {
		p95Idx := int(math.Floor(float64(len(times)-1) * 0.95))
		st.P95Time = math.Round(times[p95Idx]*100) / 100
	}

	dur := durationSec
	if dur <= 0 || math.IsNaN(dur) || math.IsInf(dur, 0) {
		dur = 0
	}
	if dur > 0 {
		st.Cover = math.Min(1.0, math.Round((st.MaxTime/dur)*1000)/1000)
		const buckets = 10
		width := dur / buckets
		if width > 0 {
			counts := make([]int, buckets)
			maxBucket := 0
			for _, t := range times {
				idx := int(t / width)
				if idx < 0 {
					idx = 0
				}
				if idx >= buckets {
					idx = buckets - 1
				}
				counts[idx]++
				if counts[idx] > maxBucket {
					maxBucket = counts[idx]
				}
			}
			st.PeakShare = math.Round((float64(maxBucket)/float64(len(items)))*1000) / 1000
		}
	}
	return st
}
