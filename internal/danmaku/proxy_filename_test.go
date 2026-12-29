package danmaku

import (
	"net/http"
	"testing"
	"time"
)

func TestSetProxyURLAndProxyFunction(t *testing.T) {
	s := NewService(t.TempDir(), nil)
	if got := s.ProxyURL(); got != "" {
		t.Fatalf("default proxy = %q, want empty", got)
	}
	req, err := http.NewRequest(http.MethodGet, "https://api.bgm.tv/", nil)
	if err != nil {
		t.Fatal(err)
	}
	if u, err := s.proxyFunction(req); err != nil || u != nil {
		t.Fatalf("default proxy func = (%v, %v), want (nil, nil)", u, err)
	}

	// 预先放入搜索缓存与熔断状态，确认修改代理后立即失效。
	s.scheduler.searches = map[string]searchEntry{"animeko\x00穹庐下的魔女": {until: time.Now().Add(time.Hour)}}
	s.scheduler.health = map[string]sourceHealth{"animeko": {failures: 2, until: time.Now().Add(time.Minute)}}

	s.SetProxyURL(" http://192.168.0.10:7890 ")
	if got := s.ProxyURL(); got != "http://192.168.0.10:7890" {
		t.Fatalf("proxy = %q, want trimmed url", got)
	}
	u, err := s.proxyFunction(req)
	if err != nil || u == nil || u.String() != "http://192.168.0.10:7890" {
		t.Fatalf("proxy func = (%v, %v), want proxy url", u, err)
	}
	if len(s.scheduler.searches) != 0 || len(s.scheduler.health) != 0 {
		t.Fatalf("proxy change should reset search cache and health, got searches=%d health=%d",
			len(s.scheduler.searches), len(s.scheduler.health))
	}

	// 清空留白恢复直连
	s.SetProxyURL("   ")
	if got := s.ProxyURL(); got != "" {
		t.Fatalf("cleared proxy = %q, want empty", got)
	}
	if u, err := s.proxyFunction(req); err != nil || u != nil {
		t.Fatalf("cleared proxy func = (%v, %v), want (nil, nil)", u, err)
	}

	// 非法地址回退直连，不能让每次请求都因代理报错。
	s.SetProxyURL("://bad")
	if got := s.ProxyURL(); got != "" {
		t.Fatalf("invalid proxy = %q, want empty fallback", got)
	}
}

func TestParseBracketEpisodeFromFileName(t *testing.T) {
	cases := []struct {
		name     string
		req      MatchRequest
		wantEp   int
		wantType string
	}{
		{
			name:     "fansub bracket episode",
			req:      MatchRequest{Title: "穹庐下的魔女", FileName: "[MAI] Tenmaku no Jaadugar [01][WebRip 2160p HEVC-10bit AAC ASSx2].mkv"},
			wantEp:   1,
			wantType: "tv",
		},
		{
			name:     "fansub two digit bracket episode",
			req:      MatchRequest{Title: "穹庐下的魔女", FileName: "[MAI] Tenmaku no Jaadugar [12][WebRip 2160p HEVC-10bit AAC ASSx2].mkv"},
			wantEp:   12,
			wantType: "tv",
		},
		{
			name:     "bracket episode after chinese title",
			req:      MatchRequest{Title: "某番", FileName: "[字幕组] 某番 [03][1080p].mp4"},
			wantEp:   3,
			wantType: "tv",
		},
		{
			name:     "year bracket skipped",
			req:      MatchRequest{Title: "某番", FileName: "[2026] 某番 [04][WEB-DL].mkv"},
			wantEp:   4,
			wantType: "tv",
		},
		{
			name:     "resolution bracket skipped",
			req:      MatchRequest{Title: "某番", FileName: "[Group] 某番 [1080][05].mkv"},
			wantEp:   5,
			wantType: "tv",
		},
		{
			name:     "revision suffix v2",
			req:      MatchRequest{Title: "某番", FileName: "[Group] 某番 [06v2][1080p].mkv"},
			wantEp:   6,
			wantType: "tv",
		},
		{
			name:     "movie bracket number is not episode",
			req:      MatchRequest{Title: "某电影", FileName: "某电影 [01][1080p].mkv", MediaType: "movie"},
			wantEp:   0,
			wantType: "movie",
		},
		{
			name:     "explicit episode wins over bracket",
			req:      MatchRequest{Title: "某番", FileName: "[Group] 某番 第10集 [02][1080p].mkv"},
			wantEp:   10,
			wantType: "tv",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pq := ParseMatchQuery(tc.req)
			if pq.Episode != tc.wantEp {
				t.Fatalf("episode = %d, want %d", pq.Episode, tc.wantEp)
			}
			if pq.MediaType != tc.wantType {
				t.Fatalf("media type = %q, want %q", pq.MediaType, tc.wantType)
			}
		})
	}
}

// 网盘预览场景：客户端只传 title + 文件名（无 media_type / duration），
// 修复括号集号解析后应推断为 tv，动漫倾向为「可能动漫」，并与普通源并行参与候选评分。
func TestBracketEpisodeInfersTvAnimeAffinity(t *testing.T) {
	pq := ParseMatchQuery(MatchRequest{
		Title:    "穹庐下的魔女",
		FileName: "[MAI] Tenmaku no Jaadugar [01][WebRip 2160p HEVC-10bit AAC ASSx2].mkv",
	})
	if pq.Episode != 1 || pq.MediaType != "tv" {
		t.Fatalf("episode=%d mediaType=%q, want 1/tv", pq.Episode, pq.MediaType)
	}
	if got := queryAnimeAffinity(pq); got != animeAffinityMaybe {
		t.Fatalf("anime affinity = %d, want maybe", got)
	}
}
