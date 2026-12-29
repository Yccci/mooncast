package danmaku

import (
	"math"
	"strconv"
	"strings"
)

// 常见繁体片名字形。只做等价字形替换，不做子串或拼音模糊匹配。
var titleVariants = strings.NewReplacer(
	"進", "进", "擊", "击", "無", "无", "職", "职", "轉", "转", "異", "异",
	"從", "从", "開", "开", "學", "学", "園", "园", "戰", "战", "術", "术",
	"迴", "回", "靈", "灵", "劍", "剑", "風", "风", "滅", "灭", "蘭", "兰",
	"愛", "爱", "龍", "龙", "與", "与", "夢", "梦", "時", "时", "門", "门",
	"傳", "传", "記", "记", "國", "国", "畫", "画", "體", "体", "獵", "猎",
	"慶", "庆", "餘", "余", "蓮", "莲", "師", "师", "獸", "兽", "後", "后",
)

func animeQuery(pq ParsedQuery) bool {
	if pq.MediaType == "anime" {
		return true
	}
	return pq.MediaType == "tv" && (pq.Episode > 60 || strings.Contains(pq.RawTitle, "动漫") ||
		strings.Contains(pq.RawTitle, "动画") || strings.Contains(pq.RawTitle, "番剧"))
}

// 请求的动漫倾向分级：动漫源与非动漫源并行搜索，由候选评分中的「动漫匹配项」决定取舍。
const (
	animeAffinityNone     = -1 // 明确非动漫（电影、综艺、常规 33 分钟以上剧集）
	animeAffinityUnknown  = 0  // 无法判断，不计分
	animeAffinityMaybe    = 1  // 可能动漫（tv + 有集数 + 片长未知）
	animeAffinityLikely   = 2  // 很可能动漫（tv + 有集数 + 单集 18~30 分钟）
	animeAffinityExplicit = 3  // 明确动漫
)

// rawTitleHasAnimeSignal 判断标题/文件名是否带明确的动漫信号（用于识别动画电影）。
func rawTitleHasAnimeSignal(raw string) bool {
	for _, kw := range []string{"动画", "动漫", "番剧", "剧场版", "アニメ"} {
		if strings.Contains(raw, kw) {
			return true
		}
	}
	return false
}

// queryAnimeAffinity 判断请求本身的动漫倾向。
func queryAnimeAffinity(pq ParsedQuery) int {
	if animeQuery(pq) {
		return animeAffinityExplicit
	}
	switch pq.MediaType {
	case "variety":
		return animeAffinityNone
	case "movie":
		// 电影本身不区分动漫/真人：标题或文件名带「动画/动漫/剧场版」等信号时按明确动漫处理；
		// 没有信号时无法判断（不计分），避免把《铃芽之旅》这类无关键词的动画电影误判为非动漫。
		if rawTitleHasAnimeSignal(pq.RawTitle) {
			return animeAffinityExplicit
		}
		return animeAffinityUnknown
	case "tv":
		if pq.DurationSec >= 2000 {
			return animeAffinityNone
		}
		if pq.Episode > 0 {
			switch {
			case pq.DurationSec == 0:
				return animeAffinityMaybe
			case pq.DurationSec >= 1080 && pq.DurationSec <= 1800:
				return animeAffinityLikely
			}
		}
	}
	return animeAffinityUnknown
}

func queryAnimeAffinityLabel(pq ParsedQuery) string {
	switch queryAnimeAffinity(pq) {
	case animeAffinityExplicit:
		return "明确动漫"
	case animeAffinityLikely:
		return "很可能动漫"
	case animeAffinityMaybe:
		return "可能动漫"
	case animeAffinityNone:
		return "非动漫"
	default:
		return "无法判断"
	}
}

// isAnimeCandidate 判断候选作品及其弹幕源是否动漫向（作品类型为 anime，或来自动漫专属源）。
func isAnimeCandidate(c AnimeCandidate) bool {
	if normalizeMediaType(c.MediaType) == "anime" || inferCandidateType(c) == "anime" {
		return true
	}
	return c.Provider == "animeko" || c.Provider == "bahamut"
}

// animeAffinityScore 将「请求是否动漫」与「候选/弹幕源是否动漫」作为独立评分项。
// 返回 (得分, 权重)，权重为 0 表示请求无动漫倾向、不计分。
func animeAffinityScore(pq ParsedQuery, c AnimeCandidate) (int, int) {
	const maxPoints = 20
	affinity := queryAnimeAffinity(pq)
	if affinity == animeAffinityUnknown {
		return 0, 0
	}
	candAnime := isAnimeCandidate(c)
	switch affinity {
	case animeAffinityExplicit:
		if candAnime {
			return maxPoints, maxPoints
		}
		return 0, maxPoints
	case animeAffinityLikely:
		if candAnime {
			return 18, maxPoints
		}
		return 5, maxPoints
	case animeAffinityMaybe:
		// 片长未知时动漫属性本身无证据，两边同分，让媒体类型匹配等既有评分项决定。
		return 12, maxPoints
	default: // animeAffinityNone
		if candAnime {
			return 0, maxPoints
		}
		return maxPoints, maxPoints
	}
}

func rawSearchTitle(raw string) string {
	s := strings.TrimSpace(reHTMLTag.ReplaceAllString(raw, ""))
	s = strings.TrimSpace(reVideoExt.ReplaceAllString(s, ""))
	if s == "" || len([]rune(s)) > 40 || strings.ContainsAny(s, `/\`) {
		return ""
	}
	return s
}

func searchTerms(pq ParsedQuery) []string {
	terms := []string{pq.SearchQuery}
	add := func(term string) {
		term = strings.TrimSpace(term)
		if term == "" || len(term) > 240 || len(terms) >= 4 {
			return
		}
		for _, t := range terms {
			if strings.EqualFold(term, t) {
				return
			}
		}
		terms = append(terms, term)
	}
	add(pq.original)
	// 保留原始标点写法（如「奔跑吧·大湾区篇」）：360 搜索对关键词里的间隔号敏感，
	// cleanMediaTitle 把「·」换成空格后只返回旧季，导致新节目整条漏检。
	if raw := rawSearchTitle(pq.RawTitle); raw != "" && raw != pq.SearchQuery && normalizeTitleCore(raw) == pq.NormCore {
		add(raw)
	}
	add(pq.CleanTitle)
	if pq.Season > 1 {
		add(strings.TrimSpace(reSeasonCN.ReplaceAllString(pq.CleanTitle, "")) + strconv.Itoa(pq.Season))
	}
	return terms
}

// 先执行原有排除规则，再按实际可用证据归一化分数。
func candidateConfidence(pq ParsedQuery, c AnimeCandidate) (int, string) {
	if m := partPattern.FindStringSubmatch(c.Title); m != nil {
		part, _ := strconv.Atoi(m[1])
		if part != pq.part {
			return 0, "part_conflict"
		}
	} else if pq.part > 1 {
		return 0, "part_missing"
	}
	if pq.MediaType == "variety" && normalizeMediaType(c.MediaType) == "tv" && c.Year != 0 && pq.Year != 0 && c.Year != pq.Year {
		return 0, "variety_year_conflict"
	}
	probe := pq
	probe.NormCore = titleVariants.Replace(pq.NormCore)
	c.Title = titleVariants.Replace(c.Title)
	core := normalizeTitleCore(c.Title)
	// 候选片名与请求片名/原始标题/标题桥别名（多语言译名）任一整名相等即视为别名命中；
	// 仅做全名精确比对，衍生剧（如「鱿鱼游戏：真人挑战赛」）不会等于任一目标核心，仍按 title_mismatch 拒绝。
	alias := false
	if core != probe.NormCore {
		for _, altCore := range aliasTitleCores(pq) {
			if core == altCore {
				probe.NormCore = core
				alias = true
				break
			}
		}
	}
	season := c.Season
	if season == 0 {
		season = extractSeasonNumber(c.Title)
	}
	if pq.MediaType != "movie" && normalizeMediaType(c.MediaType) != "movie" {
		probe.NormCore, probe.Season, core, season = resolveImplicitSeason(probe.NormCore, probe.Season, core, season)
	}
	if pq.Season > 1 && season == 0 && pq.MediaType != "movie" && core == probe.NormCore+strconv.Itoa(pq.Season) {
		probe.NormCore, c.Season, season = core, pq.Season, pq.Season
	}
	if pq.Season > 1 && season == 0 && pq.absolute > pq.Episode {
		probe.Season, probe.Year = 0, 0
	}
	base, reject := ScoreCandidate(probe, c)
	if reject != "" {
		return 0, reject
	}
	points, weight := 30, 30
	if core != probe.NormCore {
		points -= 6
	} else if alias {
		points -= 2
	}
	if probe.Season > 0 && season > 0 {
		weight += 20
		if season == probe.Season {
			points += 20
		}
	}
	if probe.Year > 0 && c.Year > 0 {
		weight += 15
		points += max(0, 15-5*int(math.Abs(float64(probe.Year-c.Year))))
	}
	kind := normalizeMediaType(c.MediaType)
	if kind == "" {
		kind = inferCandidateType(c)
	}
	if kind != "" && pq.MediaType != "" {
		weight += 10
		if kind == pq.MediaType || (kind == "anime" && animeQuery(pq)) {
			points += 10
		} else if pq.MediaType == "tv" && kind == "anime" && pq.DurationSec < 1800 {
			points += 7
		}
	}
	if pts, w := animeAffinityScore(pq, c); w > 0 {
		weight += w
		points += pts
	}
	if c.EpisodeCount > 0 && pq.Episode > 0 {
		weight += 5
		if c.EpisodeCount >= pq.Episode {
			points += 5
		}
	}
	score := points * 100 / weight
	if weight < 50 {
		score = min(score, 87)
	}
	if probe.Season > 1 && season == 0 && pq.absolute <= pq.Episode && (probe.Year <= 0 || c.Year != probe.Year) {
		return 0, "season_unconfirmed"
	}
	if base < 100 || (pq.Season > 1 && season == 0 && pq.absolute <= pq.Episode) {
		score = min(score, 76)
	}
	return score, ""
}

func episodeQuery(pq ParsedQuery, c AnimeCandidate) ParsedQuery {
	if pq.Season > 1 && pq.absolute > pq.Episode && c.Season == 0 && extractSeasonNumber(c.Title) == 0 &&
		!strings.HasSuffix(normalizeTitleCore(c.Title), strconv.Itoa(pq.Season)) {
		pq.Episode = pq.absolute
	}
	return pq
}

func streamQuality(stats QualityStats, raw int, duration float64, platform int) int {
	timeFit, coverage, spread := 0.5, 0.5, 0.5
	if duration > 0 {
		coverage, spread = stats.Cover, 1-stats.PeakShare
		if platform > 0 {
			timeFit = max(0.0, 1-4*math.Abs(float64(platform)-duration)/duration)
		}
	}
	volume := min(1.0, math.Log1p(float64(stats.Count))/math.Log1p(12000))
	retained := min(1.0, float64(stats.Count)/float64(max(1, min(raw, maxEpisodeBudget))))
	return int(math.Round(30*timeFit + 25*coverage + 20*volume + 15*spread + 10*retained))
}
