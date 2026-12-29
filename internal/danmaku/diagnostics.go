package danmaku

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// 日志只保留短片名，不记录播放链接、请求参数、原始错误或弹幕文本。
func logField(text string, maxBytes int) string {
	if strings.ContainsAny(text, "/\\?=&") {
		return "已隐藏"
	}
	var b strings.Builder
	for i, r := range text {
		if i >= maxBytes {
			b.WriteRune('…')
			break
		}
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			r = ' '
		}
		b.WriteRune(r)
	}
	return b.String()
}

func logTitle(title string) string { return logField(title, 144) }

func logFileName(name string) string { return logField(name, 240) }

func clipText(text string, maxRunes int) string {
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return ' '
		}
		return r
	}, text)
	r := []rune(text)
	if len(r) <= maxRunes {
		return text
	}
	return string(r[:maxRunes]) + "…"
}

func sourceLogLabel(c AnimeCandidate) string {
	label := ProviderLabel(c.Provider)
	if strings.HasPrefix(c.ExternalID, "kan360:") {
		return "360聚合-" + label
	}
	return "原生-" + label
}

func candidateBrief(c AnimeCandidate, withScore bool) string {
	var meta []string
	if kind := normalizeMediaType(c.MediaType); kind != "" {
		meta = append(meta, kind)
	}
	if c.Year > 0 {
		meta = append(meta, strconv.Itoa(c.Year))
	}
	if c.Season > 0 {
		meta = append(meta, fmt.Sprintf("第%d季", c.Season))
	}
	if c.EpisodeCount > 0 {
		meta = append(meta, fmt.Sprintf("%d集", c.EpisodeCount))
	}
	if withScore {
		meta = append(meta, fmt.Sprintf("匹配分=%d", c.Score))
	}
	title := logField(c.Title, 72)
	if title == "" {
		title = "空标题"
	}
	out := fmt.Sprintf("%s《%s》", sourceLogLabel(c), title)
	if len(meta) > 0 {
		out += "(" + strings.Join(meta, ",") + ")"
	}
	return out
}

func candidateListBrief(cands []AnimeCandidate, withScore bool, limit int) string {
	if len(cands) == 0 {
		return "无"
	}
	n := len(cands)
	if limit > 0 && n > limit {
		n = limit
	}
	parts := make([]string, 0, n+1)
	for _, c := range cands[:n] {
		parts = append(parts, candidateBrief(c, withScore))
	}
	if len(cands) > n {
		parts = append(parts, fmt.Sprintf("…共%d个", len(cands)))
	}
	return strings.Join(parts, "; ")
}

type candidateReject struct {
	cand   AnimeCandidate
	score  int
	reason string
}

func rejectListBrief(rejects []candidateReject, limit int) string {
	if len(rejects) == 0 {
		return "无"
	}
	n := len(rejects)
	if limit > 0 && n > limit {
		n = limit
	}
	parts := make([]string, 0, n+1)
	for _, r := range rejects[:n] {
		reason := strings.TrimSpace(r.reason)
		if reason == "" {
			reason = "low_score"
		}
		parts = append(parts, fmt.Sprintf("%s 原因=%s 得分=%d", candidateBrief(r.cand, false), clipText(reason, 80), r.score))
	}
	if len(rejects) > n {
		parts = append(parts, fmt.Sprintf("…共%d个", len(rejects)))
	}
	return strings.Join(parts, "; ")
}

func episodeBrief(ep EpisodeCandidate) string {
	meta := fmt.Sprintf("编号=%d", ep.EpisodeNum)
	if ep.DurationSec > 0 {
		meta += fmt.Sprintf(",片长=%ds", ep.DurationSec)
	}
	return fmt.Sprintf("《%s》(%s)", logTitle(ep.Title), meta)
}

func episodeListBrief(eps []EpisodeCandidate, limit int) string {
	if len(eps) == 0 {
		return "无"
	}
	n := len(eps)
	if limit > 0 && n > limit {
		n = limit
	}
	parts := make([]string, 0, n+1)
	for _, ep := range eps[:n] {
		parts = append(parts, episodeBrief(ep))
	}
	if len(eps) > n {
		parts = append(parts, fmt.Sprintf("…共%d集", len(eps)))
	}
	return strings.Join(parts, "; ")
}

// logRequest 记录原始请求参数与解析出的匹配条件，便于对照「原始文件名 -> 提取结果」。
func (s *Service) logRequest(ctx context.Context, req MatchRequest, pq ParsedQuery) {
	if s.log == nil || !s.log.Enabled(ctx, slog.LevelInfo) {
		return
	}
	mode := "自动匹配"
	bind := "无"
	if req.BindProvider != "" {
		mode = "指定源"
		bind = ProviderLabel(req.BindProvider)
		if req.BindTitle != "" {
			bind += fmt.Sprintf("《%s》", logTitle(req.BindTitle))
		}
		if req.BindYear > 0 {
			bind += fmt.Sprintf("/%d", req.BindYear)
		}
	}
	if req.BindEpisodeOffset != 0 {
		bind += fmt.Sprintf(" 集偏移=%+d", req.BindEpisodeOffset)
	}
	if req.EpisodeOverride > 0 {
		bind += fmt.Sprintf(" 指定集=%d", req.EpisodeOverride)
	}
	if req.BindOffsetSec != 0 {
		bind += fmt.Sprintf(" 时间偏移=%+.2fs", req.BindOffsetSec)
	}
	if req.MediaKey != "" {
		bind += fmt.Sprintf(" 媒体键=%q", clipText(req.MediaKey, 48))
	}
	s.log.InfoContext(ctx, fmt.Sprintf("[弹幕] 匹配请求 | 模式=%s | 标题=%q | 原始文件名=%q | 类型=%q | 年=%d | 季=%d | 集=%d | 片长=%.1fs | 强制=%t | 绑定=%s",
		mode, logTitle(req.Title), logFileName(req.FileName), req.MediaType, req.Year, req.Season, req.Episode, req.DurationSec, req.Force, bind))

	terms := searchTerms(pq)
	quoted := make([]string, len(terms))
	for i, term := range terms {
		quoted[i] = strconv.Quote(logTitle(term))
	}
	s.log.InfoContext(ctx, fmt.Sprintf("[弹幕] 解析结果 | 原始标题=%q | 原始文件名=%q | 原始片名=%q | 清洗标题=%q | 搜索词=%q | 搜索词列表=[%s] | 主标题=%q | 类型=%q | 年=%d | 季=%d | 集/期=%d | 绝对集=%d | 日期=%d | 期数=%d | 分段=%q | 版本=%q | 特别=%t | 软版本=%t | 手动集=%t | 片长=%.1fs | 动漫倾向=%s",
		logTitle(req.Title), logFileName(req.FileName), logTitle(pq.original), logTitle(pq.CleanTitle), logTitle(pq.SearchQuery), strings.Join(quoted, " "), logTitle(pq.NormCore), pq.MediaType, pq.Year, pq.Season, pq.Episode, pq.absolute, pq.edition.Date, pq.edition.Issue, pq.edition.Segment, pq.edition.Kind, pq.IsSpecial, pq.softKind, pq.manualEpisode, pq.DurationSec, queryAnimeAffinityLabel(pq)))
}

// logSearchRequest 记录本轮发往各来源的搜索关键词。
func (s *Service) logSearchRequest(ctx context.Context, term string, includeAnime bool) {
	if s.log == nil || !s.log.Enabled(ctx, slog.LevelInfo) {
		return
	}
	names := []string{"360影视"}
	for _, p := range s.providers {
		if _, extra := p.(animeSource); extra && !includeAnime {
			continue
		}
		names = append(names, ProviderLabel(p.Name()))
	}
	sort.Strings(names)
	s.log.InfoContext(ctx, fmt.Sprintf("[弹幕] 搜索请求 | 关键词=%q | 来源=[%s] | 含动漫源=%t",
		logField(term, 120), strings.Join(names, " "), includeAnime))
}

// logSearchReturns 记录各来源返回的原始候补与打分筛选后的结果。
func (s *Service) logSearchReturns(ctx context.Context, term string, raw, ranked []AnimeCandidate, rejects []candidateReject) {
	if s.log == nil || !s.log.Enabled(ctx, slog.LevelInfo) {
		return
	}
	kw := logField(term, 120)
	counts := make(map[string]int)
	for _, c := range raw {
		counts[sourceLogLabel(c)]++
	}
	stat := make([]string, 0, len(counts))
	for k, v := range counts {
		stat = append(stat, fmt.Sprintf("%s=%d", k, v))
	}
	sort.Strings(stat)
	statText := "无"
	if len(stat) > 0 {
		statText = strings.Join(stat, " ")
	}
	s.log.InfoContext(ctx, fmt.Sprintf("[弹幕] 搜索返回 | 关键词=%q | 候选=%d | 来源统计=[%s] | 候补=[%s]",
		kw, len(raw), statText, candidateListBrief(raw, false, 8)))
	s.log.InfoContext(ctx, fmt.Sprintf("[弹幕] 候选筛选 | 关键词=%q | 原始=%d | 有效=%d | 通过=[%s] | 拒绝=[%s]",
		kw, len(raw), len(ranked), candidateListBrief(ranked, true, 8), rejectListBrief(rejects, 8)))
}

func (s *Service) logCandidate(ctx context.Context, pq ParsedQuery, c AnimeCandidate, detail string) {
	if s.log == nil || !s.log.Enabled(ctx, slog.LevelInfo) {
		return
	}
	s.log.InfoContext(ctx, fmt.Sprintf("[弹幕] 来源诊断 | %s | %s | 作品=%q | 候选=(类型=%q,年=%d,季=%d,集数=%d) | 匹配分=%d | %s",
		logTitle(pq.CleanTitle), sourceLogLabel(c), logTitle(c.Title), normalizeMediaType(c.MediaType), c.Year, c.Season, c.EpisodeCount, c.Score, detail))
}

// On failed selection, show a bounded sample and count every edition rejection.
func (s *Service) logEpisodeMiss(ctx context.Context, pq ParsedQuery, c AnimeCandidate, eps []EpisodeCandidate) {
	if s.log == nil || !s.log.Enabled(ctx, slog.LevelInfo) {
		return
	}
	reasons := make(map[string]int)
	var relevant, other []string
	for _, ep := range eps {
		got, _ := candidateEdition(ep)
		reason := "episode_not_selected"
		if !pq.manualEpisode && (pq.MediaType == "variety" || pq.edition.Kind != "") {
			_, reason = editionScore(ep, pq)
			if reason == "" {
				reason = "eligible_or_tied"
			}
		}
		reasons[reason]++
		isRelevant := (pq.edition.Date != 0 && got.Date == pq.edition.Date) ||
			(pq.Episode > 0 && (got.Issue == pq.Episode || ep.EpisodeNum == pq.Episode))
		if (isRelevant && len(relevant) >= 8) || (!isRelevant && len(other) >= 4) {
			continue
		}
		detail := fmt.Sprintf("标题=%q 备选标题=%q 编号=%d 日期=%d 期=%d 分段=%q 版本=%q 片长=%ds 原因=%s",
			logTitle(ep.Title), logTitle(ep.alternateTitle), ep.EpisodeNum, got.Date, got.Issue, got.Segment, got.Kind, ep.DurationSec, reason)
		if isRelevant {
			relevant = append(relevant, detail)
		} else {
			other = append(other, detail)
		}
	}
	s.logCandidate(ctx, pq, c, fmt.Sprintf("分集匹配失败 | 分集=%d | 原因统计=%v | 样本=%s", len(eps), reasons, strings.Join(append(relevant, other...), "; ")))
}

func (s *Service) logStage(ctx context.Context, provider, stage string, start time.Time, count int, err error) {
	if s.log == nil || errors.Is(ctx.Err(), context.Canceled) || errors.Is(err, context.Canceled) {
		return
	}
	level, status := slog.LevelDebug, "完成"
	if err != nil {
		var netErr net.Error
		switch {
		case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
			level, status = slog.LevelWarn, "超时"
		default:
			status = "失败"
		}
	}
	if s.log.Enabled(ctx, level) {
		s.log.Log(ctx, level, fmt.Sprintf("[弹幕] %s %s%s | 数量=%d | %dms",
			ProviderLabel(provider), stage, status, count, time.Since(start).Milliseconds()))
	}
}

func (s *Service) logMatch(ctx context.Context, pq ParsedQuery, req MatchRequest, resp *MatchResponse, start time.Time) {
	if s.log == nil || errors.Is(ctx.Err(), context.Canceled) {
		return
	}
	mode := "自动匹配"
	if req.BindProvider != "" && req.BindExternalID != "" {
		mode = "指定源"
	}
	level, status, detail := slog.LevelInfo, "加载成功", ""
	if resp == nil {
		level, status = slog.LevelWarn, "加载失败"
	} else {
		if resp.cacheTier != "" {
			detail += " | " + resp.cacheTier + "缓存命中"
		}
		if resp.Matched {
			detail += fmt.Sprintf(" | %s | 源作品=%q | 源分集=%q | 源集数=%d",
				ProviderLabel(resp.Meta.Provider), logTitle(resp.Meta.Title), logTitle(resp.Meta.EpisodeTitle), resp.Meta.EpisodeNum)
			if len(resp.Meta.Sources) > 1 {
				parts := make([]string, len(resp.Meta.Sources))
				for i, src := range resp.Meta.Sources {
					label := src.ProviderLabel
					if label == "" {
						label = ProviderLabel(src.Provider)
					}
					parts[i] = fmt.Sprintf("%s=%d条", label, src.Count)
				}
				detail += fmt.Sprintf(" | 合并来源=[%s]", strings.Join(parts, " "))
			}
			if !resp.Meta.Cached {
				detail += fmt.Sprintf(" | 原始=%d | 清洗后=%d", resp.rawCount, len(resp.Items))
			} else {
				detail += fmt.Sprintf(" | 条数=%d", len(resp.Items))
			}
			if req.BindProvider == "" {
				detail += fmt.Sprintf(" | 匹配分=%d", resp.Meta.Confidence)
			}
		} else {
			switch resp.EmptyKind {
			case "no_match":
				status = "未匹配到作品"
			case "no_data":
				status = "暂无有效弹幕"
			default:
				status = "加载失败"
				if !resp.Meta.Cached {
					level = slog.LevelWarn
				}
			}
			if s.provider(req.BindProvider) != nil {
				detail += " | " + ProviderLabel(req.BindProvider)
			}
		}
	}
	if req.EpisodeOverride > 0 || req.BindEpisodeOffset != 0 || req.BindOffsetSec != 0 {
		detail += fmt.Sprintf(" | 校准集数=%d", pq.Episode)
		if req.BindEpisodeOffset != 0 {
			detail += fmt.Sprintf(" | 集偏移=%+d", req.BindEpisodeOffset)
		}
		if req.BindOffsetSec != 0 {
			detail += fmt.Sprintf(" | 时间偏移=%+.2fs", req.BindOffsetSec)
		}
	}
	if req.FileName != "" {
		detail = fmt.Sprintf(" | 文件名=%q", logFileName(req.FileName)) + detail
	}
	title := logTitle(firstNonEmpty(pq.CleanTitle, req.BindTitle))
	if pq.Season > 0 {
		title += fmt.Sprintf(" S%d", pq.Season)
	}
	if pq.Episode > 0 {
		title += fmt.Sprintf(" E%d", pq.Episode)
	}
	s.log.Log(ctx, level, fmt.Sprintf("[弹幕] %s%s | %s%s | %dms",
		mode, status, title, detail, time.Since(start).Milliseconds()))
}

func (s *Service) listEpisodes(ctx context.Context, p Provider, c AnimeCandidate) ([]EpisodeCandidate, error) {
	start := time.Now()
	src := c.Provider
	if src == "" {
		src = p.Name()
	}
	reqCtx := withDanmakuSource(ctx, src)
	eps, err := p.ListEpisodes(reqCtx, c)
	s.logStage(ctx, src, "查询分集", start, len(eps), err)
	return eps, err
}

func (s *Service) fetchComments(ctx context.Context, p Provider, ep EpisodeCandidate) ([]Comment, error) {
	start := time.Now()
	reqCtx := withDanmakuSource(ctx, p.Name())
	raw, err := p.FetchComments(reqCtx, ep)
	s.logStage(ctx, p.Name(), "拉取弹幕", start, len(raw), err)
	return raw, err
}
