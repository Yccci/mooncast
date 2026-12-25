package danmaku

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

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
		{"庆余年", "01.mkv", "庆余年.S01E01"},
		{"庆余年", "E01.mkv", "庆余年.S01E01"},
		{"庆余年", "第12集.mkv", "庆余年.S01E12"},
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
			if body.FileName == "庆余年.S01E01" || body.FileName == "流浪地球" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"isMatched": true,
					"matches": []map[string]any{{
						"episodeId":    10001,
						"animeTitle":   "hit",
						"episodeTitle": "ep",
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
	if !containsExact(matchNames, "庆余年.S01E01") {
		t.Fatalf("tv match used %q, want 庆余年.S01E01", matchNames)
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
