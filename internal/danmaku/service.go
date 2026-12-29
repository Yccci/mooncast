package danmaku

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"

	"mooncast/internal/httpx"
	"mooncast/internal/netutil"
)

type epListCacheEntry struct {
	items     []EpisodeCandidate
	expiresAt time.Time
}

// Service 是月映纯 Go 内置零配置弹幕引擎总调度器。
type Service struct {
	scheduler matchScheduler
	hc        *http.Client
	log       *slog.Logger
	cache     *Cache
	providers map[string]Provider
	overseas  map[string]Provider // 海外源：独立检索链路 + 独立代理策略 + 标题桥
	bridge    *titleBridge        // TMDB 标题桥（未配置 TMDB 时禁用）
	sf        singleflight.Group

	// proxyURL 为弹幕引擎访问外部源使用的代理（nil 表示直连），可在运行期通过 SetProxyURL 修改。
	proxyMu  sync.RWMutex
	proxyURL *url.URL

	// mergeDisabled 为 false（零值）时默认开启多源弹幕合并。
	mergeDisabled atomic.Bool

	epCacheMu sync.RWMutex
	epCache   map[string]epListCacheEntry
}

func NewService(dataDir string, log *slog.Logger) *Service {
	s := &Service{
		log:     log,
		cache:   NewCache(dataDir, log),
		epCache: make(map[string]epListCacheEntry, 32),
		bridge:  newTitleBridge(),
	}
	s.hc = httpx.NewClient(httpx.ClientOptions{Timeout: 8 * time.Second, Proxy: s.proxyFunction})
	s.providers = map[string]Provider{
		"tencent":  newTencentProvider(s.hc),
		"iqiyi":    newIqiyiProvider(s.hc),
		"bilibili": newBilibiliProvider(s.hc),
		"mango":    newMangoProvider(s.hc),
		"youku":    newYoukuProvider(s.hc),
		"animeko":  animeSource{hc: s.hc, name: "animeko"},
		"bahamut":  animeSource{hc: s.hc, name: "bahamut"},
	}
	// 海外源按源区分代理策略：爱壹帆直连会被 Cloudflare 403 拦截，复用 s.hc 动态跟随弹幕代理（danmu_proxy_url）；
	// 后续接入的韩剧TV/人人视频为国内直连接口，将使用固定直连客户端（不经代理）。
	s.overseas = map[string]Provider{
		"aiyifan": newAiyifanProvider(s.hc),
	}
	return s
}

// provider 按名称查找内置源（含国内源、动漫源与海外源）。
func (s *Service) provider(name string) Provider {
	if s == nil {
		return nil
	}
	if p, ok := s.providers[name]; ok && p != nil {
		return p
	}
	if p, ok := s.overseas[name]; ok && p != nil {
		return p
	}
	return nil
}

// SetTMDBConfig 更新标题桥使用的 TMDB 配置（与刮削设置共用 tmdb_api_key / tmdb_proxy_url / tmdb_api_host / tmdb_language）。
// 配置变化时清空标题桥缓存、搜索缓存与源健康熔断，使新配置立即生效。
func (s *Service) SetTMDBConfig(cfg TMDBConfig) {
	if s == nil || s.bridge == nil {
		return
	}
	if !s.bridge.setConfig(cfg) {
		return
	}
	s.scheduler.mu.Lock()
	s.scheduler.searches = nil
	s.scheduler.health = nil
	s.scheduler.mu.Unlock()
	if s.log != nil {
		if strings.TrimSpace(cfg.APIKey) == "" {
			s.log.Info("[弹幕] 标题桥已禁用（未配置 TMDB API Key）")
		} else {
			s.log.Info("[弹幕] 标题桥已启用（TMDB）")
		}
	}
}

// SetProxyURL 设置弹幕引擎访问外部源的 HTTP(S) 代理地址，留空表示直连。
// 与 TMDB 代理保持一致：容器内填写 127.0.0.1 / localhost 会自动映射为宿主机网关。
// 修改后会清空搜索缓存与源健康熔断，使新代理立即生效。
func (s *Service) SetProxyURL(raw string) {
	if s == nil {
		return
	}
	resolved := netutil.ResolveDockerProxyURL(strings.TrimSpace(raw))
	var parsed *url.URL
	if resolved != "" {
		if u, err := url.Parse(resolved); err == nil && u.Host != "" {
			parsed = u
		}
	}
	s.proxyMu.Lock()
	changed := !sameProxyURL(s.proxyURL, parsed)
	s.proxyURL = parsed
	s.proxyMu.Unlock()
	if !changed {
		return
	}
	s.scheduler.mu.Lock()
	s.scheduler.searches = nil
	s.scheduler.health = nil
	s.scheduler.mu.Unlock()
	if s.log != nil {
		if parsed == nil {
			s.log.Info("[弹幕] 代理设置已更新 | 代理=直连")
		} else {
			s.log.Info(fmt.Sprintf("[弹幕] 代理设置已更新 | 代理=%s", parsed.Redacted()))
		}
	}
}

// ProxyURL 返回当前生效的代理地址，未配置时为空字符串。
func (s *Service) ProxyURL() string {
	if s == nil {
		return ""
	}
	s.proxyMu.RLock()
	defer s.proxyMu.RUnlock()
	if s.proxyURL == nil {
		return ""
	}
	return s.proxyURL.String()
}

// SetMergeSources 控制是否合并同一批匹配到的多个来源弹幕，默认开启。
func (s *Service) SetMergeSources(enabled bool) {
	if s == nil {
		return
	}
	wasEnabled := !s.mergeDisabled.Swap(!enabled)
	if wasEnabled == enabled {
		return
	}
	if s.log != nil {
		if enabled {
			s.log.Info("[弹幕] 多源合并已开启（默认）")
		} else {
			s.log.Info("[弹幕] 多源合并已关闭")
		}
	}
}

// MergeSources 返回当前是否启用多源合并，默认 true。
func (s *Service) MergeSources() bool {
	return s != nil && !s.mergeDisabled.Load()
}

func (s *Service) mergeEnabled() bool {
	return s.MergeSources()
}

func (s *Service) proxyFunction(*http.Request) (*url.URL, error) {
	s.proxyMu.RLock()
	u := s.proxyURL
	s.proxyMu.RUnlock()
	if u == nil {
		return nil, nil
	}
	return u, nil
}

func sameProxyURL(a, b *url.URL) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.String() == b.String()
}

func preferredDuration(player float64, platform int) float64 {
	if player > 0 && player <= 86400 {
		return player
	}
	return float64(platform)
}

func matchCacheKey(pq ParsedQuery, req MatchRequest) string {
	return matchCacheKeyMode(pq, req, true)
}

func matchCacheKeyMode(pq ParsedQuery, req MatchRequest, merge bool) string {
	return fmt.Sprintf("rank9|merge=%t|%s|%q|%q|%q|ep=%d|duration=%d|special=%t|soft=%t|edition=%v|abs=%d|manual=%t",
		merge, seriesIdentity(pq, req), pq.original, req.BindProvider, req.BindExternalID, pq.Episode,
		int(req.DurationSec), pq.IsSpecial, pq.softKind, pq.edition, pq.absolute, pq.manualEpisode)
}

// Match 执行自动匹配或手选绑定拉取（内置 3 级缓存 + singleflight + 多源并发竞速 + 四重防错配校验）。
func (s *Service) Match(ctx context.Context, req MatchRequest) (result *MatchResponse, matchErr error) {
	t0 := time.Now()
	pq := ParseMatchQuery(req)
	s.logRequest(ctx, req, pq)
	defer func() { s.logMatch(ctx, pq, req, result, t0) }()
	if pq.CleanTitle == "" && (req.BindProvider == "" || req.BindExternalID == "") {
		return &MatchResponse{
			Matched:     false,
			EmptyKind:   "no_match",
			EmptyReason: "缺少有效片名，无法自动匹配弹幕",
			Items:       []Comment{},
		}, nil
	}

	cKey := matchCacheKeyMode(pq, req, s.MergeSources())
	if !req.Force {
		if cached, ok := s.cache.Get(cKey); ok {
			cached.Meta.OffsetSec = req.BindOffsetSec
			cached.Meta.ElapsedMs = time.Since(t0).Milliseconds()
			return cached, nil
		}
	}

	// A forced refresh must not join a normal in-flight cache lookup.
	flightKey := cKey
	if req.Force {
		flightKey += "|force"
	}
	flight := s.sf.DoChan(flightKey, func() (any, error) {
		// The shared work must outlive an individual caller, but always has a deadline.
		work, cancel := context.WithTimeout(context.WithoutCancel(ctx), 35*time.Second)
		defer cancel()
		if !req.Force {
			if cached, ok := s.cache.Get(cKey); ok {
				return cached, nil
			}
		}
		var resp *MatchResponse
		if req.BindProvider != "" && req.BindExternalID != "" {
			resp = s.fetchBound(work, pq, req)
		} else {
			resp = s.matchAuto(work, pq, req)
		}
		if work.Err() != nil {
			return nil, work.Err()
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
	var shared singleflight.Result
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case shared = <-flight:
	}
	if shared.Err != nil {
		return nil, shared.Err
	}
	val := shared.Val.(*MatchResponse)
	res := cloneMatchResp(val, val.Meta.Cached)
	res.Meta.OffsetSec = req.BindOffsetSec
	res.Meta.ElapsedMs = time.Since(t0).Milliseconds()
	return res, nil
}

func (s *Service) fetchBound(ctx context.Context, pq ParsedQuery, req MatchRequest) *MatchResponse {
	prov := s.provider(req.BindProvider)
	if prov == nil {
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
	ep, ok := PickTargetEpisode(eps, episodeQuery(pq, cand))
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
	series := seriesIdentity(pq, req)
	reusable := pq.Episode > 0 && !pq.IsSpecial && !pq.manualEpisode && (pq.MediaType == "tv" || pq.MediaType == "anime")
	var winner *matchOutcome
	if reusable && !req.Force {
		if prev, ok := s.scheduler.recall(series); ok {
			if confidence, reject := candidateConfidence(pq, prev); reject == "" && confidence >= 80 {
				prev.Score = min(100, confidence+5)
				short, cancel := context.WithTimeout(ctx, 2200*time.Millisecond)
				winner = s.raceSources(short, series, pq, []AnimeCandidate{prev})
				cancel()
				if winner != nil && winner.quality < 45 {
					winner = nil
				}
				if s.log != nil {
					s.log.Info(fmt.Sprintf("[弹幕] 历史来源 | %s | %s | 命中=%t", logTitle(pq.CleanTitle), ProviderLabel(prev.Provider), winner != nil))
				}
			}
		}
	}
	if winner == nil {
		start := time.Now()
		var hadCandidates bool
		if len(s.overseas) > 0 {
			winner, hadCandidates = s.matchTracks(ctx, series, pq, req)
		} else {
			winner, hadCandidates = s.matchSearchTerms(ctx, series, pq, s.searchAllRaw)
		}
		if s.log != nil && ctx.Err() == nil {
			s.log.Info(fmt.Sprintf("[弹幕] 自动搜索完成 | %s | 找到候选=%t | %dms",
				logTitle(pq.CleanTitle), hadCandidates, time.Since(start).Milliseconds()))
		}
		if winner == nil && !hadCandidates {
			return &MatchResponse{EmptyKind: "no_match", EmptyReason: "未找到高置信度匹配弹幕，可点击「换弹幕」手动搜索", Items: []Comment{}}
		}
	}
	if winner == nil {
		return &MatchResponse{EmptyKind: "no_data", EmptyReason: "已匹配到影视条目，但暂无符合时长的有效弹幕", Items: []Comment{}}
	}
	if s.log != nil {
		s.log.Info(fmt.Sprintf("[弹幕] 最终选择 | %s | 匹配分=%d | 质量分=%d",
			ProviderLabel(winner.cand.Provider), winner.cand.Score, winner.quality))
	}
	if reusable && winner.cand.Score >= 80 && winner.quality >= 45 && ctx.Err() == nil {
		s.scheduler.remember(series, winner.cand)
		if req.Viewer > 0 && pq.DurationSec > 0 {
			s.scheduleNext(series, winner.cand, winner.next)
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
			Merged:        len(winner.sources) > 1,
			Sources:       winner.sources,
		},
		Items: winner.items,
	}
}

// matchSearchTerms validates actual episodes/comments before stopping alias fallback.
// 所有来源（含动漫源）并行检索，不再分两轮；动漫倾向由候选评分项决定。
// Keep a single bounded work context and avoid re-fetching the same candidate across terms.
func (s *Service) matchSearchTerms(ctx context.Context, series string, pq ParsedQuery,
	search func(context.Context, string, bool, *ParsedQuery) []AnimeCandidate) (*matchOutcome, bool) {
	work, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	terms := searchTerms(pq)
	type sourceID struct{ provider, id string }
	attempted := make(map[sourceID]bool)
	eligible := make(map[sourceID]bool)
	defer func() {
		if s.log != nil {
			s.log.Info(fmt.Sprintf("[弹幕] 候选汇总 | %s | 有效候选=%d | 已尝试=%d", logTitle(pq.CleanTitle), len(eligible), len(attempted)))
		}
	}()
	var winner *matchOutcome
	hadCandidates := false
	for _, term := range terms {
		if work.Err() != nil {
			return winner, hadCandidates
		}
		part, stop := context.WithTimeout(work, 3800*time.Millisecond)
		// Do not drop slower providers just because a fast title matched.
		s.logSearchRequest(work, term, true)
		raw := search(part, term, true, nil)
		stop()
		ranked, rejects := s.filterAndRankCandidates(pq, raw)
		for _, c := range ranked {
			eligible[sourceID{c.Provider, c.ExternalID}] = true
		}
		s.logSearchReturns(work, term, raw, ranked, rejects)
		hadCandidates = hadCandidates || len(ranked) > 0
		var fresh []AnimeCandidate
		for _, c := range ranked {
			if !attempted[sourceID{c.Provider, c.ExternalID}] {
				fresh = append(fresh, c)
			}
		}
		top := pickTopCandidates(fresh, 6)
		for len(top) > 0 && work.Err() == nil {
			n := min(3, len(top))
			for _, c := range top[:n] {
				attempted[sourceID{c.Provider, c.ExternalID}] = true
			}
			candidate := s.raceSources(work, series, pq, top[:n])
			if candidate != nil && (winner == nil || candidate.rank() > winner.rank()) {
				winner = candidate
			}
			if winner != nil && winner.cand.Score >= 80 && winner.quality >= 55 {
				return winner, hadCandidates
			}
			top = top[n:]
		}
	}
	return winner, hadCandidates
}

func (s *Service) searchAllRaw(ctx context.Context, keyword string, includeAnime bool, auto *ParsedQuery) []AnimeCandidate {
	kw := strings.TrimSpace(keyword)
	if kw == "" {
		return nil
	}
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	type searchResult struct {
		rows  []AnimeCandidate
		extra bool // 动漫专属源
	}
	results := make(chan searchResult, len(s.providers)+1)
	count := 1
	go func() {
		results <- searchResult{rows: s.searchSource(work, "360影视", kw, func(w context.Context, term string) ([]AnimeCandidate, error) {
			return SearchKan360(w, s.hc, term)
		})}
	}()
	pendingExtra := 0
	for _, p := range s.providers {
		_, extra := p.(animeSource)
		if extra && !includeAnime {
			continue
		}
		count++
		if extra {
			pendingExtra++
		}
		provider, isExtra := p, extra
		go func() {
			results <- searchResult{rows: s.searchSource(work, provider.Name(), kw, provider.Search), extra: isExtra}
		}()
	}
	var all []AnimeCandidate
	var grace <-chan time.Time
	high := false
	for range count {
		select {
		case <-ctx.Done():
			return all
		case <-grace:
			return all
		case res := <-results:
			all = append(all, res.rows...)
			if res.extra {
				pendingExtra--
			}
			if auto != nil && !high {
				for _, c := range res.rows {
					if score, reject := candidateConfidence(*auto, c); reject == "" && score >= 90 {
						high = true
						break
					}
				}
			}
			// 普通源先返回高分候选时，等动漫源也返回（或自身超时结束）后再开始短 grace，
			// 否则慢一点的动漫候选会被提前截断，并行搜索就失去意义。
			if high && pendingExtra == 0 && grace == nil {
				grace = time.After(650 * time.Millisecond)
			}
		}
	}
	return all
}

func (s *Service) filterAndRankCandidates(pq ParsedQuery, raw []AnimeCandidate) ([]AnimeCandidate, []candidateReject) {
	type dedupKey struct {
		provider string
		extID    string
	}
	bestByKey := make(map[dedupKey]AnimeCandidate, len(raw))
	var rejects []candidateReject
	for _, c := range raw {
		score, reject := candidateConfidence(pq, c)
		if reject != "" || score < 70 {
			rejects = append(rejects, candidateReject{cand: c, score: score, reason: reject})
			if s.log != nil && s.log.Enabled(context.Background(), slog.LevelDebug) {
				reason, _, _ := strings.Cut(reject, "(")
				s.log.Debug("[弹幕] 候选未通过", "provider", c.Provider, "reason", reason, "score", score)
			}
			continue
		}
		c.Score = score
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
		if out[i].EpisodeCount != out[j].EpisodeCount {
			return out[i].EpisodeCount > out[j].EpisodeCount
		}
		return out[i].Provider+"|"+out[i].ExternalID < out[j].Provider+"|"+out[j].ExternalID
	})
	return out, rejects
}

func pickTopCandidates(sorted []AnimeCandidate, limit int) []AnimeCandidate {
	// 先每个平台取 1 个最高分，再按分数补齐其余候选（如原生直搜 vs kan360）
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
	if s.log != nil && ctx.Err() == nil {
		s.log.Info(fmt.Sprintf("[弹幕] 手动换源请求 | 关键词=%q | 类型=%q", logField(kw, 120), mediaType))
	}
	raw := s.searchAllRaw(searchCtx, kw, manualSearchTypeAllowed(wantType, "anime"), nil)
	if len(s.overseas) > 0 {
		// 手动换源同样展示海外源，方便用户手选绑定。
		raw = append(raw, s.searchOverseasRaw(searchCtx, []string{kw})...)
	}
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
		s.log.Info(fmt.Sprintf("[弹幕] 手动换源搜索 | 关键词=%q | 类型=%q | 原始=%d | 去重后=%d | 候补=[%s] | %dms",
			logField(kw, 120), mediaType, len(raw), len(out), candidateListBrief(out, false, 10), time.Since(start).Milliseconds()))
	}
	return out
}

// ListManualEpisodes 返回用户手动选中的某个平台作品的完整分集列表（带 10 分钟内存缓存）。
func (s *Service) ListManualEpisodes(ctx context.Context, provider, externalID string) ([]EpisodeCandidate, error) {
	pKey := strings.TrimSpace(provider)
	extKey := strings.TrimSpace(externalID)
	prov := s.provider(pKey)
	if prov == nil {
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
	if s.log != nil && ctx.Err() == nil {
		s.log.Info(fmt.Sprintf("[弹幕] 手动分集搜索 | 平台=%s | 分集=%d | 候补=[%s]",
			prov.DisplayName(), len(eps), episodeListBrief(eps, 8)))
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
	prov := s.provider(strings.TrimSpace(provider))
	if prov == nil {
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
	if wantType == "variety" {
		return candType == "tv"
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
