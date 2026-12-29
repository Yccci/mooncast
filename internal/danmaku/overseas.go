package danmaku

import (
	"context"
	"fmt"
	"strings"
	"time"
)

const (
	// trackSettleWindow 一条链路已得到强结果后，等待另一条链路收尾的最长时间（用于同批多源合并）。
	trackSettleWindow = 700 * time.Millisecond
	// trackWeakSettleWindow 已得到可用但非强结果时多等一会儿，给另一条链路产出更优结果的机会。
	trackWeakSettleWindow = 1500 * time.Millisecond
	overseasBridgeTimeout = 2500 * time.Millisecond
	overseasSearchTimeout = 3500 * time.Millisecond
	overseasWorkTimeout   = 15000 * time.Millisecond
)

type matchTrackResult struct {
	outcome *matchOutcome
	had     bool
}

// strongOutcome 与 matchSearchTerms 的提前返回条件一致：匹配分 >= 80 且质量分 >= 55。
func strongOutcome(o *matchOutcome) bool {
	return o != nil && o.cand.Score >= 80 && o.quality >= 55
}

// matchTracks 并行执行国内源与海外源两条检索链路。
// 任意一条先产出强结果时只再等另一条 trackSettleWindow：另一条明显更慢就先用已有结果，
// 避免为不相关的来源多等数秒；两条都命中时按多源合并设置合并或取排名高者。
func (s *Service) matchTracks(ctx context.Context, series string, pq ParsedQuery, req MatchRequest) (*matchOutcome, bool) {
	domCh := make(chan matchTrackResult, 1)
	go func() {
		w, had := s.matchSearchTerms(ctx, series, pq, s.searchAllRaw)
		domCh <- matchTrackResult{outcome: w, had: had}
	}()
	ovCh := make(chan matchTrackResult, 1)
	go func() {
		w, had := s.matchOverseas(ctx, series, pq, req)
		ovCh <- matchTrackResult{outcome: w, had: had}
	}()

	var domRes, ovRes *matchTrackResult
	var settle <-chan time.Time
	var settleTimer *time.Timer
	defer func() {
		if settleTimer != nil {
			settleTimer.Stop()
		}
	}()
	startSettle := func(res matchTrackResult) {
		if settle != nil || res.outcome == nil {
			return
		}
		wait := trackSettleWindow
		if !strongOutcome(res.outcome) {
			wait = trackWeakSettleWindow
		}
		settleTimer = time.NewTimer(wait)
		settle = settleTimer.C
	}
	for domCh != nil || ovCh != nil {
		select {
		case <-ctx.Done():
			domCh, ovCh = nil, nil
		case <-settle:
			domCh, ovCh = nil, nil
		case res := <-domCh:
			domCh = nil
			r := res
			domRes = &r
			startSettle(res)
		case res := <-ovCh:
			ovCh = nil
			r := res
			ovRes = &r
			startSettle(res)
		}
	}

	had := false
	var outcomes []*matchOutcome
	if domRes != nil {
		had = had || domRes.had
		if domRes.outcome != nil {
			outcomes = append(outcomes, domRes.outcome)
		}
	}
	if ovRes != nil {
		had = had || ovRes.had
		if ovRes.outcome != nil {
			outcomes = append(outcomes, ovRes.outcome)
		}
	}
	if len(outcomes) == 0 {
		return nil, had
	}
	if len(outcomes) == 1 {
		return outcomes[0], had
	}
	if s.mergeEnabled() {
		if merged := s.combineOutcomes(ctx, pq, outcomes); merged != nil {
			return merged, had
		}
	}
	best := outcomes[0]
	for _, o := range outcomes[1:] {
		if o.rank() > best.rank() {
			best = o
		}
	}
	return best, had
}

// matchOverseas 执行海外源链路：标题桥解析多语言别名 → 并行检索海外源 → 候选校验 → 竞速拉取。
func (s *Service) matchOverseas(ctx context.Context, series string, pq ParsedQuery, req MatchRequest) (*matchOutcome, bool) {
	if len(s.overseas) == 0 {
		return nil, false
	}
	work, cancel := context.WithTimeout(ctx, overseasWorkTimeout)
	defer cancel()
	start := time.Now()

	names := s.bridgeTitlesWithTimeout(work, pq, req)
	if len(names) > 0 {
		pq.AltTitles = mergeUniqueTitles(pq.AltTitles, names)
	}
	terms := overseasSearchTerms(pq, names)
	if len(terms) == 0 {
		return nil, false
	}
	if s.log != nil && ctx.Err() == nil {
		s.log.Info(fmt.Sprintf("[弹幕] 海外检索 | %s | 标题桥=[%s] | 搜索词=[%s]",
			logTitle(pq.CleanTitle), quotedTitleList(names, 8), quotedTitleList(terms, 4)))
	}

	searchCtx, searchCancel := context.WithTimeout(work, overseasSearchTimeout)
	raw := s.searchOverseasRaw(searchCtx, terms)
	searchCancel()
	ranked, rejects := s.filterAndRankCandidates(pq, raw)
	if s.log != nil && ctx.Err() == nil {
		s.logSearchReturns(work, strings.Join(terms, "/"), raw, ranked, rejects)
	}
	if len(ranked) == 0 {
		if s.log != nil && ctx.Err() == nil {
			s.log.Info(fmt.Sprintf("[弹幕] 海外检索完成 | %s | 有效候选=0 | %dms", logTitle(pq.CleanTitle), time.Since(start).Milliseconds()))
		}
		return nil, false
	}

	var winner *matchOutcome
	top := pickTopCandidates(ranked, 4)
	for len(top) > 0 && work.Err() == nil {
		n := min(3, len(top))
		candidate := s.raceSources(work, series, pq, top[:n])
		if candidate != nil && (winner == nil || candidate.rank() > winner.rank()) {
			winner = candidate
		}
		if strongOutcome(winner) {
			break
		}
		top = top[n:]
	}
	if s.log != nil && ctx.Err() == nil {
		s.log.Info(fmt.Sprintf("[弹幕] 海外检索完成 | %s | 有效候选=%d | 命中=%t | %dms",
			logTitle(pq.CleanTitle), len(ranked), winner != nil, time.Since(start).Milliseconds()))
	}
	return winner, true
}

func (s *Service) bridgeTitlesWithTimeout(ctx context.Context, pq ParsedQuery, req MatchRequest) []string {
	if s.bridge == nil {
		return nil
	}
	bridgeCtx, cancel := context.WithTimeout(ctx, overseasBridgeTimeout)
	defer cancel()
	return s.resolveBridgeTitles(bridgeCtx, pq, req)
}

// searchOverseasRaw 用多个检索词并行搜索全部海外源并合并候选。
func (s *Service) searchOverseasRaw(ctx context.Context, terms []string) []AnimeCandidate {
	if len(s.overseas) == 0 || len(terms) == 0 {
		return nil
	}
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	type searchJob struct {
		provider Provider
		term     string
	}
	jobs := make([]searchJob, 0, len(s.overseas)*len(terms))
	for _, p := range s.overseas {
		for _, term := range terms {
			jobs = append(jobs, searchJob{provider: p, term: term})
		}
	}
	results := make(chan []AnimeCandidate, len(jobs))
	for _, job := range jobs {
		job := job
		go func() {
			results <- s.searchSource(work, job.provider.Name(), job.term, job.provider.Search)
		}()
	}
	var all []AnimeCandidate
	for range jobs {
		select {
		case <-ctx.Done():
			return all
		case rows := <-results:
			all = append(all, rows...)
		}
	}
	return all
}

func quotedTitleList(titles []string, limit int) string {
	if len(titles) == 0 {
		return ""
	}
	n := len(titles)
	if limit > 0 && n > limit {
		n = limit
	}
	parts := make([]string, 0, n)
	for _, t := range titles[:n] {
		parts = append(parts, fmt.Sprintf("%q", logTitle(t)))
	}
	return strings.Join(parts, " ")
}
