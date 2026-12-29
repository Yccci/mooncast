package danmaku

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

const (
	// MinCandidateScore 候选作品准入最低置信分（低于此分数直接拒配，宁缺毋滥）。
	MinCandidateScore = 60
)

// ScoreCandidate 执行前三道防错配硬门禁（标题精确度 + 媒体类型硬隔离 + 年份/季号强对齐）。
// 返回 (score, rejectReason)。若 rejectReason != "" 或 score < MinCandidateScore 则直接拒绝。
func ScoreCandidate(pq ParsedQuery, cand AnimeCandidate) (int, string) {
	rawCandTitle := strings.TrimSpace(reHTMLTag.ReplaceAllString(cand.Title, ""))
	if rawCandTitle == "" {
		return -1, "empty_title"
	}

	// ---- 第一重门禁：拒绝片花 / 预告 / 解说 / 花絮 ----
	if !pq.IsSpecial {
		if containsJunkKeyword(rawCandTitle) || containsJunkKeyword(cand.Channel) {
			return -1, "junk_or_trailer"
		}
	}

	// 提取候选标题中的季号和核心标题
	candSeason := cand.Season
	if candSeason <= 0 {
		candSeason = extractSeasonNumber(rawCandTitle)
	}
	candCore := normalizeTitleCore(rawCandTitle)
	wantCore := pq.NormCore
	if wantCore == "" || candCore == "" {
		return -1, "empty_core"
	}
	candType := normalizeMediaType(cand.MediaType)
	if candType == "" {
		candType = inferCandidateType(cand)
	}
	wantType := pq.MediaType
	// 「喜人奇妙夜3」这类紧贴尾数的季号写法与「喜人奇妙夜 第3季」互为等价，
	// 但仅在另一侧带有明确季号时归一，避免把「XX2」误当成任意无季号的候选。
	wantSeason := pq.Season
	if wantType != "movie" && candType != "movie" {
		wantCore, wantSeason, candCore, candSeason = resolveImplicitSeason(wantCore, wantSeason, candCore, candSeason)
	}

	// ---- 第一重门禁（续）：标题精确匹配，严禁子串衍生剧误伤（如搜"功夫"绝不命中"功夫熊猫"） ----
	score := 0
	switch {
	case candCore == wantCore:
		score += 100
	case strings.TrimSuffix(candCore, "1") == wantCore || strings.TrimSuffix(wantCore, "1") == candCore:
		// 如 "流浪地球1" vs "流浪地球"
		score += 88
	case matchTitleWithAllowedSuffix(wantCore, candCore):
		score += 82
	default:
		return -1, fmt.Sprintf("title_mismatch(%s!=%s)", candCore, wantCore)
	}

	// ---- 第二重门禁：媒体类型硬隔离（电影 vs 剧集 vs 动漫） ----

	if wantType == "variety" && (candType == "movie" || candType == "anime") {
		return -1, "variety_type_conflict"
	}
	if wantType == "movie" {
		if candType == "tv" || candType == "variety" {
			return -1, "type_mismatch(want_movie_got_tv)"
		}
		if cand.EpisodeCount > 3 && candType != "movie" {
			return -1, "type_mismatch(too_many_episodes_for_movie)"
		}
		if candType == "movie" {
			score += 20
		}
	} else if wantType == "tv" {
		if candType == "movie" {
			return -1, "type_mismatch(want_tv_got_movie)"
		}
		// 月映前端/客户端只有 movie / tv 两类，没有单独 anime 分类，因此播动漫时也会传 media_type=tv；
		// 改用「片长 + 集数 + 标题信号」智能区分真人剧与动漫，不再一刀切误杀所有动漫。
		isAnimeLikely := (pq.DurationSec >= 1080 && pq.DurationSec <= 1740 && candType == "anime" && pq.Episode > 0) ||
			pq.Episode > 60 ||
			strings.Contains(pq.RawTitle, "动画") ||
			strings.Contains(pq.RawTitle, "动漫")
		if isAnimeLikely {
			if candType == "anime" {
				score += 28
			} else if candType == "tv" {
				score -= 15
			}
		} else if pq.DurationSec >= 2000 {
			// 真人剧常规片长（>=33 分钟，如《三体》45 分钟）：真人剧明显加分、动漫大幅降权（避免抢跑真人剧）
			if candType == "tv" {
				score += 28
			} else if candType == "anime" {
				score -= 55
			}
		} else {
			if candType == "tv" {
				score += 18
			} else if candType == "anime" {
				score += 10
			}
		}
	} else if wantType == "anime" {
		if candType == "anime" {
			score += 30
		} else if candType == "movie" && pq.Episode > 1 {
			return -1, "type_mismatch(want_anime_series_got_movie)"
		} else if candType == "tv" && !strings.Contains(rawCandTitle, "动画") && !strings.Contains(rawCandTitle, "动漫") {
			// 搜动漫时遇到同名真人剧降权
			score -= 35
		}
	}

	// ---- 第三重门禁：季号 + 年份强对齐 ----
	if wantType != "movie" {
		if wantSeason >= 2 {
			if candSeason > 0 && candSeason != wantSeason {
				return -1, fmt.Sprintf("season_mismatch(want=%d,got=%d)", wantSeason, candSeason)
			}
			if candSeason == wantSeason {
				score += 35
			} else {
				// 候选未标季号时，如果年份明显更早（第一季），拒配；否则降权
				if pq.Year > 0 && cand.Year > 0 && pq.Year-cand.Year >= 2 {
					return -1, "season_likely_s1_by_year"
				}
				score -= 25
			}
		} else if wantSeason == 1 || (wantSeason == 0 && wantType == "tv") {
			if candSeason >= 2 {
				return -1, fmt.Sprintf("season_mismatch(want_s1,got_s%d)", candSeason)
			}
		}
	}

	if pq.Year > 0 && cand.Year > 0 {
		diff := int(math.Abs(float64(pq.Year - cand.Year)))
		switch {
		case diff == 0:
			score += 40
		case diff == 1:
			score += 25
		case diff == 2:
			score -= 30
		case diff == 3:
			score -= 60
		default:
			// 年份相差 >= 4 年（典型新老翻拍/同名老片）直接拒配
			return -1, fmt.Sprintf("year_mismatch(want=%d,got=%d)", pq.Year, cand.Year)
		}
	}

	// 平台先验微调（动漫优先 B 站/腾讯，国产剧优先爱奇艺/腾讯/优酷/芒果）
	if cand.Provider == "bilibili" && (wantType == "anime" || (wantType == "tv" && ((pq.DurationSec >= 1080 && pq.DurationSec <= 1740) || pq.Episode > 60))) {
		score += 12
	}
	if cand.EpisodeCount > 0 && pq.Episode > 0 && cand.EpisodeCount >= pq.Episode {
		score += 10
	}

	if score < MinCandidateScore {
		return score, "low_confidence"
	}
	return score, ""
}

func inferCandidateType(cand AnimeCandidate) string {
	ch := strings.ToLower(cand.Channel + " " + cand.Title)
	switch {
	case strings.Contains(ch, "动漫") || strings.Contains(ch, "动画") || strings.Contains(ch, "番剧") || strings.Contains(ch, "国创"):
		return "anime"
	case strings.Contains(ch, "电影"):
		return "movie"
	case strings.Contains(ch, "电视剧") || strings.Contains(ch, "网剧"):
		return "tv"
	case strings.Contains(ch, "综艺"):
		return "variety"
	}
	if cand.EpisodeCount > 1 {
		return "tv"
	}
	return ""
}

// splitTrailingSeason 将紧贴标题末尾的数字季号拆出（如「喜人奇妙夜3」→「喜人奇妙夜」, 3）。
func splitTrailingSeason(core string) (string, int) {
	i := len(core)
	for i > 0 && core[i-1] >= '0' && core[i-1] <= '9' {
		i--
	}
	if i == 0 || i == len(core) {
		return core, 0
	}
	n, err := strconv.Atoi(core[i:])
	if err != nil || n < 2 || n > 30 {
		return core, 0
	}
	return core[:i], n
}

// resolveImplicitSeason 归一「紧贴数字季号」与「第N季」两种写法。
func resolveImplicitSeason(wantCore string, wantSeason int, candCore string, candSeason int) (string, int, string, int) {
	if wantSeason == 0 && candSeason >= 2 {
		if base, n := splitTrailingSeason(wantCore); n == candSeason && base == candCore {
			return base, n, candCore, candSeason
		}
	}
	if wantSeason >= 2 && candSeason == 0 {
		if base, n := splitTrailingSeason(candCore); n == wantSeason && base == wantCore {
			return wantCore, wantSeason, base, n
		}
	}
	return wantCore, wantSeason, candCore, candSeason
}

// matchTitleWithAllowedSuffix 仅允许安全后缀差异（如"4K修复版"/"导演剪辑版"/"粤语版"/"国语版"/"动画版"），
// 严格拒绝衍生作品（如 "功夫" vs "功夫熊猫" / "狂飙" vs "狂飙支队"）。
func matchTitleWithAllowedSuffix(wantCore, candCore string) bool {
	allowedSuffixes := []string{
		"修复版", "重制版", "加长版", "导演剪辑版", "未删减版", "未删减",
		"完整版", "普通话版", "国语版", "粤语版", "川话版", "四川话版", "方言版",
		"日语版", "英语版", "原声版", "剧场版",
		"电影版", "动画版", "真人版", "tv版", "高清版", "蓝光版", "4k",
	}
	stripAllowed := func(s string) string {
		for _, suf := range allowedSuffixes {
			s = strings.TrimSuffix(s, suf)
		}
		return s
	}
	w := stripAllowed(wantCore)
	c := stripAllowed(candCore)
	return w != "" && w == c
}

// PickTargetEpisode 从作品分集列表中精确定位目标集数（自动剔除穿插的预告/花絮条目）。
func PickTargetEpisode(episodes []EpisodeCandidate, pq ParsedQuery) (EpisodeCandidate, bool) {
	if len(episodes) == 0 {
		return EpisodeCandidate{}, false
	}

	if !pq.manualEpisode && (pq.MediaType == "variety" || pq.edition.Kind != "") {
		return pickEdition(episodes, pq)
	}
	// 过滤掉明显是预告/片花/花絮的条目
	var mainEps []EpisodeCandidate
	for _, ep := range episodes {
		if !pq.IsSpecial && (containsJunkKeyword(ep.Title) || parseEdition(ep.Title).Kind != "") {
			continue
		}
		mainEps = append(mainEps, ep)
	}
	if len(mainEps) == 0 {
		return EpisodeCandidate{}, false
	}

	// 电影默认取第一条正片（跳过明显 <10 分钟的预告片，优先选时长最长的正片）
	if pq.MediaType == "movie" || pq.Episode <= 0 {
		var longEps []EpisodeCandidate
		for _, ep := range mainEps {
			if ep.DurationSec <= 0 || ep.DurationSec >= 600 {
				longEps = append(longEps, ep)
			}
		}
		pool := mainEps
		if len(longEps) > 0 {
			pool = longEps
		}
		best := pool[0]
		for _, ep := range pool[1:] {
			if ep.DurationSec > best.DurationSec {
				best = ep
			}
		}
		return best, true
	}

	// 剧集/动漫：优先精确匹配 EpisodeNum
	for _, ep := range mainEps {
		if ep.EpisodeNum == pq.Episode {
			return ep, true
		}
	}
	// 次优：从分集标题提取集数匹配
	for _, ep := range mainEps {
		if extractEpisodeNumber(ep.Title) == pq.Episode {
			return ep, true
		}
	}
	// 兜底：若列表本身为连续正片且未标 EpisodeNum，按 1-based 下标命中
	if pq.Episode >= 1 && pq.Episode <= len(mainEps) {
		for _, ep := range mainEps {
			if ep.EpisodeNum != 0 || extractEpisodeNumber(ep.Title) != 0 {
				return EpisodeCandidate{}, false
			}
		}
		cand := mainEps[pq.Episode-1]
		if cand.EpisodeNum == 0 {
			cand.EpisodeNum = pq.Episode
			return cand, true
		}
	}
	return EpisodeCandidate{}, false
}

// ValidateCommentStream 执行第四重硬门禁：按视频真实片长检验弹幕覆盖率 (cover) 与分布集中度 (peakShare)。
// 返回 (ok, reason)。
func ValidateCommentStream(items []Comment, pq ParsedQuery, durationSec float64) (QualityStats, bool, string) {
	stats := ComputeQualityStats(items, durationSec)
	if stats.Count == 0 {
		return stats, false, "no_comments"
	}

	// 明显是未开播剧的预告片/占位页（仅极少几条弹幕且最大时间 < 5 分钟）
	if stats.Count < 10 && durationSec >= 1200 && stats.MaxTime < 300 {
		return stats, false, fmt.Sprintf("likely_trailer(count=%d,max=%.0fs)", stats.Count, stats.MaxTime)
	}

	if durationSec > 0 {
		// 1. 电影（>= 80分钟）：弹幕 P95 时间必须至少覆盖 45% 片长（防把 35 分钟单集网剧/预告错配给 2 小时电影）
		if (pq.MediaType == "movie" || durationSec >= 4800) && stats.P95Time < durationSec*0.45 {
			return stats, false, fmt.Sprintf("movie_duration_too_short(p95=%.0fs,dur=%.0fs)", stats.P95Time, durationSec)
		}
		// 2. 常规单集剧/动漫（10`70分钟）：弹幕 P95 时间不能远超片长 1.65 倍（防把 45 分钟真人剧错配给 21 分钟动漫，或把 2 小时电影错配给单集）
		if pq.MediaType != "movie" && durationSec >= 600 && durationSec <= 4200 && stats.P95Time > durationSec*1.65 {
			return stats, false, fmt.Sprintf("episode_duration_too_long(p95=%.0fs,dur=%.0fs)", stats.P95Time, durationSec)
		}
		// 3. 分布集中度校验（猫窝 dmQuality 强化版）：大量弹幕超过 65% 全挤在 10% 局部区间说明严重错位
		if stats.Count > 500 && stats.PeakShare > 0.65 && stats.Cover < 0.5 {
			return stats, false, fmt.Sprintf("concentrated_misaligned(peak=%.2f,cover=%.2f)", stats.PeakShare, stats.Cover)
		}
	}
	return stats, true, ""
}
