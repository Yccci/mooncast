package danmaku

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mooncast/internal/database"
)

func TestLoadUnconfigured(t *testing.T) {
	db := openTestDB(t)
	svc := NewService(db, slog.Default())
	res := svc.Load(context.Background(), LoadRequest{Title: "庆余年", FileName: "庆余年.S01E01.mkv"})
	if res.Enabled || res.Configured || res.Matched {
		t.Fatalf("expected disabled empty result, got %+v", res)
	}
	if res.Comments == nil {
		t.Fatal("comments must be a JSON array, not null")
	}
}

func TestLoadFetchesCommentJSONNeverASS(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	var commentQuery string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path+"?"+r.URL.RawQuery)
		mu.Unlock()
		if strings.Contains(r.URL.Path, "/api/v2/match") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"isMatched": true,
				"matches": []map[string]any{{
					"episodeId":    10001,
					"animeTitle":   "庆余年",
					"episodeTitle": "S01E01",
				}},
			})
			return
		}
		if strings.Contains(r.URL.Path, "/api/v2/comment/") {
			commentQuery = r.URL.RawQuery
			if r.URL.Query().Get("format") != "json" {
				t.Errorf("comment fetch must request format=json, got %q", r.URL.RawQuery)
			}
			if strings.Contains(strings.ToLower(r.URL.RawQuery), "ass") {
				t.Errorf("comment fetch must not request ASS, got %q", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"count": 2,
				"comments": []map[string]any{
					{"p": "1.5,1,16777215", "m": "范闲来了"},
					{"p": "2.0,5,16711680", "m": "顶部弹幕"},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(upstream.Close)

	db := openTestDB(t)
	ctx := context.Background()
	if err := db.SetSettingsBatch(ctx, map[string]string{
		settingEnabled: "1",
		settingBase:    upstream.URL,
		settingToken:   "87654321",
	}); err != nil {
		t.Fatal(err)
	}
	svc := NewService(db, slog.Default())
	res := svc.Load(ctx, LoadRequest{Title: "庆余年", FileName: "庆余年.S01E01.mkv"})
	if !res.Enabled || !res.Matched || res.EpisodeID != 10001 {
		t.Fatalf("unexpected load result: %+v", res)
	}
	if res.Count != 2 || len(res.Comments) != 2 {
		t.Fatalf("comments: %+v", res.Comments)
	}
	if res.Comments[0].Text != "范闲来了" || res.Comments[0].Mode != 1 {
		t.Fatalf("first comment: %+v", res.Comments[0])
	}
	if res.Comments[1].Mode != 5 || res.Comments[1].Color != 16711680 {
		t.Fatalf("top comment: %+v", res.Comments[1])
	}
	if commentQuery != "format=json" {
		t.Fatalf("comment query = %q", commentQuery)
	}
	mu.Lock()
	joined := strings.Join(paths, "\n")
	mu.Unlock()
	if !strings.Contains(joined, "/87654321/api/v2/match") {
		t.Fatalf("match path missing token prefix: %s", joined)
	}
	if !strings.Contains(joined, "/87654321/api/v2/comment/10001") {
		t.Fatalf("comment path missing: %s", joined)
	}
	if strings.Contains(strings.ToLower(joined), "ass") {
		t.Fatalf("ASS leaked into upstream paths: %s", joined)
	}
}

func TestLoadDisabledStillConfigured(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("disabled load must not hit upstream: %s", r.URL)
		io.WriteString(w, "{}")
	}))
	t.Cleanup(upstream.Close)
	db := openTestDB(t)
	ctx := context.Background()
	_ = db.SetSettingsBatch(ctx, map[string]string{
		settingEnabled: "0",
		settingBase:    upstream.URL,
		settingToken:   "t",
	})
	res := NewService(db, slog.Default()).Load(ctx, LoadRequest{FileName: "x.mkv"})
	if res.Enabled || !res.Configured {
		t.Fatalf("got %+v", res)
	}
}

func TestParseP(t *testing.T) {
	tm, mode, color := parseP("12.5,4,255")
	if tm != 12.5 || mode != 4 || color != 255 {
		t.Fatalf("got %v %v %v", tm, mode, color)
	}
}

func TestBuildMatchFileName(t *testing.T) {
	tests := []struct {
		title, file, want string
	}{
		{"庆余年", "01.mkv", "庆余年 第1集"},
		{"庆余年", "E01.mkv", "庆余年 第1集"},
		{"庆余年", "第12集.mkv", "庆余年 第12集"},
		{"庆余年", "庆余年.S01E01.mkv", "庆余年.S01E01.mkv"},
		{"流浪地球 豆瓣评分：7.9 蓝光珍藏版", "4K.mkv", "流浪地球"},
		{"流浪地球", "流浪地球.2019.1080p.mkv", "流浪地球.2019.1080p.mkv"},
		{"", "01.mkv", "01.mkv"},
	}
	for _, tc := range tests {
		got := buildMatchFileName(tc.title, tc.file)
		if got != tc.want {
			t.Fatalf("buildMatchFileName(%q, %q) = %q, want %q", tc.title, tc.file, got, tc.want)
		}
	}
}

func TestLoadUsesTVAndMovieSearchNames(t *testing.T) {
	var mu sync.Mutex
	var matchNames []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/api/v2/match") {
			var body struct {
				FileName string `json:"fileName"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			matchNames = append(matchNames, body.FileName)
			mu.Unlock()
			if body.FileName == "庆余年 第1集" || body.FileName == "流浪地球" {
				title, ep := "流浪地球", "正片"
				if body.FileName == "庆余年 第1集" {title,ep="庆余年","第1集"}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"isMatched": true,
					"matches": []map[string]any{{
						"episodeId":    10001,
						"animeTitle":   title,
						"episodeTitle": ep,
					}},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"isMatched": false, "matches": []any{}})
			return
		}
		if strings.Contains(r.URL.Path, "/api/v2/search/episodes") {
			_ = json.NewEncoder(w).Encode(map[string]any{"animes": []any{}})
			return
		}
		if strings.Contains(r.URL.Path, "/api/v2/comment/") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"count":    1,
				"comments": []map[string]any{{"p": "1,1,16777215", "m": "ok"}},
			})
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(upstream.Close)

	db := openTestDB(t)
	ctx := context.Background()
	if err := db.SetSettingsBatch(ctx, map[string]string{
		settingEnabled: "1",
		settingBase:    upstream.URL,
		settingToken:   "tok",
	}); err != nil {
		t.Fatal(err)
	}
	svc := NewService(db, slog.Default())

	tv := svc.Load(ctx, LoadRequest{Title: "庆余年", FileName: "01.mkv"})
	if !tv.Matched || tv.EpisodeID != 10001 {
		t.Fatalf("tv load: %+v", tv)
	}
	movie := svc.Load(ctx, LoadRequest{Title: "流浪地球 豆瓣评分：7.9 蓝光珍藏版", FileName: "4K.mkv"})
	if !movie.Matched || movie.EpisodeID != 10001 {
		t.Fatalf("movie load: %+v", movie)
	}

	mu.Lock()
	defer mu.Unlock()
	if !containsExact(matchNames, "庆余年 第1集") {
		t.Fatalf("tv match used %q, want 庆余年 第1集", matchNames)
	}
	if containsExact(matchNames, "01.mkv") {
		t.Fatalf("must not match on raw 01.mkv: %v", matchNames)
	}
	if !containsExact(matchNames, "流浪地球") {
		t.Fatalf("movie match used %q, want 流浪地球", matchNames)
	}
}

func containsExact(ss []string, want string) bool {
	for _, s := range ss {
		if s == want {
			return true
		}
	}
	return false
}

func TestLoadSearchEpisodesFallback(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/api/v2/match") {
			_ = json.NewEncoder(w).Encode(map[string]any{"isMatched": false, "matches": []any{}})
			return
		}
		if strings.Contains(r.URL.Path, "/api/v2/search/episodes") {
			if r.URL.Query().Get("anime") != "庆余年" || r.URL.Query().Get("episode") != "1" {
				t.Errorf("search query = %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"animes": []map[string]any{{
					"animeTitle": "庆余年",
					"episodes": []map[string]any{{
						"episodeId":    20002,
						"episodeTitle": "第1集",
					}},
				}},
			})
			return
		}
		if strings.Contains(r.URL.Path, "/api/v2/comment/") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"count":    1,
				"comments": []map[string]any{{"p": "1,1,16777215", "m": "fallback"}},
			})
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(upstream.Close)
	db := openTestDB(t)
	ctx := context.Background()
	_ = db.SetSettingsBatch(ctx, map[string]string{
		settingEnabled: "1",
		settingBase:    upstream.URL,
		settingToken:   "tok",
	})
	res := NewService(db, slog.Default()).Load(ctx, LoadRequest{Title: "庆余年", FileName: "01.mkv"})
	if !res.Matched || res.EpisodeID != 20002 {
		t.Fatalf("search fallback: %+v", res)
	}
	if res.Count != 1 || res.Comments[0].Text != "fallback" {
		t.Fatalf("comments: %+v", res.Comments)
	}
}

func openTestDB(t *testing.T) *database.DB {
	t.Helper()
	db, err := database.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestConnectionRejectsInvalidResponsesAndDoesNotLeakToken(t *testing.T) {
	db := openTestDB(t)
	svc := NewService(db, slog.Default())
	for _, tc := range []struct { name string; status int; body string; ok bool }{
		{"no match",200,`{"success":true,"isMatched":false,"matches":[]}`,true},
		{"not an api",200,`{"hello":"world"}`,false},
		{"html",200,"<html>hello</html>",false},
		{"forbidden",403,"secret-token",false},
		{"business error",200,`{"success":false,"errorCode":1,"errorMessage":"secret-token"}`,false},
	} {
		t.Run(tc.name,func(t *testing.T){
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w,tc.body)
			}))
			defer server.Close()
			result := svc.TestConnection(context.Background(),server.URL,"secret-token")
			if result.OK != tc.ok || result.HTTPStatus != tc.status || strings.Contains(result.Message,"secret-token") {
				t.Fatalf("unexpected result: %+v",result)
			}
		})
	}
}

func TestDanmakuIgnoresGlobalSearchProxy(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)

	var proxyCalls atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyCalls.Add(1)
		http.Error(w, "search proxy cannot reach Docker service", http.StatusBadGateway)
	}))
	defer proxy.Close()
	proxyURL, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatal(err)
	}

	// Reproduce PanSou's global proxy configuration without modifying the
	// original transport or its shared connection pool.
	original := http.DefaultTransport
	global := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	http.DefaultTransport = global
	defer func() {
		http.DefaultTransport = original
		global.CloseIdleConnections()
	}()

	var matches, comments atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/match":
			matches.Add(1)
			_, _ = io.WriteString(w, `{"success":true,"isMatched":true,"matches":[{"episodeId":23,"animeTitle":"测试 第一季","episodeTitle":"第23集"}]}`)
		case "/api/v2/comment/23":
			comments.Add(1)
			_, _ = io.WriteString(w, `{"comments":[{"p":"1,1,16777215","m":"直连成功"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	if err := db.SetSettingsBatch(ctx, map[string]string{
		settingEnabled: "1",
		settingBase: upstream.URL,
	}); err != nil {
		t.Fatal(err)
	}

	// Verify the poisoned default transport really returns 502.
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Get(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("global client status = %d, want 502", resp.StatusCode)
	}

	svc := NewService(db, slog.Default())
	defer svc.client.CloseIdleConnections()
	if svc.client.Timeout != 30*time.Second {
		t.Fatalf("timeout = %s, want 30s", svc.client.Timeout)
	}
	transport, ok := svc.client.Transport.(*http.Transport)
	if !ok || transport == global || transport.Proxy != nil {
		t.Fatal("danmaku client must use its own direct transport")
	}
	probe := svc.TestConnection(ctx, upstream.URL, "")
	if !probe.OK || probe.HTTPStatus != 200 {
		t.Fatalf("connection test: %+v", probe)
	}
	load := svc.Load(ctx, LoadRequest{FileName: "测试.S01E23.mkv"})
	if !load.Matched || load.EpisodeID != 23 || load.Count != 1 {
		t.Fatalf("load: %+v", load)
	}
	if proxyCalls.Load() != 1 || matches.Load() != 2 || comments.Load() != 1 {
		t.Fatalf("unexpected routing: proxy=%d match=%d comment=%d", proxyCalls.Load(), matches.Load(), comments.Load())
	}
}

func TestLoadKeepsWholeEpisode(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/match":
			_, _ = io.WriteString(w, `{"matches":[{"episodeId":23,"animeTitle":"测试 第一季","episodeTitle":"第23集"}]}`)
		case "/api/v2/comment/23":
			items := make([]map[string]any, 10001)
			for i := range items {
				items[i] = map[string]any{"time":i,"text":"弹幕"}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"comments":items})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	if err := db.SetSetting(ctx, settingBase, server.URL); err != nil { t.Fatal(err) }
	svc := NewService(db, slog.Default())
	defer svc.client.CloseIdleConnections()
	res := svc.Load(ctx, LoadRequest{FileName:"测试.S01E23.mkv"})
	if res.Count != 10001 || len(res.Comments) != 10001 || res.Comments[10000].Time != 10000 {
		t.Fatalf("whole episode truncated: count=%d", res.Count)
	}
}


func TestLoadRuntimeLogsAndCacheSources(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/api/v2/match"):
			_, _ = io.WriteString(w, `{"isMatched":false,"matches":[]}`)
		case strings.HasSuffix(r.URL.Path, "/api/v2/search/episodes"):
			_, _ = io.WriteString(w, `{"animes":[{"animeTitle":"测试剧","episodes":[{"episodeId":42,"episodeTitle":"第1集"}]}]}`)
		case strings.HasSuffix(r.URL.Path, "/api/v2/comment/42"):
			_, _ = io.WriteString(w, `{"comments":[{"p":"1,1,16777215","m":"private-comment-body"}]}`)
		default:
			http.NotFound(w,r)
		}
	}))
	defer upstream.Close()
	if err := db.SetSettingsBatch(ctx,map[string]string{settingEnabled:"1",settingBase:upstream.URL,settingToken:"private-api-token"});err!=nil{t.Fatal(err)}
	var logs bytes.Buffer
	svc := NewService(db,slog.New(slog.NewTextHandler(&logs,nil)))
	req := LoadRequest{Title:"测试剧",FileName:"01.mkv"}
	for i:=0;i<2;i++ {
		res:=svc.Load(ctx,req)
		if !res.Matched || res.Count!=1 {t.Fatalf("load %d: %+v",i,res)}
	}
	output:=logs.String()
	for _, want:=range []string{"弹幕服务","开始匹配弹幕","尝试影视名称匹配","弹幕匹配成功","match_method=title_episode","match_source=upstream","match_source=cache","开始拉取弹幕 JSON","弹幕加载成功","命中弹幕缓存","comment_source=cache","comment_ms=","match_ms=","count=1"} {
		if !strings.Contains(output,want){t.Fatalf("missing %q in %s",want,output)}
	}
	for _, secret:=range []string{"private-api-token","private-comment-body",upstream.URL} {
		if strings.Contains(output,secret){t.Fatalf("secret leaked: %s",secret)}
	}
	if strings.Count(output,"开始拉取弹幕 JSON")!=1 {t.Fatalf("expected one upstream download: %s",output)}
}


func TestVarietyMatchRejectsWrongSeasonAndEpisode(t *testing.T) {
	ctx:=context.Background()
	db:=openTestDB(t)
	var matches,downloads atomic.Int32
	upstream:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		switch r.URL.Path {
		case "/api/v2/match":
			matches.Add(1)
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["fileName"]!="现在就出发 第四季 第7期上" {t.Errorf("query=%v",body["fileName"])}
			_,_=io.WriteString(w,`{"matches":[{"episodeId":11410,"animeTitle":"现在就出发 第一季(2023)【综艺】from tencent","episodeTitle":"【qq】 第3期上：沈腾携显眼包开启水上大作战"}]}`)
		case "/api/v2/search/episodes":
			if r.URL.Query().Get("anime")!="现在就出发 第四季" {t.Errorf("anime=%s",r.URL.Query().Get("anime"))}
			_,_=io.WriteString(w,`{"animes":[{"animeTitle":"现在就出发 第四季(2026)【综艺】from tencent","episodes":[{"episodeId":41,"episodeTitle":"第7期下"},{"episodeId":42,"episodeTitle":"第7期上：泰国限定皮肤上线"},{"episodeId":43,"episodeTitle":"第3期上"}]}]}`)
		case "/api/v2/comment/42":
			downloads.Add(1)
			_,_=io.WriteString(w,`{"comments":[{"p":"1,1,16777215","m":"correct"}]}`)
		default: t.Errorf("unexpected request %s",r.URL.Path);http.NotFound(w,r)
		}
	}))
	defer upstream.Close()
	if err:=db.SetSettingsBatch(ctx,map[string]string{settingEnabled:"1",settingBase:upstream.URL});err!=nil{t.Fatal(err)}
	svc:=NewService(db,slog.Default())
	req:=LoadRequest{Title:"现在就出发 第四季",FileName:"2026.11.21.第7期上：泰国限定皮肤上线，沈腾变沈公公？.mkv"}
	for i:=0;i<2;i++ {
		res:=svc.Load(ctx,req)
		if !res.Matched||res.EpisodeID!=42||res.Count!=1 {t.Fatalf("load=%+v",res)}
	}
	if matches.Load()!=1||downloads.Load()!=1 {t.Fatal("validated result not cached")}
}


func TestRejectedDanmakuMatchNeverDownloadsOrCaches(t *testing.T) {
	ctx:=context.Background()
	db:=openTestDB(t)
	var attempts atomic.Int32
	upstream:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		switch r.URL.Path {
		case "/api/v2/match":
			attempts.Add(1)
			_,_=io.WriteString(w,`{"matches":[{"episodeId":11410,"animeTitle":"现在就出发 第一季","episodeTitle":"第3期上"}]}`)
		case "/api/v2/search/episodes":
			_,_=io.WriteString(w,`{"animes":[{"animeTitle":"现在就出发 第四季","episodes":[{"episodeId":44,"episodeTitle":"第7期下"}]}]}`)
		default:
			t.Errorf("rejected candidate requested: %s",r.URL.Path)
			http.NotFound(w,r)
		}
	}))
	defer upstream.Close()
	if err:=db.SetSettingsBatch(ctx,map[string]string{settingEnabled:"1",settingBase:upstream.URL});err!=nil{t.Fatal(err)}
	svc:=NewService(db,slog.Default())
	for i:=0;i<2;i++ {
		res:=svc.Load(ctx,LoadRequest{Title:"现在就出发 第四季",FileName:"第7期上.mkv"})
		if res.Matched||res.Count!=0||res.Message!="未匹配到弹幕" {t.Fatalf("unexpected result %+v",res)}
	}
	if attempts.Load()!=2 {t.Fatal("rejected match was cached")}
}


func TestLogMatchCandidateDiagnosticsIncludesCandidateDetails(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	id := makeMatchIdentity("现在就出发 第四季", "第7期上.mkv")
	candidates := []matchHit{
		{EpisodeID: 11410, AnimeTitle: "现在就出发 第一季(2023)【综艺】from tencent", EpisodeTitle: "【qq】 第3期上：沈腾携显眼包开启水上大作战"},
		{EpisodeID: 11411, AnimeTitle: "现在就出发 第四季(2026)【综艺】from tencent", EpisodeTitle: "第7期下"},
		{EpisodeID: 11412, AnimeTitle: "现在就出发 第四季(2026)【综艺】from tencent", EpisodeTitle: "第7期上"},
		{EpisodeID: 11413, AnimeTitle: "现在就出发 第四季(2026)【综艺】from tencent", EpisodeTitle: "第7期上"},
	}
	safe := func(value string) string { return safeDanmakuLogText(value) }
	if got := logMatchCandidateDiagnostics(log, "title_episode", id, candidates, safe); got.EpisodeID != 0 {
		t.Fatalf("ambiguous candidates unexpectedly selected: %+v", got)
	}
	output := logs.String()
	for _, want := range []string{
		"弹幕候选匹配诊断", "outcome=ambiguous", "candidate_count=4",
		"expected_season=4", "expected_episode=7", "expected_part=上",
		"episode_id=11410", "candidate_season=1", "candidate_episode=3",
		"decision=season_mismatch", "episode_id=11411", "decision=part_mismatch",
		"episode_id=11412", "decision=ambiguous", "episode_id=11413",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("missing %q in logs:\n%s", want, output)
		}
	}
}
