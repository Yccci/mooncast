package danmaku

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"mooncast/internal/scraper/tmdb"
)

// TMDBConfig 是标题桥调用 TMDB 所需的配置（复用系统设置中的 TMDB 参数）。
type TMDBConfig struct {
	APIKey   string
	ProxyURL string
	APIHost  string
	Language string
}

// TMDBConfigFromSettings 从系统设置键值构造标题桥配置。
func TMDBConfigFromSettings(settings map[string]string) TMDBConfig {
	return TMDBConfig{
		APIKey:   settings["tmdb_api_key"],
		ProxyURL: settings["tmdb_proxy_url"],
		APIHost:  settings["tmdb_api_host"],
		Language: settings["tmdb_language"],
	}
}

const (
	bridgeCacheTTL         = 6 * time.Hour
	bridgeNegativeCacheTTL = 10 * time.Minute
	bridgeCacheMaxEntries  = 256
	bridgeMaxNames         = 12
	bridgeTMDBTimeout      = 4 * time.Second
)

type bridgeCacheEntry struct {
	names []string
	until time.Time
}

// titleBridge 通过 TMDB 把用户片名桥接成多语言/多地区别名，供海外弹幕源检索与候选校验使用。
// 例：用户标题是英文原名（Severance），TMDB 可补出「人生切割术」等各地译名以命中中文海外源；
// 韩剧可补出韩文原名，覆盖海外源对中文译名不一致的情况。
type titleBridge struct {
	mu     sync.Mutex
	cfg    TMDBConfig
	client *tmdb.Client
	cache  map[string]bridgeCacheEntry
}

func newTitleBridge() *titleBridge {
	return &titleBridge{cache: make(map[string]bridgeCacheEntry, 32)}
}

// setConfig 更新配置；配置确有变化时清空缓存并返回 true。
func (b *titleBridge) setConfig(cfg TMDBConfig) bool {
	if b == nil {
		return false
	}
	cfg.APIKey = strings.TrimSpace(cfg.APIKey)
	cfg.ProxyURL = strings.TrimSpace(cfg.ProxyURL)
	cfg.APIHost = strings.TrimSpace(cfg.APIHost)
	cfg.Language = strings.TrimSpace(cfg.Language)
	if cfg.Language == "" {
		cfg.Language = "zh-CN"
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cfg == cfg {
		return false
	}
	b.cfg = cfg
	b.cache = make(map[string]bridgeCacheEntry, 32)
	if cfg.APIKey == "" {
		b.client = nil
		return true
	}
	b.client = tmdb.NewClient(tmdb.Options{
		APIKey:      cfg.APIKey,
		Language:    cfg.Language,
		ProxyURL:    cfg.ProxyURL,
		APIBaseHost: cfg.APIHost,
		Timeout:     bridgeTMDBTimeout,
		MaxRetries:  0,
	})
	return true
}

func (b *titleBridge) snapshot() (*tmdb.Client, TMDBConfig) {
	if b == nil {
		return nil, TMDBConfig{}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.client, b.cfg
}

// titleCoreOf 将片名/别名归一化为用于精确比对的标题核心（去标点、季号、年份等）。
func titleCoreOf(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	core := normalizeTitleCore(cleanMediaTitle(raw))
	if core == "" {
		core = normalizeTitleCore(raw)
	}
	return core
}

// aliasTitleCores 返回请求别名（原始标题 + 标题桥解析出的多语言片名）归一化后的核心串，
// 仅用于候选项的整名精确比对（不做子串模糊匹配，避免衍生剧/同名作品误配）。
func aliasTitleCores(pq ParsedQuery) []string {
	candidates := make([]string, 0, 1+len(pq.AltTitles))
	if strings.TrimSpace(pq.original) != "" {
		candidates = append(candidates, pq.original)
	}
	candidates = append(candidates, pq.AltTitles...)
	if len(candidates) == 0 {
		return nil
	}
	seen := map[string]bool{titleVariants.Replace(pq.NormCore): true}
	out := make([]string, 0, len(candidates))
	for _, raw := range candidates {
		core := titleVariants.Replace(titleCoreOf(raw))
		if core == "" || seen[core] {
			continue
		}
		seen[core] = true
		out = append(out, core)
	}
	return out
}

// resolveBridgeTitles 查询（带缓存的）标题桥别名；未配置 TMDB 时返回 nil。
func (s *Service) resolveBridgeTitles(ctx context.Context, pq ParsedQuery, req MatchRequest) []string {
	if s == nil || s.bridge == nil {
		return nil
	}
	client, _ := s.bridge.snapshot()
	if client == nil {
		return nil
	}
	key := fmt.Sprintf("%d|%q|%q|%d|%d|%s", req.TMDBID, pq.NormCore, normalizeTitleCore(req.OriginalTitle), pq.Year, pq.Season, pq.MediaType)
	now := time.Now()
	s.bridge.mu.Lock()
	if ent, ok := s.bridge.cache[key]; ok && now.Before(ent.until) {
		names := ent.names
		s.bridge.mu.Unlock()
		return names
	}
	s.bridge.mu.Unlock()

	names, err := resolveBridgeNames(ctx, client, pq, req)
	if err != nil {
		// 请求被取消/超时的瞬时失败不写入负缓存，网络恢复后可立即重试。
		if ctx.Err() == nil {
			s.storeBridgeNames(key, nil, now.Add(bridgeNegativeCacheTTL))
		}
		return nil
	}
	ttl := bridgeCacheTTL
	if len(names) == 0 {
		ttl = bridgeNegativeCacheTTL
	}
	s.storeBridgeNames(key, names, now.Add(ttl))
	return names
}

func (s *Service) storeBridgeNames(key string, names []string, until time.Time) {
	s.bridge.mu.Lock()
	defer s.bridge.mu.Unlock()
	if len(s.bridge.cache) >= bridgeCacheMaxEntries {
		s.bridge.cache = make(map[string]bridgeCacheEntry, 32)
	}
	s.bridge.cache[key] = bridgeCacheEntry{names: append([]string(nil), names...), until: until}
}

func resolveBridgeNames(ctx context.Context, client *tmdb.Client, pq ParsedQuery, req MatchRequest) ([]string, error) {
	kind := bridgeMediaKind(pq)
	tmdbID := req.TMDBID
	if tmdbID <= 0 {
		tmdbID = lookupTMDBID(ctx, client, pq, req, kind)
		if tmdbID <= 0 {
			// 请求被取消/超时时按错误返回，避免把瞬时失败写成「无别名」负缓存。
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, nil
		}
	}
	raw, err := client.LookupWithAppend(ctx, strconv.Itoa(tmdbID), kind, "alternative_titles", "translations")
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, fmt.Errorf("tmdb empty detail")
	}
	return extractBridgeNames(raw, kind), nil
}

func bridgeMediaKind(pq ParsedQuery) string {
	if pq.MediaType == "movie" {
		return "movie"
	}
	if pq.MediaType == "anime" && pq.DurationSec >= 3000 {
		return "movie"
	}
	return "tv"
}

// lookupTMDBID 在缺少 TMDB ID 时按片名 + 首播年份检索 TMDB。
// 只接受片名精确吻合，或年份线索完全吻合的结果，避免把别名桥接到错误的条目。
func lookupTMDBID(ctx context.Context, client *tmdb.Client, pq ParsedQuery, req MatchRequest, kind string) int {
	queries := make([]string, 0, 3)
	add := func(q string) {
		q = strings.TrimSpace(q)
		if q == "" {
			return
		}
		for _, prev := range queries {
			if strings.EqualFold(prev, q) {
				return
			}
		}
		queries = append(queries, q)
	}
	add(pq.CleanTitle)
	add(req.OriginalTitle)

	// first_air_date_year 是作品首季年份，仅第 1 季可用作检索线索；后续季年份可能晚于首播年。
	var year *int
	if pq.Year > 0 && pq.Season <= 1 {
		y := pq.Year
		year = &y
	}
	for _, q := range queries {
		if ctx.Err() != nil {
			return 0
		}
		results, err := client.Search(ctx, q, year, kind)
		if (err != nil || len(results) == 0) && year != nil {
			results, err = client.Search(ctx, q, nil, kind)
		}
		if ctx.Err() != nil {
			return 0
		}
		if err != nil || len(results) == 0 {
			continue
		}
		if id := pickTMDBSearchResult(results, pq); id > 0 {
			return id
		}
	}
	return 0
}

func pickTMDBSearchResult(results []json.RawMessage, pq ParsedQuery) int {
	targets := map[string]bool{titleVariants.Replace(pq.NormCore): true}
	for _, c := range aliasTitleCores(pq) {
		targets[c] = true
	}
	bestID := 0
	bestScore := math.Inf(-1)
	for _, raw := range results {
		var row struct {
			ID            int     `json:"id"`
			Name          string  `json:"name"`
			Title         string  `json:"title"`
			OriginalName  string  `json:"original_name"`
			OriginalTitle string  `json:"original_title"`
			FirstAirDate  string  `json:"first_air_date"`
			ReleaseDate   string  `json:"release_date"`
			Popularity    float64 `json:"popularity"`
		}
		if json.Unmarshal(raw, &row) != nil || row.ID <= 0 {
			continue
		}
		primaryMatch, originalMatch := false, false
		for _, name := range []string{row.Name, row.Title} {
			if name != "" && targets[titleVariants.Replace(titleCoreOf(name))] {
				primaryMatch = true
				break
			}
		}
		if !primaryMatch {
			for _, name := range []string{row.OriginalName, row.OriginalTitle} {
				if name != "" && targets[titleVariants.Replace(titleCoreOf(name))] {
					originalMatch = true
					break
				}
			}
		}
		year := 0
		if date := firstNonEmpty(row.FirstAirDate, row.ReleaseDate); len(date) >= 4 {
			year, _ = strconv.Atoi(date[:4])
		}
		yearExact := pq.Year > 0 && year == pq.Year
		accept := primaryMatch || originalMatch || yearExact
		if !accept {
			continue
		}
		score := math.Min(row.Popularity, 100) / 100
		switch {
		case primaryMatch:
			score += 10
		case originalMatch:
			score += 8
		}
		if yearExact {
			score += 4
		} else if pq.Year > 0 && year > 0 && absInt(pq.Year-year) <= 1 {
			score += 2
		}
		if score > bestScore {
			bestScore, bestID = score, row.ID
		}
	}
	return bestID
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

type tmdbAltTitle struct {
	Title   string `json:"title"`
	ISO3166 string `json:"iso_3166_1"`
}

type tmdbDetail struct {
	Name              string `json:"name"`
	Title             string `json:"title"`
	OriginalName      string `json:"original_name"`
	OriginalTitle     string `json:"original_title"`
	AlternativeTitles struct {
		Results []tmdbAltTitle `json:"results"`
		Titles  []tmdbAltTitle `json:"titles"`
	} `json:"alternative_titles"`
	Translations struct {
		Translations []struct {
			ISO639  string `json:"iso_639_1"`
			ISO3166 string `json:"iso_3166_1"`
			Data    struct {
				Name  string `json:"name"`
				Title string `json:"title"`
			} `json:"data"`
		} `json:"translations"`
	} `json:"translations"`
}

// extractBridgeNames 从 TMDB 详情中提取可用于检索/比对的多语言片名。
// 返回顺序：主检索名（优先中文名）、原名、其余中文别名、显示名、英文名、其他别名。
func extractBridgeNames(raw json.RawMessage, kind string) []string {
	var d tmdbDetail
	if json.Unmarshal(raw, &d) != nil {
		return nil
	}
	display := strings.TrimSpace(d.Name)
	if kind == "movie" {
		display = strings.TrimSpace(d.Title)
	}
	if display == "" {
		display = strings.TrimSpace(firstNonEmpty(d.Name, d.Title))
	}
	original := strings.TrimSpace(firstNonEmpty(d.OriginalName, d.OriginalTitle))

	type altEntry struct {
		text string
		prio int
	}
	var alts []altEntry
	trs := d.Translations.Translations
	for _, tr := range trs {
		text := strings.TrimSpace(firstNonEmpty(tr.Data.Name, tr.Data.Title))
		if text != "" && isChineseTitle(text) {
			alts = append(alts, altEntry{text: text, prio: langPriority(tr.ISO639, tr.ISO3166)})
		}
	}
	// 非中文译名只按语言优先级排序后择优保留。
	var foreign []altEntry
	for _, tr := range trs {
		text := strings.TrimSpace(firstNonEmpty(tr.Data.Name, tr.Data.Title))
		if text != "" && !isChineseTitle(text) {
			foreign = append(foreign, altEntry{text: text, prio: langPriority(tr.ISO639, tr.ISO3166)})
		}
	}
	altList := d.AlternativeTitles.Results
	if len(altList) == 0 {
		altList = d.AlternativeTitles.Titles
	}
	for _, a := range altList {
		text := strings.TrimSpace(a.Title)
		if text == "" {
			continue
		}
		entry := altEntry{text: text, prio: regionPriority(a.ISO3166)}
		if isChineseTitle(text) {
			alts = append(alts, entry)
		} else {
			foreign = append(foreign, entry)
		}
	}
	sort.SliceStable(alts, func(i, j int) bool { return alts[i].prio < alts[j].prio })
	sort.SliceStable(foreign, func(i, j int) bool { return foreign[i].prio < foreign[j].prio })

	var chinese []string
	addChinese := func(text string) {
		if isChineseTitle(text) && !containsTitleString(chinese, text) {
			chinese = append(chinese, text)
		}
	}
	addChinese(display)
	for _, a := range alts {
		addChinese(a.text)
	}
	addChinese(original)

	english := ""
	others := make([]string, 0, 3)
	for _, f := range foreign {
		if english == "" && looksLatinTitle(f.text) {
			english = f.text
			continue
		}
		if len(others) < 3 && !containsTitleString(others, f.text) {
			others = append(others, f.text)
		}
	}

	primary := display
	if !isChineseTitle(primary) && len(chinese) > 0 {
		primary = chinese[0]
	}
	if primary == "" {
		primary = firstNonEmpty(original, english)
	}

	out := make([]string, 0, bridgeMaxNames)
	seen := make(map[string]bool, bridgeMaxNames+2)
	add := func(text string) {
		text = strings.TrimSpace(text)
		if text == "" || len([]rune(text)) < 2 || len(out) >= bridgeMaxNames {
			return
		}
		core := titleCoreOf(text)
		if core == "" || seen[core] {
			return
		}
		seen[core] = true
		out = append(out, text)
	}
	// 主名与原名优先（海外源对中文译名与原名覆盖差异大，二者都要检索）。
	add(primary)
	add(original)
	for _, c := range chinese {
		add(c)
	}
	add(display)
	add(english)
	for _, o := range others {
		add(o)
	}
	return out
}

func containsTitleString(list []string, text string) bool {
	core := titleCoreOf(text)
	for _, item := range list {
		if item == text || (core != "" && titleCoreOf(item) == core) {
			return true
		}
	}
	return false
}

// isChineseTitle 判断标题是否为中文（含汉字，且不含假名/谚文）；纯汉字日文标题（如「半沢直樹」）也按中文处理。
func isChineseTitle(text string) bool {
	han := false
	for _, r := range text {
		switch {
		case unicode.Is(unicode.Han, r):
			han = true
		case unicode.Is(unicode.Hiragana, r), unicode.Is(unicode.Katakana, r), unicode.Is(unicode.Hangul, r):
			return false
		}
	}
	return han
}

// looksLatinTitle 判断是否为拉丁字母标题（英文等），排除日韩等其他文字。
func looksLatinTitle(text string) bool {
	latin := false
	for _, r := range text {
		switch {
		case r > unicode.MaxASCII:
			if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
				return false
			}
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			latin = true
		}
	}
	return latin
}

func langPriority(lang, country string) int {
	key := strings.ToLower(strings.TrimSpace(lang) + "-" + strings.TrimSpace(country))
	switch key {
	case "zh-cn":
		return 0
	case "zh-tw":
		return 1
	case "zh-hk":
		return 2
	case "zh-sg":
		return 3
	case "en-us":
		return 4
	case "ko-kr":
		return 5
	case "ja-jp":
		return 6
	}
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "zh":
		return 7
	case "en":
		return 8
	case "ko":
		return 9
	case "ja":
		return 10
	}
	return 50
}

func regionPriority(country string) int {
	switch strings.ToUpper(strings.TrimSpace(country)) {
	case "CN":
		return 0
	case "TW":
		return 1
	case "HK":
		return 2
	case "SG":
		return 3
	case "US":
		return 4
	case "GB":
		return 5
	case "KR":
		return 6
	case "JP":
		return 7
	case "":
		return 40
	}
	return 50
}

// overseasSearchTerms 组合海外源检索词：用户片名 + 原名 + 标题桥别名，按核心去重，最多 4 个。
func overseasSearchTerms(pq ParsedQuery, names []string) []string {
	const maxTerms = 4
	terms := make([]string, 0, maxTerms)
	seen := make(map[string]bool, maxTerms+1)
	add := func(text string) {
		text = strings.TrimSpace(text)
		if text == "" || len(terms) >= maxTerms {
			return
		}
		core := titleCoreOf(text)
		if core == "" || len([]rune(core)) < 2 || seen[core] {
			return
		}
		seen[core] = true
		terms = append(terms, text)
	}
	add(pq.CleanTitle)
	add(pq.original)
	for _, n := range names {
		add(n)
	}
	return terms
}

// mergeUniqueTitles 合并去重（按标题核心）别名列表。
func mergeUniqueTitles(existing, extra []string) []string {
	out := make([]string, 0, len(existing)+len(extra))
	seen := make(map[string]bool, len(existing)+len(extra))
	add := func(text string) {
		text = strings.TrimSpace(text)
		if text == "" {
			return
		}
		core := titleCoreOf(text)
		if core != "" && seen[core] {
			return
		}
		if core != "" {
			seen[core] = true
		}
		out = append(out, text)
	}
	for _, t := range existing {
		add(t)
	}
	for _, t := range extra {
		add(t)
	}
	return out
}
