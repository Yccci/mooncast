package danmaku

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestAiyifanMediaType(t *testing.T) {
	cases := []struct {
		mediaType, mediaID, want string
	}{
		{"电影", "", "movie"},
		{"电视剧", "", "tv"},
		{"短剧", "", "tv"},
		{"综艺", "", "variety"},
		{"动漫", "", "anime"},
		{"", "7812_0,1,4,146", "tv"},
		{"", "7812_0,1,3,146", "movie"},
		{"", "7812_0,1,5,146", "variety"},
		{"", "7812_0,1,8,146", "tv"},
		{"", "7812_0,1,9,146", ""},
		{"", "bad", ""},
	}
	for _, tc := range cases {
		if got := aiyifanMediaType(tc.mediaType, tc.mediaID); got != tc.want {
			t.Fatalf("aiyifanMediaType(%q,%q) = %q, want %q", tc.mediaType, tc.mediaID, got, tc.want)
		}
	}
}

func TestParseAiyifanEpisodeID(t *testing.T) {
	mediaKey, videoID, videoType, ok := parseAiyifanEpisodeID(" mk-1 | 555 | 2 ")
	if !ok || mediaKey != "mk-1" || videoID != "555" || videoType != "2" {
		t.Fatalf("解析结果 = %q %q %q %t", mediaKey, videoID, videoType, ok)
	}
	for _, bad := range []string{"", "mk-1|555", "mk-1||1", "|555|1", "mk-1|555|1|extra"} {
		if _, _, _, ok := parseAiyifanEpisodeID(bad); ok {
			t.Fatalf("应拒绝无效分集标识 %q", bad)
		}
	}
}

func TestAiyifanProviderChain(t *testing.T) {
	const (
		pub1, priv1 = "pub-one", "priv-one"
		pub2, priv2 = "pub-two", "priv-two"
	)
	var mu sync.Mutex
	configCalls := 0
	staleOnce := true

	checkHeaders := func(r *http.Request) bool {
		return r.Header.Get("User-Agent") == "okhttp-okgo/jeasonlzy" &&
			r.Header.Get("BundleId") == "com.cqcsy.ifvod" &&
			r.Header.Get("AppVersion") == "1.7.8" &&
			r.Header.Get("x-timestamp") != ""
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !checkHeaders(r) {
			t.Errorf("缺少 App 公共请求头: %v", r.Header)
			http.Error(w, "bad headers", http.StatusBadRequest)
			return
		}
		ts := r.Header.Get("x-timestamp")
		mu.Lock()
		n := configCalls
		mu.Unlock()
		curPub, curPriv := pub1, priv1
		if n >= 2 {
			curPub, curPriv = pub2, priv2
		}
		verifySign := func(priv string) bool {
			return r.Header.Get("x-sign") == md5Hex(r.URL.RawQuery+ts+priv)
		}

		switch r.URL.Path {
		case "/api/home/config":
			mu.Lock()
			configCalls++
			mu.Unlock()
			if r.URL.RawQuery == "" || !strings.HasPrefix(r.URL.RawQuery, "_t=") {
				t.Errorf("配置接口 query 异常: %q", r.URL.RawQuery)
			}
			if r.Header.Get("x-pub") != "" || !verifySign(aiyifanAppPrivateKey) {
				t.Errorf("配置接口签名错误: pub=%q sign=%q", r.Header.Get("x-pub"), r.Header.Get("x-sign"))
				_, _ = w.Write([]byte(`{"ret":403,"msg":"bad sign"}`))
				return
			}
			// 第一次返回私钥字符串，之后返回字符串数组（兼容两种格式）。
			if n == 0 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ret": 200,
					"data": map[string]any{"list": map[string]any{"pConfig": map[string]any{
						"publicKey": pub1, "privateKey": priv1,
					}}},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ret": 200,
				"data": map[string]any{"list": map[string]any{"pConfig": map[string]any{
					"publicKey": pub2, "privateKey": []string{priv2},
				}}},
			})
		case "/api/List/GetTitleGetData":
			if r.Method != http.MethodPost || !strings.HasPrefix(r.URL.RawQuery, "_t=") {
				t.Errorf("搜索请求格式异常: %s?%s", r.Method, r.URL.RawQuery)
			}
			if r.Header.Get("x-pub") != curPub || !verifySign(curPriv) {
				t.Errorf("搜索签名错误: pub=%q want=%q", r.Header.Get("x-pub"), curPub)
				_, _ = w.Write([]byte(`{"ret":403,"msg":"bad sign"}`))
				return
			}
			body, _ := io.ReadAll(r.Body)
			var req struct {
				SearchCriteria string `json:"SearchCriteria"`
			}
			if json.Unmarshal(body, &req) != nil || req.SearchCriteria != "老友记 第9季" {
				t.Errorf("搜索请求体异常: %s", body)
			}
			// 模拟签名密钥轮换：第一次搜索返回非 200，客户端刷新配置后重试。
			mu.Lock()
			if staleOnce {
				staleOnce = false
				mu.Unlock()
				_, _ = w.Write([]byte(`{"ret":401,"msg":"sign expired"}`))
				return
			}
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ret":200,"msg":"success","data":{"list":[
				{"title":"老友记 第9季","mediaKey":"mk-1","mediaId":"1001_0,1,4,146","mediaType":"电视剧","episodes":[{"episodeKey":"a"},{"episodeKey":"b"}]},
				{"title":"老友记 第九季","mediaKey":"mk-2","mediaId":"1002_0,1,3,146","mediaType":""},
				{"title":"仅有 mediaId 的条目","mediaKey":"","mediaId":"1003_0,1,5,146","mediaType":""},
				{"title":"综艺特辑","mediaKey":"mk-3","mediaId":"1003_0,1,5,146","mediaType":"综艺","episodes":[{"episodeKey":"c"}]},
				{"title":"","mediaKey":"mk-4","mediaId":"1005_0,1,4,146"}
			]}}`))
		case "/api/Video/VideoChooseGather":
			if r.Method != http.MethodPost || r.Header.Get("x-pub") != curPub || !verifySign(curPriv) {
				t.Errorf("选集签名错误: pub=%q", r.Header.Get("x-pub"))
				_, _ = w.Write([]byte(`{"ret":403}`))
				return
			}
			body, _ := io.ReadAll(r.Body)
			var req struct {
				MediaKey string `json:"mediaKey"`
			}
			if json.Unmarshal(body, &req) != nil || req.MediaKey != "mk-1" {
				t.Errorf("选集请求体异常: %s", body)
			}
			_, _ = w.Write([]byte(`{"ret":200,"data":{"list":[
				{"episodeKey":"e1","episodeTitle":"01","uniqueID":555,"videoType":1},
				{"episodeKey":"e2","episodeId":777,"title":"第2集","uniqueID":"0","videoType":"2"},
				{"episodeKey":"e3","uniqueID":0,"episodeId":0},
				{"episodeKey":"e4","title":"花絮","uniqueID":888}
			]}}`))
		case "/api/Video/GetBarrages":
			if r.Method != http.MethodGet {
				t.Errorf("弹幕接口应为 GET")
			}
			q := r.URL.Query()
			if q.Get("mediaKey") != "mk-1" || q.Get("videoId") != "555" || q.Get("videoType") != "1" {
				t.Errorf("弹幕接口参数异常: %s", r.URL.RawQuery)
			}
			if r.Header.Get("x-pub") != curPub || !verifySign(curPriv) {
				t.Errorf("弹幕签名错误")
				_, _ = w.Write([]byte(`{"ret":403}`))
				return
			}
			_, _ = w.Write([]byte(`{"ret":200,"data":{"list":[
				{"contxt":"哈哈","second":1.5,"position":0,"color":"#ff0000","good":3},
				{"content":"顶部","second":10,"position":1,"color":"","good":0},
				{"contxt":"   ","second":2},
				{"contxt":"负时间","second":-1,"position":0,"color":"#00ff00"}
			]}}`))
		default:
			t.Errorf("未预期的请求 %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p := newAiyifanProvider(srv.Client())
	p.baseURL = srv.URL + "/"
	if p.Name() != "aiyifan" || p.DisplayName() != "爱壹帆" {
		t.Fatalf("源名称异常: %s/%s", p.Name(), p.DisplayName())
	}

	ctx := context.Background()
	cands, err := p.Search(ctx, " 老友记 第9季 ")
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(cands) != 4 {
		t.Fatalf("候选数量 = %d，期望 4: %+v", len(cands), cands)
	}
	first := cands[0]
	if first.Provider != "aiyifan" || first.ProviderName != "爱壹帆" || first.ExternalID != "mk-1" || first.Title != "老友记 第9季" ||
		first.MediaType != "tv" || first.Season != 9 || first.EpisodeCount != 0 || first.Channel != "电视剧" {
		t.Fatalf("首个候选异常: %+v", first)
	}
	if cands[1].MediaType != "movie" || cands[1].EpisodeCount != 1 || cands[1].ExternalID != "mk-2" {
		t.Fatalf("电影候选异常: %+v", cands[1])
	}
	// mediaKey 缺失时回退 mediaId，分类号 5 → 综艺。
	if cands[2].MediaType != "variety" || cands[2].ExternalID != "1003_0,1,5,146" {
		t.Fatalf("mediaId 回退候选异常: %+v", cands[2])
	}
	if cands[3].MediaType != "variety" || cands[3].ExternalID != "mk-3" || cands[3].Channel != "综艺" {
		t.Fatalf("综艺候选异常: %+v", cands[3])
	}
	mu.Lock()
	if configCalls != 2 {
		t.Errorf("签名失效后应刷新配置一次，configCalls=%d", configCalls)
	}
	mu.Unlock()

	eps, err := p.ListEpisodes(ctx, first)
	if err != nil {
		t.Fatalf("ListEpisodes: %v", err)
	}
	if len(eps) != 3 {
		t.Fatalf("分集数量 = %d，期望 3: %+v", len(eps), eps)
	}
	wantIDs := []string{"mk-1|555|1", "mk-1|777|2", "mk-1|888|1"}
	wantTitles := []string{"01", "第2集", "花絮"}
	for i, ep := range eps {
		if ep.EpisodeNum != i+1 || ep.EpisodeID != wantIDs[i] || ep.Title != wantTitles[i] {
			t.Fatalf("第 %d 集异常: %+v", i+1, ep)
		}
	}

	items, err := p.FetchComments(ctx, eps[0])
	if err != nil {
		t.Fatalf("FetchComments: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("弹幕数量 = %d，期望 2: %+v", len(items), items)
	}
	if items[0].TimeSec != 1.5 || items[0].Mode != ModeScroll || items[0].Color != 0xff0000 || items[0].Text != "哈哈" || items[0].Like != 3 {
		t.Fatalf("弹幕 1 异常: %+v", items[0])
	}
	if items[1].TimeSec != 10 || items[1].Mode != ModeTop || items[1].Color != DefaultColorRGB || items[1].Text != "顶部" {
		t.Fatalf("弹幕 2 异常: %+v", items[1])
	}

	// 无效分集标识直接报错，不发请求。
	if _, err := p.FetchComments(ctx, EpisodeCandidate{EpisodeID: "bad"}); err == nil {
		t.Fatal("无效分集标识应报错")
	}
	if _, err := p.ListEpisodes(ctx, AnimeCandidate{ExternalID: ""}); err == nil {
		t.Fatal("缺少作品标识应报错")
	}
	// 空关键词不发请求。
	if rows, err := p.Search(ctx, "   "); err != nil || len(rows) != 0 {
		t.Fatalf("空关键词应返回空，got %v %v", rows, err)
	}
}

func TestAiyifanProviderConfigFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream down", http.StatusBadGateway)
	}))
	defer srv.Close()
	p := newAiyifanProvider(srv.Client())
	p.baseURL = srv.URL + "/"
	if _, err := p.Search(context.Background(), "老友记"); err == nil {
		t.Fatal("配置接口失败时搜索应返回错误")
	}
}
