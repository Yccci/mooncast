package danmaku

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"mooncast/internal/httpx"
)

type epListCacheEntry struct {
	items     []EpisodeCandidate
	expiresAt time.Time
}

// Service 是月映纯 Go 内置零配置弹幕引擎总调度器。
type Service struct {
	hc        *http.Client
	log       *slog.Logger
	cache     *Cache
	providers map[string]Provider
	sf        singleflight.Group

	epCacheMu sync.RWMutex
	epCache   map[string]epListCacheEntry
}

func NewService(dataDir string, log *slog.Logger) *Service {
	hc := httpx.NewClient(httpx.ClientOptions{Timeout: 8 * time.Second})
	provs := map[string]Provider{
		"tencent":  newTencentProvider(hc),
		"iqiyi":    newIqiyiProvider(hc),
		"bilibili": newBilibiliProvider(hc),
		"mango":    newMangoProvider(hc),
		"youku":    newYoukuProvider(hc),
		"animeko":  animeSource{hc: hc, name: "animeko"},
		"bahamut":  animeSource{hc: hc, name: "bahamut"},
	}
	return &Service{
		hc:        hc,
		log:       log,
		cache:     NewCache(dataDir, log),
		providers: provs,
		epCache:   make(map[string]epListCacheEntry, 32),
	}
}

func preferredDuration(player float64, platform int) float64 {
	if player > 0 && player <= 86400 {
		return player
	}
	return float64(platform)
}

func matchCacheKey(pq ParsedQuery, req MatchRequest) string {
	if req.BindProvider != "" && req.BindExternalID != "" {
		return fmt.Sprintf("density2|bind|%s|%s|ep=%d|duration=%d", req.BindProvider, req.BindExternalID, pq.Episode, int(req.DurationSec))
	}
	// 首次加载可能还未拿到时长，不能复用未经时长校验的匹配。
	return fmt.Sprintf("density2|auto|%s|%s|y=%d|s=%d|e=%d|duration=%d|special=%t", pq.NormCore, pq.MediaType, pq.Year, pq.Season, pq.Episode, int(req.DurationSec), pq.IsSpecial)
}

// Match 执行自动匹配或手选绑定拉取（内置 3 级缓存 + singleflight + 多源并发竞速 + 四重防错配校验）。
func (s *Service) Match(ctx context.Context, req MatchRequest) (result *MatchResponse, matchErr error) {
	t0 := time.Now()
	pq := ParseMatchQuery(req)
	defer func() { s.logMatch(ctx, pq, req, result, t0) }()
	if pq.CleanTitle == "" && (req.BindProvider == "" || req.BindExternalID == "") {
		return &MatchResponse{
			Matched:     false,
			EmptyKind:   "no_match",
			EmptyReason: "缺少有效片名，无法自动匹配弹幕",
			Items:       []Comment{},
		}, nil
	}

	cKey := matchCacheKey(pq, req)
	if !req.Force {
		if cached, ok := s.cache.Get(cKey); ok {
			cached.Meta.OffsetSec = req.BindOffsetSec
			cached.Meta.ElapsedMs = time.Since(t0).Milliseconds()
			return cached, nil
		}
	}

	val, err, _ := s.sf.Do(cKey, func() (any, error) {
		if !req.Force {
			if cached, ok := s.cache.Get(cKey); ok {
				return cached, nil
			}
		}
		var resp *MatchResponse
		if req.BindProvider != "" && req.BindExternalID != "" {
			resp = s.fetchBound(ctx, pq, req)
		} else {
			resp = s.matchAuto(ctx, pq, req)
		}
		resp.Meta.OffsetSec = req.BindOffsetSec
		resp.Meta.ElapsedMs = time.Since(t0).Milliseconds()
		// 首播 duration_sec == 0 时防错配门禁未完全生效，仅写 5 分钟短内存缓存，绝不污染 30 天磁盘缓存
		if req.DurationSec <= 0 && req.BindProvider == "" {
			s.cache.SetWithOptions(cKey, resp, false, 5*time.Minute)
		} else {
			s.cache.Set(cKey, resp)
		}
		return resp, nil
	})
	if err != nil {
		return nil, err
	}
	res := cloneMatchResp(val.(*MatchResponse), val.(*MatchResponse).Meta.Cached)
	res.Meta.OffsetSec = req.BindOffsetSec
	res.Meta.ElapsedMs = time.Since(t0).Milliseconds()
	return res, nil
}

func (s *Service) fetchBound(ctx context.Context, pq ParsedQuery, req MatchRequest) *MatchResponse {
	prov, ok := s.providers[req.BindProvider]
	if !ok {
		return &MatchResponse{
			Matched:     false,
			EmptyKind:   "failed",
			EmptyReason: "未知弹幕平台：" + req.BindProvider,
			Items:       []Comment{},
		}
	}
	cand := AnimeCandidate{
		Provider:     prov.Name(),
		ProviderName: prov.DisplayName(),
		ExternalID:   req.BindExternalID,
		Title:        req.BindTitle,
		MediaType:    pq.MediaType,
		Year:         req.BindYear,
	}
	eps, err := s.listEpisodes(ctx, prov, cand)
	if err != nil || len(eps) == 0 {
		return &MatchResponse{
			Matched:     false,
			EmptyKind:   "failed",
			EmptyReason: "该平台暂无此片正片分集，无法加载弹幕",
			Items:       []Comment{},
		}
	}
	ep, ok := PickTargetEpisode(eps, pq)
	if !ok {
		return &MatchResponse{
			Matched:     false,
			EmptyKind:   "no_data",
			EmptyReason: "该绑定源暂未包含当前集数",
			Items:       []Comment{},
		}
	}
	if ep.DurationSec <= 0 && req.DurationSec > 0 {
		ep.DurationSec = int(req.DurationSec)
	}
	raw, err := s.fetchComments(ctx, prov, ep)
	if err != nil {
		return &MatchResponse{
			Matched:     false,
			EmptyKind:   "failed",
			EmptyReason: "拉取弹幕失败：" + err.Error(),
			Items:       []Comment{},
		}
	}
	cleaned := cleanEpisode(raw, 0, preferredDuration(req.DurationSec, ep.DurationSec))
	if len(cleaned) == 0 {
		return &MatchResponse{
			Matched:     false,
			EmptyKind:   "no_data",
			EmptyReason: "本集暂无弹幕",
			Items:       []Comment{},
		}
	}
	stats := ComputeQualityStats(cleaned, req.DurationSec)
	return &MatchResponse{
		rawCount: len(raw),
		Matched:  true,
		Meta: MatchMeta{
			Provider:      prov.Name(),
			ProviderLabel: prov.DisplayName(),
			ExternalID:    cand.ExternalID,
			Title:         firstNonEmpty(cand.Title, pq.CleanTitle),
			Year:          cand.Year,
			EpisodeNum:    ep.EpisodeNum,
			EpisodeTitle:  ep.Title,
			Count:         stats.Count,
			MaxTimeSec:    stats.MaxTime,
			Cover:         stats.Cover,
			PeakShare:     stats.PeakShare,
			Confidence:    200,
			OffsetSec:     req.BindOffsetSec,
		},
		Items: cleaned,
	}
}

func (s *Service) matchAuto(ctx context.Context, pq ParsedQuery, req MatchRequest) *MatchResponse {
	searchStart := time.Now()
	// 1. 并发搜索（360聚合 + 五大平台直搜，3.8秒超时）
	searchCtx, cancel := context.WithTimeout(ctx, 3800*time.Millisecond)
	cands := s.searchAllRaw(searchCtx, pq.SearchQuery, false)
	cancel()

	// 若带季号搜索词无高分候选，回退用干净主片名补搜一次
	scored := s.filterAndRankCandidates(pq, cands)
	if len(scored) == 0 && pq.SearchQuery != pq.CleanTitle && pq.CleanTitle != "" {
		searchCtx2, cancel2 := context.WithTimeout(ctx, 3500*time.Millisecond)
		cands2 := s.searchAllRaw(searchCtx2, pq.CleanTitle, false)
		cancel2()
		scored = s.filterAndRankCandidates(pq, cands2)
	}
	if s.log != nil && ctx.Err() == nil {
		s.log.Info(fmt.Sprintf("[弹幕] 自动搜索完成 | %s | 有效候选=%d | %dms",
			logTitle(pq.CleanTitle), len(scored), time.Since(searchStart).Milliseconds()))
	}
	if len(scored) == 0 {
		return &MatchResponse{
			Matched:     false,
			EmptyKind:   "no_match",
			EmptyReason: "未找到高置信度匹配弹幕，可点击「换弹幕」手动搜索",
			Items:       []Comment{},
		}
	}

	// 2. 优先挑各平台最高分候选，同时保留 kan360 同平台兜底（最多 6 个候选，分两批并发竞速）
	topCands := pickTopCandidates(scored, 6)

	type fetchOutcome struct {
		rawCount int
		cand   AnimeCandidate
		ep     EpisodeCandidate
		items  []Comment
		stats  QualityStats
		ok     bool
		reason string
	}

	runBatch := func(batch []AnimeCandidate) *fetchOutcome {
		if len(batch) == 0 {
			return nil
		}
		batchCtx, batchCancel := context.WithTimeout(ctx, 7*time.Second)
		defer batchCancel()

		ch := make(chan fetchOutcome, len(batch))
		for _, c := range batch {
			cand := c
			go func() {
				prov, ok := s.providers[cand.Provider]
				if !ok {
					ch <- fetchOutcome{cand: cand, reason: "no_provider"}
					return
				}
				eps, err := s.listEpisodes(batchCtx, prov, cand)
				if err != nil || len(eps) == 0 {
					ch <- fetchOutcome{cand: cand, reason: "no_episodes"}
					return
				}
				ep, found := PickTargetEpisode(eps, pq)
				if !found {
					ch <- fetchOutcome{cand: cand, reason: "episode_not_found"}
					return
				}
				if ep.DurationSec <= 0 && req.DurationSec > 0 {
					ep.DurationSec = int(req.DurationSec)
				}
				raw, ferr := s.fetchComments(batchCtx, prov, ep)
				if ferr != nil {
					ch <- fetchOutcome{cand: cand, ep: ep, reason: "fetch_err"}
					return
				}
				cleaned := cleanEpisode(raw, 0, preferredDuration(req.DurationSec, ep.DurationSec))
				stats, valid, vreason := ValidateCommentStream(cleaned, pq, req.DurationSec)
				if s.log != nil && s.log.Enabled(batchCtx, slog.LevelDebug) && batchCtx.Err() == nil {
					s.log.Debug(fmt.Sprintf("[弹幕] %s 校验 | 原始=%d | 清洗后=%d | 通过=%t | 原因=%s",
						prov.DisplayName(), len(raw), len(cleaned), valid, vreason))
				}
				ch <- fetchOutcome{
					rawCount: len(raw),
					cand:   cand,
					ep:     ep,
					items:  cleaned,
					stats:  stats,
					ok:     valid,
					reason: vreason,
				}
			}()
		}

		batchMaxScore := 0
		for _, bc := range batch {
			if bc.Score > batchMaxScore {
				batchMaxScore = bc.Score
			}
		}
		var bestValid *fetchOutcome
		var bestFallback *fetchOutcome
		for i := 0; i < len(batch); i++ {
			res := <-ch
			r := res
			if r.ok {
				// Fast-First：仅当已拿到本批最高分梯队（>= batchMaxScore-5 且 >=110）且条数充足时才提前返回，防止低分快源抢跑高分正片源
				if bestValid == nil || r.cand.Score > bestValid.cand.Score || (r.cand.Score == bestValid.cand.Score && r.stats.Count > bestValid.stats.Count) {
					bestValid = &r
				}
				if bestValid.stats.Count >= 120 && bestValid.cand.Score >= 110 && bestValid.cand.Score >= batchMaxScore-5 {
					return bestValid
				}
			} else if len(r.items) > 0 && r.reason == "no_comments" {
				if bestFallback == nil {
					bestFallback = &r
				}
			}
		}
		if bestValid != nil {
			return bestValid
		}
		return bestFallback
	}

	split := 3
	if len(topCands) < split {
		split = len(topCands)
	}
	winner := runBatch(topCands[:split])
	if (winner == nil || !winner.ok) && len(topCands) > split {
		if second := runBatch(topCands[split:]); second != nil && second.ok {
			winner = second
		}
	}

	if winner == nil || !winner.ok || len(winner.items) == 0 {
		return &MatchResponse{
			Matched:     false,
			EmptyKind:   "no_data",
			EmptyReason: "已匹配到影视条目，但暂无符合时长的有效弹幕",
			Items:       []Comment{},
		}
	}

	return &MatchResponse{
		rawCount: winner.rawCount,
		Matched:  true,
		Meta: MatchMeta{
			Provider:      winner.cand.Provider,
			ProviderLabel: ProviderLabel(winner.cand.Provider),
			ExternalID:    winner.cand.ExternalID,
			Title:         winner.cand.Title,
			Year:          winner.cand.Year,
			EpisodeNum:    winner.ep.EpisodeNum,
			EpisodeTitle:  winner.ep.Title,
			Count:         winner.stats.Count,
			MaxTimeSec:    winner.stats.MaxTime,
			Cover:         winner.stats.Cover,
			PeakShare:     winner.stats.PeakShare,
			Confidence:    winner.cand.Score,
		},
		Items: winner.items,
	}
}

func (s *Service) searchAllRaw(ctx context.Context, keyword string, includeAnime bool) []AnimeCandidate {
	kw := strings.TrimSpace(keyword)
	if kw == "" {
		return nil
	}
	var (
		mu  sync.Mutex
		all []AnimeCandidate
		wg  sync.WaitGroup
	)
	// 1. 360 影视聚合搜索（高准确度年份/类型/多平台官链）
	wg.Add(1)
	go func() {
		defer wg.Done()
		start := time.Now()
		list, err := SearchKan360(ctx, s.hc, kw)
		s.logStage(ctx, "360影视", "搜索", start, len(list), err)
		if err == nil && len(list) > 0 {
			mu.Lock()
			all = append(all, list...)
			mu.Unlock()
		}
	}()
	// 2. 新番剧源只参与兼容类型的手动搜索。
	for _, prov := range s.providers {
		_, extra := prov.(animeSource)
		if extra && !includeAnime {
			continue
		}
		p := prov
		wg.Add(1)
		go func() {
			defer wg.Done()
			sourceCtx := ctx
			if extra {
				var cancel context.CancelFunc
				sourceCtx, cancel = context.WithTimeout(ctx, 2200*time.Millisecond)
				defer cancel()
			}
			start := time.Now()
			list, err := p.Search(sourceCtx, kw)
			s.logStage(sourceCtx, p.Name(), "搜索", start, len(list), err)
			if err == nil && len(list) > 0 {
				mu.Lock()
				all = append(all, list...)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return all
}

func (s *Service) filterAndRankCandidates(pq ParsedQuery, raw []AnimeCandidate) []AnimeCandidate {
	type dedupKey struct {
		provider string
		extID    string
	}
	bestByKey := make(map[dedupKey]AnimeCandidate, len(raw))
	for _, c := range raw {
		score, reject := ScoreCandidate(pq, c)
		if reject != "" || score < MinCandidateScore {
			continue
		}
		c.Score = score
		// 原生直搜比 kan360 多微弱优先分（少一跳 detail 请求），但若 kan360 带年份且分数更高仍优胜
		if !strings.HasPrefix(c.ExternalID, "kan360:") {
			c.Score += 3
		}
		k := dedupKey{provider: c.Provider, extID: c.ExternalID}
		if prev, exists := bestByKey[k]; !exists || c.Score > prev.Score {
			bestByKey[k] = c
		}
	}
	out := make([]AnimeCandidate, 0, len(bestByKey))
	for _, c := range bestByKey {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].EpisodeCount > out[j].EpisodeCount
	})
	return out
}

func pickTopCandidates(sorted []AnimeCandidate, limit int) []AnimeCandidate {
	// 第一轮每个平台取 1 个最高分，第二轮补不同来源（如原生直搜 vs kan360）兜底
	out := make([]AnimeCandidate, 0, limit)
	usedIdx := make(map[int]bool)
	seenProv := make(map[string]struct{})
	for i, c := range sorted {
		if _, ok := seenProv[c.Provider]; ok {
			continue
		}
		seenProv[c.Provider] = struct{}{}
		usedIdx[i] = true
		out = append(out, c)
		if len(out) >= limit {
			return out
		}
	}
	for i, c := range sorted {
		if usedIdx[i] {
			continue
		}
		out = append(out, c)
		if len(out) >= limit {
			break
		}
	}
	return out
}

// SearchManual 供四端「换弹幕」手动搜索弹幕源，按标题相关度排序并返回干净去重的多平台作品列表。
func (s *Service) SearchManual(ctx context.Context, keyword, mediaType string) []AnimeCandidate {
	kw := strings.TrimSpace(keyword)
	if kw == "" {
		return []AnimeCandidate{}
	}
	start := time.Now()
	searchCtx, cancel := context.WithTimeout(ctx, 4500*time.Millisecond)
	defer cancel()
	wantType := normalizeMediaType(mediaType)
	raw := s.searchAllRaw(searchCtx, kw, manualSearchTypeAllowed(wantType, "anime"))
	wantCore := normalizeTitleCore(cleanMediaTitle(kw))
	if wantCore == "" {
		wantCore = normalizeTitleCore(kw)
	}

	type rankedCand struct {
		cand AnimeCandidate
		rank int
	}
	bestByKey := make(map[string]rankedCand, len(raw))
	for _, c := range raw {
		if containsJunkKeyword(c.Title) || containsJunkKeyword(c.Channel) {
			continue
		}
		if !manualSearchTypeAllowed(wantType, c.MediaType) {
			continue
		}
		candCore := normalizeTitleCore(cleanMediaTitle(c.Title))
		if candCore == "" {
			candCore = normalizeTitleCore(c.Title)
		}
		r := 0
		if wantCore != "" && candCore == wantCore {
			r += 100
		} else if wantCore != "" && matchTitleWithAllowedSuffix(wantCore, candCore) {
			r += 85
		} else if wantCore != "" && strings.HasPrefix(candCore, wantCore) {
			r += 60
		} else if wantCore != "" && (strings.Contains(candCore, wantCore) || strings.Contains(wantCore, candCore)) {
			r += 40
		}
		if !strings.HasPrefix(c.ExternalID, "kan360:") {
			r += 5
		}
		if c.EpisodeCount > 0 {
			r += 3
		}
		if c.Year > 0 {
			r += 2
		}

		key := c.Provider + "|" + normalizeTitleCore(c.Title) + "|" + fmt.Sprintf("%d", c.Year)
		c.ProviderName = ProviderLabel(c.Provider)
		c.Episodes = nil
		if prev, exists := bestByKey[key]; !exists || r > prev.rank || (r == prev.rank && c.EpisodeCount > prev.cand.EpisodeCount) {
			bestByKey[key] = rankedCand{cand: c, rank: r}
		}
	}
	ranked := make([]rankedCand, 0, len(bestByKey))
	for _, rc := range bestByKey {
		ranked = append(ranked, rc)
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].rank != ranked[j].rank {
			return ranked[i].rank > ranked[j].rank
		}
		if ranked[i].cand.Year != ranked[j].cand.Year {
			return ranked[i].cand.Year > ranked[j].cand.Year
		}
		if ranked[i].cand.EpisodeCount != ranked[j].cand.EpisodeCount {
			return ranked[i].cand.EpisodeCount > ranked[j].cand.EpisodeCount
		}
		return ranked[i].cand.Provider < ranked[j].cand.Provider
	})
	limit := 30
	if len(ranked) < limit {
		limit = len(ranked)
	}
	out := make([]AnimeCandidate, 0, limit)
	for i := 0; i < limit; i++ {
		out = append(out, ranked[i].cand)
	}
	if s.log != nil && ctx.Err() == nil {
		s.log.Info(fmt.Sprintf("[弹幕] 手动换源搜索 | %s | 候选=%d | %dms", logTitle(kw), len(out), time.Since(start).Milliseconds()))
	}
	return out
}

// ListManualEpisodes 返回用户手动选中的某个平台作品的完整分集列表（带 10 分钟内存缓存）。
func (s *Service) ListManualEpisodes(ctx context.Context, provider, externalID string) ([]EpisodeCandidate, error) {
	pKey := strings.TrimSpace(provider)
	extKey := strings.TrimSpace(externalID)
	prov, ok := s.providers[pKey]
	if !ok {
		return nil, fmt.Errorf("不支持的弹幕平台：%s", provider)
	}
	cacheKey := pKey + "|" + extKey
	now := time.Now()
	s.epCacheMu.RLock()
	if ent, hit := s.epCache[cacheKey]; hit && now.Before(ent.expiresAt) {
		cp := make([]EpisodeCandidate, len(ent.items))
		copy(cp, ent.items)
		s.epCacheMu.RUnlock()
		return cp, nil
	}
	s.epCacheMu.RUnlock()

	eps, err := s.listEpisodes(ctx, prov, AnimeCandidate{
		Provider:   prov.Name(),
		ExternalID: extKey,
	})
	if err != nil {
		return nil, err
	}
	if eps == nil {
		eps = []EpisodeCandidate{}
	}
	if len(eps) > 0 {
		s.epCacheMu.Lock()
		if len(s.epCache) >= 128 {
			s.epCache = make(map[string]epListCacheEntry, 32)
		}
		cp := make([]EpisodeCandidate, len(eps))
		copy(cp, eps)
		s.epCache[cacheKey] = epListCacheEntry{items: cp, expiresAt: now.Add(10 * time.Minute)}
		s.epCacheMu.Unlock()
	}
	return eps, nil
}

// FetchByEpisode 直接按平台与分集拉取弹幕（用于手动切换单集弹幕）。
func (s *Service) FetchByEpisode(ctx context.Context, provider, externalID, title string, year int, ep EpisodeCandidate, offsetSec float64) (*MatchResponse, error) {
	prov, ok := s.providers[strings.TrimSpace(provider)]
	if !ok {
		return nil, fmt.Errorf("不支持的弹幕平台：%s", provider)
	}
	start := time.Now()
	raw, err := s.fetchComments(ctx, prov, ep)
	if err != nil {
		if s.log != nil && ctx.Err() == nil {
			s.log.Warn(fmt.Sprintf("[弹幕] 手动选集失败 | %s | %s 第%d集", logTitle(title), prov.DisplayName(), ep.EpisodeNum))
		}
		return nil, err
	}
	cleaned := cleanEpisode(raw, 0, float64(ep.DurationSec))
	stats := ComputeQualityStats(cleaned, float64(ep.DurationSec))
	if s.log != nil && ctx.Err() == nil {
		s.log.Info(fmt.Sprintf("[弹幕] 手动选集 | %s | %s 第%d集 | 原始=%d | 清洗后=%d | 偏移=%+.2fs | %dms",
			logTitle(title), prov.DisplayName(), ep.EpisodeNum, len(raw), len(cleaned), offsetSec, time.Since(start).Milliseconds()))
	}
	return &MatchResponse{
		Matched: len(cleaned) > 0,
		Meta: MatchMeta{
			Provider:      prov.Name(),
			ProviderLabel: prov.DisplayName(),
			ExternalID:    externalID,
			Title:         title,
			Year:          year,
			EpisodeNum:    ep.EpisodeNum,
			EpisodeTitle:  ep.Title,
			Count:         stats.Count,
			MaxTimeSec:    stats.MaxTime,
			Cover:         stats.Cover,
			PeakShare:     stats.PeakShare,
			Confidence:    200,
			OffsetSec:     offsetSec,
		},
		Items: cleaned,
	}, nil
}

func manualSearchTypeAllowed(wantType, candType string) bool {
	if wantType == "" || candType == "" || candType == wantType {
		return true
	}
	if wantType == "tv" {
		return candType == "anime" || candType == "variety"
	}
	return false
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
