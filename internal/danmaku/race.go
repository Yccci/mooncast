package danmaku

import (
	"context"
	"fmt"
	"log/slog"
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
		return nil
	}
	eps, err := s.listEpisodes(ctx, p, c)
	if err != nil || ctx.Err() != nil {
		return nil
	}
	target := episodeQuery(pq, c)
	ep, ok := PickTargetEpisode(eps, target)
	if !ok {
		return nil
	}
	platform := ep.DurationSec
	if platform > 0 && pq.DurationSec > 0 {
		diff := math.Abs(float64(platform)-pq.DurationSec)
		if diff > math.Max(90, pq.DurationSec*0.2) {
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
		return nil
	}
	items := cleanEpisode(raw, 0, preferredDuration(pq.DurationSec, platform))
	stats, valid, reason := ValidateCommentStream(items, pq, pq.DurationSec)
	if s.log != nil && s.log.Enabled(ctx, slog.LevelDebug) {
		s.log.Debug(fmt.Sprintf("[弹幕] %s 校验 | 原始=%d | 清洗后=%d | 通过=%t | 原因=%s",
			p.DisplayName(), len(raw), len(items), valid, reason))
	}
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
