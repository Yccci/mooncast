package danmaku

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// trackSettleWindow 已拿到强结果后，停等仍在评估中的其他候选的最长时间（用于多源合并）。
	trackSettleWindow = 700 * time.Millisecond
	// trackWeakSettleWindow 已拿到可用但非强结果时多等一会儿，给并行评估的其他候选产出更优结果的机会。
	trackWeakSettleWindow = 1500 * time.Millisecond
	overseasBridgeTimeout = 2500 * time.Millisecond
	streamWorkTimeout     = 15000 * time.Millisecond
	streamEvalWorkers     = 4
	streamMaxEvaluations  = 12
	streamPerBatchLimit   = 6
)

// streamBatch 是单个搜索源（单个检索词）返回的一批原始候选。
type streamBatch struct {
	term     string
	provider string
	rows     []AnimeCandidate
}

type streamEvalResult struct {
	outcome *matchOutcome
}

// strongOutcome 与提前收敛条件一致：匹配分 >= 80 且质量分 >= 55。
func strongOutcome(o *matchOutcome) bool {
	return o != nil && o.cand.Score >= 80 && o.quality >= 55
}

// matchTracks 以流式方式统一调度国内源、动漫源与海外源：
// 各源搜索并行发起，任何源一返回候选就立刻评分并评估（查询分集 + 拉取弹幕），
// 慢源只会错过收尾窗口，不会阻塞快源候选的评估；
// 首个可用结果出现后仅保留短收尾窗口（强结果 700ms / 普通结果 1500ms），
// 所有来源与评估都结束时立即返回，最后按多源合并设置合并或取排名最高者。
func (s *Service) matchTracks(ctx context.Context, series string, pq ParsedQuery, req MatchRequest) (*matchOutcome, bool) {
	work, cancel := context.WithTimeout(ctx, streamWorkTimeout)
	defer cancel()

	batchCh := make(chan streamBatch, 64)
	emit := func(b streamBatch) {
		select {
		case batchCh <- b:
		case <-work.Done():
		}
	}

	var strongFound atomic.Bool
	var producers sync.WaitGroup
	producers.Add(1)
	go func() {
		defer producers.Done()
		s.streamDomesticCandidates(work, pq, emit, strongFound.Load)
	}()
	if len(s.overseas) > 0 {
		producers.Add(1)
		go func() {
			defer producers.Done()
			s.streamOverseasCandidates(work, pq, req, emit)
		}()
	}
	go func() {
		producers.Wait()
		close(batchCh)
	}()

	jobCh := make(chan AnimeCandidate, streamMaxEvaluations)
	resultCh := make(chan streamEvalResult, streamMaxEvaluations+8)
	for range streamEvalWorkers {
		go func() {
			for {
				select {
				case <-work.Done():
					return
				case c, ok := <-jobCh:
					if !ok {
						return
					}
					out := s.evaluateSource(work, series, pq, c)
					select {
					case resultCh <- streamEvalResult{outcome: out}:
					case <-work.Done():
						return
					}
				}
			}
		}()
	}

	seen := make(map[string]bool)
	enqueued, inFlight := 0, 0
	producersDone := false
	had := false
	var outcomes []*matchOutcome
	var settle <-chan time.Time
	var settleTimer *time.Timer
	defer func() {
		if settleTimer != nil {
			settleTimer.Stop()
		}
	}()
	startSettle := func(o *matchOutcome) {
		if settle != nil || o == nil {
			return
		}
		wait := trackWeakSettleWindow
		if strongOutcome(o) {
			wait = trackSettleWindow
			strongFound.Store(true)
		}
		settleTimer = time.NewTimer(wait)
		settle = settleTimer.C
	}

	handleBatch := func(b streamBatch) {
		if len(b.rows) == 0 {
			return
		}
		ranked, rejects := s.filterAndRankCandidates(pq, b.rows)
		if len(ranked) > 0 {
			had = true
		}
		if s.log != nil {
			s.logSearchReturns(work, b.term, b.rows, ranked, rejects)
		}
		fresh := make([]AnimeCandidate, 0, len(ranked))
		for _, c := range ranked {
			key := c.Provider + "|" + c.ExternalID
			if seen[key] {
				continue
			}
			seen[key] = true
			fresh = append(fresh, c)
		}
		if len(fresh) == 0 {
			return
		}
		// 每个来源批次优先评估得分最高的若干候选，控制并发评估总量。
		for _, c := range pickTopCandidates(fresh, streamPerBatchLimit) {
			if enqueued >= streamMaxEvaluations {
				break
			}
			enqueued++
			inFlight++
			select {
			case jobCh <- c:
			case <-work.Done():
				inFlight--
				enqueued--
				return
			}
		}
	}

loop:
	for {
		if producersDone && inFlight == 0 {
			break
		}
		select {
		case <-ctx.Done():
			return nil, had
		case <-settle:
			break loop
		case b, ok := <-batchCh:
			if !ok {
				producersDone = true
				batchCh = nil
				continue
			}
			handleBatch(b)
		case r := <-resultCh:
			inFlight--
			if r.outcome != nil {
				outcomes = append(outcomes, r.outcome)
				startSettle(r.outcome)
			}
		}
	}

	if ctx.Err() != nil {
		return nil, had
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
		if o.rank() > best.rank() || (o.rank() == best.rank() && o.stats.Count > best.stats.Count) {
			best = o
		}
	}
	return best, had
}

// streamDomesticCandidates 流式执行国内源/动漫源/360 搜索：检索词按回退顺序执行，
// 同一检索词下各来源并行，返回即投递，不等待其余来源。
func (s *Service) streamDomesticCandidates(ctx context.Context, pq ParsedQuery, emit func(streamBatch), resolvedStrong func() bool) {
	for _, term := range searchTerms(pq) {
		if ctx.Err() != nil {
			return
		}
		s.logSearchRequest(ctx, term, true)
		var wg sync.WaitGroup
		launch := func(name string, search func(context.Context, string) ([]AnimeCandidate, error)) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				rows := s.searchSource(ctx, name, term, search)
				emit(streamBatch{term: term, provider: name, rows: rows})
			}()
		}
		if s.hc != nil {
			launch("kan360", func(w context.Context, t string) ([]AnimeCandidate, error) {
				return SearchKan360(w, s.hc, t)
			})
		}
		for _, p := range s.providers {
			provider := p
			launch(provider.Name(), provider.Search)
		}
		wg.Wait()
		if resolvedStrong != nil && resolvedStrong() {
			return
		}
	}
}

// streamOverseasCandidates 流式执行海外源链路：标题桥解析多语言别名后，各海外源 × 检索词并行搜索，
// 每批结果返回即投递。
func (s *Service) streamOverseasCandidates(ctx context.Context, pq ParsedQuery, req MatchRequest, emit func(streamBatch)) {
	start := time.Now()
	names := s.bridgeTitlesWithTimeout(ctx, pq, req)
	if ctx.Err() != nil {
		return
	}
	if len(names) > 0 {
		pq.AltTitles = mergeUniqueTitles(pq.AltTitles, names)
	}
	terms := overseasSearchTerms(pq, names)
	if len(terms) == 0 {
		return
	}
	if s.log != nil && ctx.Err() == nil {
		s.log.Info(fmt.Sprintf("[弹幕] 海外检索 | %s | 标题桥=[%s] | 搜索词=[%s]",
			logTitle(pq.CleanTitle), quotedTitleList(names, 8), quotedTitleList(terms, 4)))
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	total := 0
	for _, p := range s.overseas {
		for _, term := range terms {
			provider, term := p, term
			wg.Add(1)
			go func() {
				defer wg.Done()
				rows := s.searchSource(ctx, provider.Name(), term, provider.Search)
				if len(rows) > 0 {
					mu.Lock()
					total += len(rows)
					mu.Unlock()
				}
				emit(streamBatch{term: term, provider: provider.Name(), rows: rows})
			}()
		}
	}
	wg.Wait()
	if s.log != nil && ctx.Err() == nil {
		s.log.Info(fmt.Sprintf("[弹幕] 海外检索完成 | %s | 候选=%d | %dms",
			logTitle(pq.CleanTitle), total, time.Since(start).Milliseconds()))
	}
}

func (s *Service) bridgeTitlesWithTimeout(ctx context.Context, pq ParsedQuery, req MatchRequest) []string {
	if s.bridge == nil {
		return nil
	}
	bridgeCtx, cancel := context.WithTimeout(ctx, overseasBridgeTimeout)
	defer cancel()
	return s.resolveBridgeTitles(bridgeCtx, pq, req)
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

// searchOverseasRaw 用多个检索词并行搜索全部海外源并合并候选（供手动「换弹幕」搜索使用）。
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
