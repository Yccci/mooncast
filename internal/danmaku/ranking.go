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

// Short episodes without anime metadata may be anime; try these sources only as a fallback.
func animeFallbackQuery(pq ParsedQuery) bool {
	return pq.MediaType == "tv" && pq.Episode > 0 &&
		(pq.DurationSec == 0 || (pq.DurationSec >= 1080 && pq.DurationSec <= 1800))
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
	alias := pq.original != "" && core != probe.NormCore && core == titleVariants.Replace(normalizeTitleCore(pq.original))
	if alias {
		probe.NormCore = core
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
