package danmaku

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestTMDBConfigFromSettingsAndNormalize(t *testing.T) {
	cfg := TMDBConfigFromSettings(map[string]string{
		"tmdb_api_key":   " key ",
		"tmdb_proxy_url": " http://192.168.0.10:7890 ",
		"tmdb_api_host":  "",
		"tmdb_language":  "",
	})
	b := newTitleBridge()
	if !b.setConfig(cfg) {
		t.Fatal("首次设置应返回 true")
	}
	client, got := b.snapshot()
	if client == nil {
		t.Fatal("配置 API Key 后应创建客户端")
	}
	if got.APIKey != "key" || got.ProxyURL != "http://192.168.0.10:7890" || got.Language != "zh-CN" {
		t.Fatalf("配置归一化错误: %+v", got)
	}
	// 相同配置（仅空白差异）不触发重建。
	if b.setConfig(cfg) {
		t.Fatal("相同配置不应返回 true")
	}
	// 清空 API Key 禁用标题桥。
	cfg.APIKey = ""
	if !b.setConfig(cfg) {
		t.Fatal("清空 API Key 应返回 true")
	}
	if client, _ := b.snapshot(); client != nil {
		t.Fatal("未配置 API Key 时客户端应为 nil")
	}
}

func TestTitleBridgeResolveAndCache(t *testing.T) {
	var searchHits, detailHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("api_key") != "test-key" {
			t.Errorf("缺少 api_key: %s", r.URL.RawQuery)
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/3/search/tv"):
			searchHits.Add(1)
			if got := r.URL.Query().Get("query"); got != "Severance" {
				t.Errorf("搜索词 = %q", got)
			}
			if got := r.URL.Query().Get("first_air_date_year"); got != "2022" {
				t.Errorf("第1季应带首播年份，got %q", got)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"results": []map[string]any{
					{"id": 100, "name": "人生切割术", "original_name": "Severance", "first_air_date": "2022-02-17", "popularity": 88.5},
					{"id": 101, "name": "完全无关的剧", "original_name": "Other Show", "first_air_date": "2022-01-01", "popularity": 5},
				},
			})
		case strings.HasPrefix(r.URL.Path, "/3/tv/100"):
			detailHits.Add(1)
			if got := r.URL.Query().Get("append_to_response"); !strings.Contains(got, "alternative_titles") || !strings.Contains(got, "translations") {
				t.Errorf("append_to_response = %q", got)
			}
			_, _ = w.Write([]byte(`{
				"name":"人生切割术","original_name":"Severance",
				"translations":{"translations":[
					{"iso_639_1":"zh","iso_3166_1":"CN","data":{"name":"人生切割术"}},
					{"iso_639_1":"zh","iso_3166_1":"TW","data":{"name":"人生切割術"}},
					{"iso_639_1":"en","iso_3166_1":"US","data":{"name":"Severance"}},
					{"iso_639_1":"ko","iso_3166_1":"KR","data":{"name":"세브란스: 단절"}}
				]},
				"alternative_titles":{"results":[
					{"title":"生活割離術","iso_3166_1":"HK"},
					{"title":"Severance","iso_3166_1":"US"}
				]}
			}`))
		default:
			t.Errorf("未预期的请求 %s", r.URL.String())
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	s := &Service{bridge: newTitleBridge()}
	s.SetTMDBConfig(TMDBConfig{APIKey: "test-key", APIHost: srv.URL, Language: "zh-CN"})
	req := MatchRequest{Title: "Severance", MediaType: "tv", Year: 2022, Season: 1}
	pq := ParseMatchQuery(req)
	names := s.resolveBridgeTitles(context.Background(), pq, req)
	if len(names) < 3 || names[0] != "人生切割术" {
		t.Fatalf("标题桥别名 = %v", names)
	}
	joined := strings.Join(names, "|")
	for _, want := range []string{"Severance", "人生切割術", "生活割離術"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("别名缺少 %q: %v", want, names)
		}
	}
	// 第二次命中缓存，不再访问 TMDB。
	again := s.resolveBridgeTitles(context.Background(), pq, req)
	if len(again) != len(names) {
		t.Fatalf("缓存结果不一致: %v vs %v", again, names)
	}
	if searchHits.Load() != 1 || detailHits.Load() != 1 {
		t.Fatalf("请求次数 search=%d detail=%d，应为 1/1", searchHits.Load(), detailHits.Load())
	}

	// 已带 TMDBID 时跳过搜索，直接查详情。
	req2 := MatchRequest{Title: "Severance", MediaType: "tv", Year: 2022, Season: 2, TMDBID: 100}
	pq2 := ParseMatchQuery(req2)
	if got := s.resolveBridgeTitles(context.Background(), pq2, req2); len(got) == 0 {
		t.Fatal("带 TMDBID 时应直接解析别名")
	}
	if searchHits.Load() != 1 || detailHits.Load() != 2 {
		t.Fatalf("带 TMDBID 不应触发搜索: search=%d detail=%d", searchHits.Load(), detailHits.Load())
	}

	// 未配置 API Key 时返回 nil。
	s2 := &Service{bridge: newTitleBridge()}
	if got := s2.resolveBridgeTitles(context.Background(), pq, req); got != nil {
		t.Fatalf("未配置 TMDB 应返回 nil，got %v", got)
	}
}

func TestTitleBridgeErrorNotCachedOnCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	s := &Service{bridge: newTitleBridge()}
	s.SetTMDBConfig(TMDBConfig{APIKey: "k", APIHost: srv.URL})
	req := MatchRequest{Title: "Severance", MediaType: "tv", OriginalTitle: "Severance"}
	pq := ParseMatchQuery(req)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := s.resolveBridgeTitles(ctx, pq, req); got != nil {
		t.Fatalf("取消的请求应返回 nil，got %v", got)
	}
	s.bridge.mu.Lock()
	n := len(s.bridge.cache)
	s.bridge.mu.Unlock()
	if n != 0 {
		t.Fatalf("取消/超时不应写入负缓存，缓存项=%d", n)
	}
}

func TestExtractBridgeNames(t *testing.T) {
	raw := json.RawMessage(`{
		"name":"人生切割术","original_name":"Severance",
		"translations":{"translations":[
			{"iso_639_1":"zh","iso_3166_1":"CN","data":{"name":"人生切割术"}},
			{"iso_639_1":"zh","iso_3166_1":"TW","data":{"name":"人生切割術"}},
			{"iso_639_1":"zh","iso_3166_1":"HK","data":{"name":"生活割離術"}},
			{"iso_639_1":"en","iso_3166_1":"US","data":{"name":"Severance"}},
			{"iso_639_1":"ja","iso_3166_1":"JP","data":{"name":"セヴェランス"}},
			{"iso_639_1":"ko","iso_3166_1":"KR","data":{"name":"세브란스: 단절"}}
		]},
		"alternative_titles":{"results":[
			{"title":"生活割離術","iso_3166_1":"HK"},
			{"title":"Severance","iso_3166_1":"US"}
		]}
	}`)
	names := extractBridgeNames(raw, "tv")
	if len(names) < 4 || names[0] != "人生切割术" {
		t.Fatalf("别名提取结果异常: %v", names)
	}
	if names[1] != "Severance" {
		t.Fatalf("原名应紧随主名之后: %v", names)
	}
	seen := map[string]bool{}
	for _, n := range names {
		if n == "" || seen[n] {
			t.Fatalf("别名重复或为空: %v", names)
		}
		seen[n] = true
		if len([]rune(n)) > 60 {
			t.Fatalf("别名异常过长: %q", n)
		}
	}
	if len(names) > bridgeMaxNames {
		t.Fatalf("别名数量 %d 超过上限", len(names))
	}
	joined := strings.Join(names, "|")
	for _, want := range []string{"人生切割術", "生活割離術", "セヴェランス", "세브란스: 단절"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("缺少别名 %q: %v", want, names)
		}
	}

	// 电影：主名取 title，无 result 时回退 alternative_titles.titles。
	movie := json.RawMessage(`{
		"title":"沙丘2","original_title":"Dune: Part Two",
		"translations":{"translations":[{"iso_639_1":"zh","iso_3166_1":"CN","data":{"title":"沙丘2"}}]},
		"alternative_titles":{"titles":[{"title":"沙丘：第二部","iso_3166_1":"TW"}]}
	}`)
	mNames := extractBridgeNames(movie, "movie")
	if len(mNames) == 0 || mNames[0] != "沙丘2" {
		t.Fatalf("电影别名提取结果异常: %v", mNames)
	}
	if !strings.Contains(strings.Join(mNames, "|"), "沙丘：第二部") {
		t.Fatalf("应包含 alternative_titles.titles 回退项: %v", mNames)
	}
	if extractBridgeNames(json.RawMessage(`not json`), "tv") != nil {
		t.Fatal("非法 JSON 应返回 nil")
	}
}

func TestPickTMDBSearchResult(t *testing.T) {
	pq := ParseMatchQuery(MatchRequest{Title: "Severance", MediaType: "tv", Year: 2022})
	results := []json.RawMessage{
		json.RawMessage(`{"id":1,"name":"无关剧集","original_name":"Other","first_air_date":"2022-01-01","popularity":99}`),
		json.RawMessage(`{"id":2,"name":"人生切割术","original_name":"Severance","first_air_date":"2022-02-17","popularity":50}`),
		json.RawMessage(`{"id":3,"name":"Severance 衍生篇","original_name":"Severance Extra","first_air_date":"2022-05-01","popularity":80}`),
	}
	// 无关剧集与衍生篇都不能因年份相同而抢走精确匹配（衍生篇原名核心不同但年份吻合，需靠主名精确匹配胜出）。
	if got := pickTMDBSearchResult(results, pq); got != 2 {
		t.Fatalf("应选中精确匹配的 id=2，got %d", got)
	}
	// 只有年份吻合（标题不匹配）的结果仍可接受。
	yearOnly := []json.RawMessage{
		json.RawMessage(`{"id":7,"name":"别的名字","original_name":"别的原名","first_air_date":"2022-03-03","popularity":10}`),
	}
	if got := pickTMDBSearchResult(yearOnly, pq); got != 7 {
		t.Fatalf("年份精确吻合应可接受，got %d", got)
	}
	// 既无标题匹配也无年份吻合时拒绝。
	none := []json.RawMessage{
		json.RawMessage(`{"id":9,"name":"别的名字","original_name":"别的原名","first_air_date":"1999-01-01","popularity":10}`),
	}
	if got := pickTMDBSearchResult(none, pq); got != 0 {
		t.Fatalf("无匹配应返回 0，got %d", got)
	}
	if pickTMDBSearchResult(nil, pq) != 0 {
		t.Fatal("空结果应返回 0")
	}
}

func TestOverseasSearchTermsAndHelpers(t *testing.T) {
	pq := ParseMatchQuery(MatchRequest{Title: "怪奇物语", MediaType: "tv", OriginalTitle: "Stranger Things"})
	terms := overseasSearchTerms(pq, []string{"怪奇物语", "Stranger Things", "怪奇物語", "Montauk", "Cedar Lodge", "Two"})
	if len(terms) == 0 || len(terms) > 4 {
		t.Fatalf("搜索词数量异常: %v", terms)
	}
	if terms[0] != "怪奇物语" {
		t.Fatalf("首个搜索词应为用户片名: %v", terms)
	}
	seen := map[string]bool{}
	for _, term := range terms {
		if len([]rune(term)) < 2 || seen[term] {
			t.Fatalf("搜索词重复或过短: %v", terms)
		}
		seen[term] = true
	}
	if !strings.Contains(strings.Join(terms, "|"), "Stranger Things") {
		t.Fatalf("应包含原名搜索词: %v", terms)
	}

	merged := mergeUniqueTitles([]string{"人生切割术", "Severance"}, []string{"人生切割术 第2季", "Severance", "生活割離術"})
	if len(merged) != 3 || merged[0] != "人生切割术" || merged[1] != "Severance" || merged[2] != "生活割離術" {
		t.Fatalf("mergeUniqueTitles = %v", merged)
	}

	if got := bridgeMediaKind(ParsedQuery{MediaType: "movie"}); got != "movie" {
		t.Fatalf("movie => %q", got)
	}
	if got := bridgeMediaKind(ParsedQuery{MediaType: "anime", DurationSec: 3600}); got != "movie" {
		t.Fatalf("动画电影 => %q", got)
	}
	if got := bridgeMediaKind(ParsedQuery{MediaType: "anime", DurationSec: 1440}); got != "tv" {
		t.Fatalf("动画剧集 => %q", got)
	}
	if got := bridgeMediaKind(ParsedQuery{MediaType: "tv"}); got != "tv" {
		t.Fatalf("tv => %q", got)
	}
}

func TestAliasTitleCoreMatchingInConfidence(t *testing.T) {
	req := MatchRequest{Title: "Severance", MediaType: "tv", Year: 2022, OriginalTitle: "Severance", Episode: 1, DurationSec: 2900}
	pq := ParseMatchQuery(req)
	pq.AltTitles = []string{"人生切割术", "生活割離術"}
	cand := AnimeCandidate{Provider: "aiyifan", Title: "人生切割术", MediaType: "tv", Year: 2022, Score: 90}
	if score, reject := candidateConfidence(pq, cand); reject != "" || score < 70 {
		t.Fatalf("标题桥别名应命中: score=%d reject=%q", score, reject)
	}
	// 冒号衍生剧不应因别名核心相同而命中。
	spin := AnimeCandidate{Provider: "aiyifan", Title: "人生切割术：特别企划", MediaType: "tv", Year: 2022, Score: 90}
	if score, reject := candidateConfidence(pq, spin); reject == "" {
		t.Fatalf("衍生剧应被拒绝，got score=%d", score)
	}
}
