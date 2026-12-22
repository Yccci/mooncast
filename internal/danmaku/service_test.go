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

func openTestDB(t *testing.T) *database.DB {
	t.Helper()
	db, err := database.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}
