package danmaku

import (
	"context"
	"fmt"
	"math"
	"time"
)

type matchOutcome struct {
	rawCount, quality int
	cand AnimeCandidate
	ep, next EpisodeCandidate
	items []Comment
	stats QualityStats
}

func (r *matchOutcome) rank() int {
	return 7*r.cand.Score + 3*r.quality
}

func (s *Service) evaluateSource(ctx context.Context, series string, pq ParsedQuery, c AnimeCandidate) *matchOutcome {
	p, ok := s.providers[c.Provider]
	if !ok {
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
		go func() { results <- s.evaluateSource(work, series, pq, c) }()
	}
	var best *matchOutcome
	var grace <-chan time.Time
	for range batch {
		select {
		case <-work.Done():
			if ctx.Err() != nil {
				return nil
			}
			return best
		case <-grace:
			if ctx.Err() != nil {
				return nil
			}
			return best
		case r := <-results:
			if r == nil {
				continue
			}
			if best == nil || r.rank() > best.rank() || (r.rank() == best.rank() && r.stats.Count > best.stats.Count) {
				best = r
			}
			// Wait briefly for competing streams rather than returning on title confidence alone.
			if grace == nil && best.cand.Score >= 80 && best.quality >= 60 {
				timer := time.NewTimer(650*time.Millisecond)
				defer timer.Stop()
				grace = timer.C
			}
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	return best
}
