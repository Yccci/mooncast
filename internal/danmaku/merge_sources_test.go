package danmaku

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

type mergeTestProvider struct {
	name string
}

func (p mergeTestProvider) Name() string        { return p.name }
func (p mergeTestProvider) DisplayName() string { return ProviderLabel(p.name) }
func (p mergeTestProvider) Search(context.Context, string) ([]AnimeCandidate, error) {
	return nil, nil
}
func (p mergeTestProvider) ListEpisodes(context.Context, AnimeCandidate) ([]EpisodeCandidate, error) {
	return []EpisodeCandidate{{EpisodeNum: 1, EpisodeID: "ep-1", Title: "第1集", DurationSec: 1200}}, nil
}
func (p mergeTestProvider) FetchComments(context.Context, EpisodeCandidate) ([]Comment, error) {
	out := make([]Comment, 0, 59)
	for i := 1; i <= 59; i++ {
		text := fmt.Sprintf("%s专属弹幕%d", p.name, i)
		if i%5 == 0 {
			// 两个来源在同一时间出现相同文案，用于验证跨源去重。
			text = fmt.Sprintf("共享弹幕%d", i)
		}
		out = append(out, Comment{TimeSec: float64(i * 20), Mode: ModeScroll, Text: text})
	}
	return out, nil
}

func TestMergeSourcesEnabledByDefault(t *testing.T) {
	s := &Service{providers: map[string]Provider{
		"animeko": mergeTestProvider{name: "animeko"},
		"bahamut": mergeTestProvider{name: "bahamut"},
	}}
	if !s.MergeSources() {
		t.Fatal("merge sources should be enabled by default")
	}
	req := MatchRequest{Title: "测试动画", MediaType: "anime", Year: 2026, Episode: 1, DurationSec: 1200}
	pq := ParseMatchQuery(req)
	series := seriesIdentity(pq, req)
	batch := []AnimeCandidate{
		{Provider: "animeko", Title: "测试动画", MediaType: "anime", Year: 2026, Score: 96},
		{Provider: "bahamut", Title: "测试动画", MediaType: "anime", Year: 2026, Score: 88},
	}
	w := s.raceSources(context.Background(), series, pq, batch)
	if w == nil {
		t.Fatal("expected merged outcome")
	}
	if w.cand.Provider != "animeko" {
		t.Fatalf("primary provider = %q, want animeko", w.cand.Provider)
	}
	if len(w.sources) != 2 {
		t.Fatalf("sources = %+v, want 2 merged sources", w.sources)
	}
	if w.sources[0].Provider != "animeko" || w.sources[1].Provider != "bahamut" {
		t.Fatalf("unexpected source order: %+v", w.sources)
	}
	// 两个来源各 59 条，其中 11 条共享文案被跨源去重，剩余 59+48=107 条。
	if len(w.items) != 107 || w.stats.Count != 107 {
		t.Fatalf("merged items = %d (stats=%d), want 107", len(w.items), w.stats.Count)
	}
	if w.sources[0].Count != 59 || w.sources[1].Count != 48 {
		t.Fatalf("source counts = %d/%d, want 59/48", w.sources[0].Count, w.sources[1].Count)
	}
	shared := 0
	for i, c := range w.items {
		if i > 0 && c.TimeSec < w.items[i-1].TimeSec {
			t.Fatalf("merged items not sorted at %d", i)
		}
		if strings.HasPrefix(c.Text, "共享弹幕") {
			shared++
		}
	}
	if shared != 11 {
		t.Fatalf("shared comments kept %d, want 11", shared)
	}
	if w.rawCount != 118 {
		t.Fatalf("rawCount = %d, want 118", w.rawCount)
	}
}

func TestMergeSourcesCanBeDisabled(t *testing.T) {
	s := &Service{providers: map[string]Provider{
		"animeko": mergeTestProvider{name: "animeko"},
		"bahamut": mergeTestProvider{name: "bahamut"},
	}}
	s.SetMergeSources(false)
	if s.MergeSources() {
		t.Fatal("merge sources should be disabled")
	}
	req := MatchRequest{Title: "测试动画", MediaType: "anime", Year: 2026, Episode: 1, DurationSec: 1200}
	pq := ParseMatchQuery(req)
	series := seriesIdentity(pq, req)
	batch := []AnimeCandidate{
		{Provider: "animeko", Title: "测试动画", MediaType: "anime", Year: 2026, Score: 96},
		{Provider: "bahamut", Title: "测试动画", MediaType: "anime", Year: 2026, Score: 88},
	}
	w := s.raceSources(context.Background(), series, pq, batch)
	if w == nil || w.cand.Provider != "animeko" {
		t.Fatalf("unexpected single-source outcome: %+v", w)
	}
	if len(w.sources) != 0 {
		t.Fatalf("disabled merge should not attach sources: %+v", w.sources)
	}
	if len(w.items) != 59 {
		t.Fatalf("single-source items = %d, want 59", len(w.items))
	}
	s.SetMergeSources(true)
	if !s.MergeSources() {
		t.Fatal("merge sources should re-enable")
	}
}

func TestMatchCacheKeyIncludesMergeMode(t *testing.T) {
	req := MatchRequest{Title: "测试动画", MediaType: "anime", Year: 2026, Episode: 1, DurationSec: 1200}
	pq := ParseMatchQuery(req)
	on := matchCacheKeyMode(pq, req, true)
	off := matchCacheKeyMode(pq, req, false)
	if on == off {
		t.Fatal("cache key must distinguish merge mode")
	}
	if on != matchCacheKey(pq, req) {
		t.Fatal("default cache key should use merge mode")
	}
	if len(on) < 7 || on[:7] != "rank10|" {
		t.Fatalf("unexpected cache key prefix: %q", on)
	}
}
