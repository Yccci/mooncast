package danmaku

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestEditionMatchAndCacheIsolation(t *testing.T) {
	req := MatchRequest{Title: "测试综艺", FileName: "2026.11.21.第7期上：节目标题.mkv"}
	pq := ParseMatchQuery(req)
	if pq.MediaType != "variety" || pq.edition.Date != 20261121 || pq.edition.Segment != "上" || pq.Episode != 7 {
		t.Fatalf("bad edition: %+v", pq)
	}
	eps := []EpisodeCandidate{
		{EpisodeID: "lower", Title: "20261121 第7期（下）"},
		{EpisodeID: "extra", Title: "第7期上 加更版"},
		{EpisodeID: "wrong", Title: "2026-11-20 第7期上"},
		{EpisodeID: "right", Title: "20261121 第7期（上）"},
	}
	if ep, ok := PickTargetEpisode(eps, pq); !ok || ep.EpisodeID != "right" {
		t.Fatalf("wrong episode: %+v", ep)
	}
	if _, ok := PickTargetEpisode(eps[:3], pq); ok {
		t.Fatal("must not cross editions")
	}
	key := matchCacheKey(pq, req)
	req.FileName = "2026.11.21.第7期下.mkv"
	if key == matchCacheKey(ParseMatchQuery(req), req) {
		t.Fatal("shared cache across segments")
	}
}

func TestEditionDates(t *testing.T) {
	for _, tc := range []struct {
		title string
		want  int
	}{
		{"2026.11.21.第7期上：节目标题.mkv", 20261121},
		{"20261121 第7期（上）", 20261121},
		{"2026-11-20 第7期上", 20261120},
		{"2026年11月21日", 20261121},
		{"2026/1/9", 20260109},
		{"2026_12_31", 20261231},
		{"2024-02-29", 20240229},
		{"2026-02-29", 0},
		{"20261321", 0},
		{"2026.11", 0},
		{"2026112", 0},
		{"2026.00.21", 0},
		{"2026-04-31", 0},
		{"120261121", 0},
		{"202611211", 0},
	} {
		if got := parseEdition(tc.title).Date; got != tc.want {
			t.Errorf("%q got %d want %d", tc.title, got, tc.want)
		}
	}
}

func TestDateSegmentEditionMatching(t *testing.T) {
	pq := ParseMatchQuery(MatchRequest{Title: "现在就出发 第四季", FileName: "2026.11.21.第7期上：节目标题.mkv", MediaType: "variety"})
	for _, title := range []string{"20261121上", "20261121期 上", "20261121期（上）", "2026-11-21期（上）", "2026.11.21上集", "2026年11月21日上", "20261121期 第7期上"} {
		ep := EpisodeCandidate{Title: title, EpisodeNum: 14}
		got := parseEdition(title)
		if got.Date != 20261121 || got.Segment != "上" || (got.Issue != 0 && got.Issue != 7) {
			t.Fatalf("incorrect edition %q: %+v", title, got)
		}
		if _, ok := PickTargetEpisode([]EpisodeCandidate{ep}, pq); !ok {
			t.Fatalf("missed %q", title)
		}
	}
	for _, title := range []string{"20261121下", "20261121", "20261121上线", "20261121期（下）", "20261120上", "20261121期 第8期上", "20261121上 加更"} {
		if _, ok := PickTargetEpisode([]EpisodeCandidate{{Title: title, EpisodeNum: 7}}, pq); ok {
			t.Fatalf("accepted wrong edition %q", title)
		}
	}
	ep := EpisodeCandidate{Title: "泰国限定皮肤上线", alternateTitle: "20261121期（上）", EpisodeNum: 14}
	if _, ok := PickTargetEpisode([]EpisodeCandidate{ep}, pq); !ok {
		t.Fatal("lost alternate title")
	}
	ep.Title = "第7期下"
	if _, ok := PickTargetEpisode([]EpisodeCandidate{ep}, pq); ok {
		t.Fatal("accepted contradictory title")
	}
	ep.Title = "第7期上"
	ep.alternateTitle = "20261121期（上） 加更"
	if _, ok := PickTargetEpisode([]EpisodeCandidate{ep}, pq); ok {
		t.Fatal("accepted alternate special edition")
	}
}

func TestSeriesIdentityFormat(t *testing.T) {
	req := MatchRequest{Viewer: 12, LibraryIdentity: "lib", MediaKey: "media"}
	pq := ParsedQuery{NormCore: "title", MediaType: "tv", Year: 2026, Season: 4, part: 2}
	want := "12/\"lib\"/\"media\"/\"title\"/\"tv\"/2026/4/2"
	if got := seriesIdentity(pq, req); got != want {
		t.Fatalf("bad identity: %q, want %q", got, want)
	}
}

func TestEditionSegmentFormats(t *testing.T) {
	for _, title := range []string{"第7期上：节目标题", "第7期（上集）", "7期·上半场", "20261121 第7期【上篇】"} {
		e := parseEdition(title)
		if e.Issue != 7 || e.Segment != "上" {
			t.Fatalf("edition %q: %+v", title, e)
		}
	}
	if e := parseEdition("第7期上线"); e.Segment != "" {
		t.Fatalf("misread ordinary title: %+v", e)
	}
	if !manualSearchTypeAllowed("variety", "tv") || manualSearchTypeAllowed("variety", "movie") {
		t.Fatal("variety type compatibility")
	}
}

type scriptedProvider struct {
	name     string
	delay    time.Duration
	onSearch func(term string)
	search   func(term string) []AnimeCandidate
	eps      []EpisodeCandidate
	comments func() []Comment
}

func (p scriptedProvider) Name() string        { return p.name }
func (p scriptedProvider) DisplayName() string { return p.name }

func (p scriptedProvider) Search(ctx context.Context, keyword string) ([]AnimeCandidate, error) {
	if p.delay > 0 {
		timer := time.NewTimer(p.delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	if p.onSearch != nil {
		p.onSearch(keyword)
	}
	if p.search == nil {
		return nil, nil
	}
	return p.search(keyword), nil
}

func (p scriptedProvider) ListEpisodes(context.Context, AnimeCandidate) ([]EpisodeCandidate, error) {
	return p.eps, nil
}

func (p scriptedProvider) FetchComments(context.Context, EpisodeCandidate) ([]Comment, error) {
	if p.comments == nil {
		return nil, nil
	}
	return p.comments(), nil
}

func scriptedComments(prefix string, n int, span float64) []Comment {
	out := make([]Comment, 0, n)
	for i := 1; i <= n; i++ {
		sec := span * float64(i) / float64(n+1)
		out = append(out, Comment{TimeSec: sec, Mode: ModeScroll, Text: fmt.Sprintf("%s弹幕%d", prefix, i)})
	}
	return out
}

func TestSearchFallbackAfterMissingEpisode(t *testing.T) {
	var mu sync.Mutex
	var terms []string
	record := func(term string) {
		mu.Lock()
		terms = append(terms, term)
		mu.Unlock()
	}
	missing := scriptedProvider{
		name:     "missing",
		onSearch: record,
		search: func(string) []AnimeCandidate {
			return []AnimeCandidate{{Provider: "missing", ExternalID: "one", Title: "测试", MediaType: "tv", Year: 2026, EpisodeCount: 10}}
		},
		eps:      []EpisodeCandidate{{EpisodeNum: 1, EpisodeID: "m1", Title: "第1集", DurationSec: 1200}},
		comments: func() []Comment { return scriptedComments("m", 60, 1100) },
	}
	good := scriptedProvider{
		name:     "good",
		onSearch: record,
		search: func(term string) []AnimeCandidate {
			if term != "Sample" {
				return nil
			}
			return []AnimeCandidate{{Provider: "good", ExternalID: "two", Title: "Sample", MediaType: "tv", Year: 2026, EpisodeCount: 10}}
		},
		eps:      []EpisodeCandidate{{EpisodeNum: 2, EpisodeID: "g2", Title: "第2集", DurationSec: 1200}},
		comments: func() []Comment { return scriptedComments("g", 120, 1100) },
	}
	s := &Service{providers: map[string]Provider{"missing": missing, "good": good}}
	req := MatchRequest{Title: "测试", OriginalTitle: "Sample", MediaType: "tv", Episode: 2, Year: 2026, DurationSec: 1200}
	pq := ParseMatchQuery(req)
	w, had := s.matchTracks(context.Background(), seriesIdentity(pq, req), pq, req)
	distinct := map[string]bool{}
	for _, term := range terms {
		distinct[term] = true
	}
	if !had || w == nil || w.cand.Provider != "good" || len(distinct) < 2 {
		t.Fatalf("alias fallback failed: terms=%v had=%t winner=%v", terms, had, w != nil)
	}
}

func TestAnimeSourceSearchedInParallel(t *testing.T) {
	var mu sync.Mutex
	seen := make(map[string]int)
	good := scriptedProvider{
		name: "good",
		onSearch: func(term string) {
			mu.Lock()
			seen[term]++
			mu.Unlock()
		},
		search: func(term string) []AnimeCandidate {
			return []AnimeCandidate{{Provider: "good", ExternalID: "two", Title: term, MediaType: "anime", Year: 2026, EpisodeCount: 10}}
		},
		eps:      []EpisodeCandidate{{EpisodeNum: 2, EpisodeID: "two", DurationSec: 1200}},
		comments: func() []Comment { return scriptedComments("a", 120, 1100) },
	}
	s := &Service{providers: map[string]Provider{"good": good}}
	req := MatchRequest{Title: "Sample", MediaType: "tv", Episode: 2, Year: 2026, DurationSec: 1440}
	pq := ParseMatchQuery(req)
	w, had := s.matchTracks(context.Background(), seriesIdentity(pq, req), pq, req)
	if !had || w == nil {
		t.Fatalf("anime candidate not matched: had=%t matched=%t", had, w != nil)
	}
	if len(seen) == 0 {
		t.Fatal("search was not called")
	}
	for term, n := range seen {
		if n != 1 {
			t.Fatalf("term %q searched %d times; duplicate term search detected", term, n)
		}
	}
}

// 慢搜索源不得阻塞快源候选的评估：快源应立即完成匹配，而不是等最慢源超时。
func TestStreamFastSourceNotBlockedBySlowSource(t *testing.T) {
	mk := func(name string) scriptedProvider {
		return scriptedProvider{
			name: name,
			search: func(string) []AnimeCandidate {
				return []AnimeCandidate{{Provider: name, ExternalID: "id-" + name, Title: "测试剧集", MediaType: "tv", Year: 2026, EpisodeCount: 12}}
			},
			eps: []EpisodeCandidate{{EpisodeNum: 1, EpisodeID: "ep-1", Title: "第1集", DurationSec: 1200}},
			comments: func() []Comment {
				return scriptedComments(name, 80, 1100)
			},
		}
	}
	slow := mk("slow")
	slow.delay = 3500 * time.Millisecond
	slow.comments = nil
	fast := mk("fast")
	s := &Service{providers: map[string]Provider{"slow": slow, "fast": fast}}
	req := MatchRequest{Title: "测试剧集", MediaType: "tv", Year: 2026, Episode: 1, DurationSec: 1200}
	pq := ParseMatchQuery(req)
	start := time.Now()
	w, had := s.matchTracks(context.Background(), seriesIdentity(pq, req), pq, req)
	elapsed := time.Since(start)
	if !had || w == nil || w.cand.Provider != "fast" {
		t.Fatalf("快源应命中: winner=%+v had=%t", w, had)
	}
	if elapsed >= 2200*time.Millisecond {
		t.Fatalf("慢源阻塞了快源: elapsed=%s", elapsed)
	}
}

func TestAdaptiveRank(t *testing.T) {
	q := ParseMatchQuery(MatchRequest{Title: "测试动画", MediaType: "anime", OriginalTitle: "Sample", Year: 2024, Episode: 2})
	c := AnimeCandidate{Provider: "animeko", Title: "Sample", Year: 2024, MediaType: "anime"}
	if score, reason := candidateConfidence(q, c); score < 80 || reason != "" {
		t.Fatalf("alias %d %s", score, reason)
	}
	c.Title = "Sample 2"
	if _, reason := candidateConfidence(q, c); reason == "" {
		t.Fatal("sequel matched via alias")
	}
	q = ParseMatchQuery(MatchRequest{Title: "测试动画", MediaType: "anime", FileName: "S02E01 总第25集.mkv"})
	if episodeQuery(q, AnimeCandidate{Title: "测试动画"}).Episode != 25 || episodeQuery(q, AnimeCandidate{Season: 2}).Episode != 1 {
		t.Fatalf("absolute episode: %+v", q)
	}
	if streamQuality(QualityStats{Count: 2400, Cover: .95, PeakShare: .16}, 2500, 1200, 1200) <=
		streamQuality(QualityStats{Count: 12000, Cover: .42, PeakShare: .58}, 28000, 1200, 1020) {
		t.Fatal("volume overrode quality")
	}
}

func TestSourceBudget(t *testing.T) {
	s := &Service{}
	ctx := context.Background()
	calls := 0
	search := func(context.Context, string) ([]AnimeCandidate, error) {
		calls++
		return []AnimeCandidate{{Title: "测试"}}, nil
	}
	for range 2 {
		if len(s.searchSource(ctx, "fake", "测试", search)) != 1 {
			t.Fatal("missing candidate")
		}
	}
	if calls != 1 {
		t.Fatal("keyword not cached")
	}
	for i := range 5 {
		s.searchSource(ctx, "offline", fmt.Sprint(i), func(context.Context, string) ([]AnimeCandidate, error) {
			calls++
			return nil, errors.New("offline")
		})
	}
	if calls != 4 {
		t.Fatalf("circuit did not open: %d", calls)
	}
}

type adaptiveSource struct{ name string }

func (p adaptiveSource) Name() string                                             { return p.name }
func (p adaptiveSource) DisplayName() string                                      { return p.name }
func (p adaptiveSource) Search(context.Context, string) ([]AnimeCandidate, error) { return nil, nil }
func (p adaptiveSource) ListEpisodes(context.Context, AnimeCandidate) ([]EpisodeCandidate, error) {
	return []EpisodeCandidate{{EpisodeNum: 2, EpisodeID: "two", DurationSec: 1200}}, nil
}
func (p adaptiveSource) FetchComments(context.Context, EpisodeCandidate) ([]Comment, error) {
	var out []Comment
	for i := 1; i <= 120; i++ {
		sec := float64(i * 9)
		if p.name == "poor" {
			sec /= 3
		}
		out = append(out, Comment{TimeSec: sec, Text: fmt.Sprint("测试弹幕", i), Mode: 1})
	}
	return out, nil
}

func TestSourceRaceAndMemory(t *testing.T) {
	s := &Service{providers: map[string]Provider{"poor": adaptiveSource{"poor"}, "good": adaptiveSource{"good"}}}
	req := MatchRequest{Title: "测试", Episode: 2, MediaType: "tv", DurationSec: 1200}
	pq := ParseMatchQuery(req)
	key := seriesIdentity(pq, req)
	batch := []AnimeCandidate{{Provider: "poor", Score: 85}, {Provider: "good", Score: 85}}
	w := s.raceSources(context.Background(), key, pq, batch)
	if w == nil || w.cand.Provider != "good" {
		t.Fatal("expected well distributed source")
	}
	s.scheduler.remember(key, w.cand)
	if _, ok := s.scheduler.recall(key); !ok {
		t.Fatal("no history")
	}
	req.Viewer = 42
	if _, ok := s.scheduler.recall(seriesIdentity(pq, req)); ok {
		t.Fatal("cross-user history")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	cancel()
	if s.raceSources(ctx, key, pq, batch) != nil {
		t.Fatal("cancelled race returned a match")
	}
}
