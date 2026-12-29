package danmaku

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

const (
	// mergeSettleWindow 是已有来源命中后，等待同批其他来源返回的最长时间。
	mergeSettleWindow    = 1500 * time.Millisecond
	maxMergeSources      = 3
	mergeDuplicateWindow = 1.5
	minMergedQuality     = 45
)

type matchOutcome struct {
	rawCount, quality int
	cand              AnimeCandidate
	ep, next          EpisodeCandidate
	items             []Comment
	stats             QualityStats
	sources           []MatchSource
}

func (r *matchOutcome) rank() int {
	return 7*r.cand.Score + 3*r.quality
}

func (s *Service) evaluateSource(ctx context.Context, series string, pq ParsedQuery, c AnimeCandidate) *matchOutcome {
	p := s.provider(c.Provider)
	if p == nil {
		s.logCandidate(ctx, pq, c, "拒绝=provider_missing")
		return nil
	}
	start := time.Now()
	eps, err := s.listEpisodes(ctx, p, c)
	if err != nil || ctx.Err() != nil {
		s.logCandidate(ctx, pq, c, fmt.Sprintf("拒绝=episode_list_failed_or_cancelled | %dms", time.Since(start).Milliseconds()))
		return nil
	}
	if len(eps) == 0 {
		s.logCandidate(ctx, pq, c, "拒绝=no_episodes")
		return nil
	}
	target := episodeQuery(pq, c)
	ep, ok := PickTargetEpisode(eps, target)
	if !ok {
		s.logEpisodeMiss(ctx, target, c, eps)
		return nil
	}
	s.logCandidate(ctx, target, c, fmt.Sprintf("分集命中 | 分集=%d | 标题=%q | 备选标题=%q | 编号=%d | 上游片长=%ds | 本地片长=%.0fs",
		len(eps), logTitle(ep.Title), logTitle(ep.alternateTitle), ep.EpisodeNum, ep.DurationSec, pq.DurationSec))
	platform := ep.DurationSec
	if platform > 0 && pq.DurationSec > 0 {
		diff := math.Abs(float64(platform)-pq.DurationSec)
		if diff > math.Max(90, pq.DurationSec*0.2) {
			s.logCandidate(ctx, pq, c, fmt.Sprintf("拒绝=duration_mismatch | 差值=%.0fs | 容差=%.0fs", diff, math.Max(90, pq.DurationSec*0.2)))
			return nil
		}
		c.Score = (85*c.Score + 15*max(0, 100-int(400*diff/pq.DurationSec))) / 100
	} else if platform <= 0 {
		ep.DurationSec = int(pq.DurationSec)
	}
	key := warmKey(series, c, ep)
	raw := s.scheduler.takeWarm(key)
	if len(raw) == 0 {
		raw, err = s.fetchComments(ctx, p, ep)
	}
	if err != nil || ctx.Err() != nil {
		s.logCandidate(ctx, pq, c, "拒绝=comment_fetch_failed_or_cancelled")
		return nil
	}
	items := cleanEpisode(raw, 0, preferredDuration(pq.DurationSec, platform))
	stats, valid, reason := ValidateCommentStream(items, pq, pq.DurationSec)
	s.logCandidate(ctx, pq, c, fmt.Sprintf("弹幕校验 | 原始=%d | 清洗后=%d | 覆盖=%.2f | 集中度=%.2f | P95=%.0fs | 通过=%t | 原因=%s",
		len(raw), len(items), stats.Cover, stats.PeakShare, stats.P95Time, valid, reason))
	if !valid {
		return nil
	}
	out := &matchOutcome{rawCount: len(raw), cand: c, ep: ep, items: items, stats: stats,
		quality: streamQuality(stats, len(raw), pq.DurationSec, platform)}
	if target.Episode > 0 && (pq.MediaType == "anime" || pq.MediaType == "tv") {
		for _, next := range eps {
			if next.EpisodeNum == target.Episode+1 && next.EpisodeID != ep.EpisodeID &&
				!containsJunkKeyword(next.Title) && parseEdition(next.Title).Kind == "" {
				out.next = next
				break
			}
		}
	}
	return out
}

func (s *Service) raceSources(ctx context.Context, series string, pq ParsedQuery, batch []AnimeCandidate) *matchOutcome {
	if ctx.Err() != nil || len(batch) == 0 {
		return nil
	}
	work, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	results := make(chan *matchOutcome, len(batch))
	for _, c := range batch {
		c := c
		go func() { results <- s.evaluateSource(work, series, pq, c) }()
	}
	merge := s.mergeEnabled() && len(batch) > 1
	var outcomes []*matchOutcome
	var best *matchOutcome
	var settle <-chan time.Time
	var settleTimer *time.Timer
	defer func() {
		if settleTimer != nil {
			settleTimer.Stop()
		}
	}()
	for remaining := len(batch); remaining > 0; remaining-- {
		select {
		case <-ctx.Done():
			return nil
		case <-work.Done():
			remaining = 0
		case <-settle:
			remaining = 0
		case r := <-results:
			if r == nil {
				continue
			}
			outcomes = append(outcomes, r)
			if best == nil || r.rank() > best.rank() || (r.rank() == best.rank() && r.stats.Count > best.stats.Count) {
				best = r
			}
			if settle == nil {
				wait := 650 * time.Millisecond
				ready := best.cand.Score >= 80 && best.quality >= 60
				if merge {
					// 合并模式下给同批其他来源留出返回窗口，避免只拿到最快的一个源。
					wait = mergeSettleWindow
					ready = best.cand.Score >= 70
				}
				if ready {
					settleTimer = time.NewTimer(wait)
					settle = settleTimer.C
				}
			}
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	if len(outcomes) == 0 {
		return nil
	}
	if !merge {
		return best
	}
	return s.combineOutcomes(ctx, pq, outcomes)
}

// combineOutcomes 将同一批竞速中通过校验的多个来源合并为一个结果。
// 主来源取排名最高的来源，其余来源按质量门槛筛选；条目按时间归并并去除跨源重复弹幕。
func (s *Service) combineOutcomes(ctx context.Context, pq ParsedQuery, outcomes []*matchOutcome) *matchOutcome {
	sort.SliceStable(outcomes, func(i, j int) bool {
		if outcomes[i].rank() != outcomes[j].rank() {
			return outcomes[i].rank() > outcomes[j].rank()
		}
		if outcomes[i].stats.Count != outcomes[j].stats.Count {
			return outcomes[i].stats.Count > outcomes[j].stats.Count
		}
		return outcomes[i].cand.Provider+"|"+outcomes[i].cand.ExternalID < outcomes[j].cand.Provider+"|"+outcomes[j].cand.ExternalID
	})
	primary := outcomes[0]
	if len(outcomes) == 1 {
		return primary
	}
	included := make([]*matchOutcome, 0, min(len(outcomes), maxMergeSources))
	included = append(included, primary)
	// 同一平台的不同候选（如 360 聚合与原生直搜）视为同一来源，避免重复合并同一平台的弹幕。
	seen := map[string]bool{primary.cand.Provider: true}
	for _, o := range outcomes[1:] {
		if len(included) >= maxMergeSources {
			break
		}
		if o == nil || o.quality < minMergedQuality || o.cand.Score < 70 {
			continue
		}
		if seen[o.cand.Provider] {
			continue
		}
		seen[o.cand.Provider] = true
		included = append(included, o)
	}
	if len(included) == 1 {
		return primary
	}
	budgetDur := preferredDuration(pq.DurationSec, primary.ep.DurationSec)
	mergedItems, counts := mergeOutcomeItems(included, budgetDur)
	if len(mergedItems) == 0 {
		return primary
	}
	stats := ComputeQualityStats(mergedItems, pq.DurationSec)
	rawTotal, beforeTotal := 0, 0
	for _, o := range included {
		rawTotal += o.rawCount
		beforeTotal += len(o.items)
	}
	merged := *primary
	merged.rawCount = rawTotal
	merged.items = mergedItems
	merged.stats = stats
	merged.quality = streamQuality(stats, rawTotal, pq.DurationSec, primary.ep.DurationSec)
	merged.sources = nil
	for i, o := range included {
		if counts[i] <= 0 {
			continue
		}
		merged.sources = append(merged.sources, MatchSource{
			Provider:      o.cand.Provider,
			ProviderLabel: ProviderLabel(o.cand.Provider),
			ExternalID:    o.cand.ExternalID,
			Title:         o.cand.Title,
			EpisodeNum:    o.ep.EpisodeNum,
			EpisodeTitle:  o.ep.Title,
			Count:         counts[i],
		})
	}
	if len(merged.sources) < 2 {
		return primary
	}
	if s.log != nil && ctx != nil && ctx.Err() == nil {
		parts := make([]string, len(merged.sources))
		for i, src := range merged.sources {
			parts[i] = fmt.Sprintf("%s=%d条", src.ProviderLabel, src.Count)
		}
		s.log.InfoContext(ctx, fmt.Sprintf("[弹幕] 多源合并 | %s | 主来源=%s | 来源=[%s] | 合并前=%d条 | 合并后=%d条 | 质量分=%d",
			logTitle(primary.cand.Title), ProviderLabel(primary.cand.Provider), strings.Join(parts, " "), beforeTotal, len(mergedItems), merged.quality))
	}
	return &merged
}

// mergeOutcomeItems 合并多个来源已清洗的弹幕：先按时间归并，再剔除跨源重复（同文案且在 1.5 秒窗口内），
// 最后复跑标准清洗与抽样，保证结果有序且不超过单集预算。
func mergeOutcomeItems(included []*matchOutcome, duration float64) ([]Comment, []int) {
	type taggedComment struct {
		comment Comment
		src     int
	}
	total := 0
	for _, o := range included {
		total += len(o.items)
	}
	all := make([]taggedComment, 0, total)
	for src, o := range included {
		for _, c := range o.items {
			all = append(all, taggedComment{comment: c, src: src})
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].comment.TimeSec != all[j].comment.TimeSec {
			return all[i].comment.TimeSec < all[j].comment.TimeSec
		}
		if all[i].src != all[j].src {
			return all[i].src < all[j].src
		}
		return all[i].comment.Like > all[j].comment.Like
	})
	type sourceSeen struct {
		src int
		at  float64
	}
	seen := make(map[string][]sourceSeen, len(all))
	kept := make([]Comment, 0, len(all))
	counts := make([]int, len(included))
	for _, entry := range all {
		key := strings.ToLower(strings.TrimSpace(entry.comment.Text))
		duplicate := false
		for _, prev := range seen[key] {
			if prev.src != entry.src && math.Abs(prev.at-entry.comment.TimeSec) <= mergeDuplicateWindow {
				duplicate = true
				break
			}
		}
		if duplicate {
			continue
		}
		updated := false
		for i := range seen[key] {
			if seen[key][i].src == entry.src {
				seen[key][i].at = entry.comment.TimeSec
				updated = true
				break
			}
		}
		if !updated {
			seen[key] = append(seen[key], sourceSeen{src: entry.src, at: entry.comment.TimeSec})
		}
		kept = append(kept, entry.comment)
		counts[entry.src]++
	}
	if len(kept) == 0 {
		return []Comment{}, counts
	}
	return cleanEpisode(kept, 0, duration), counts
}
