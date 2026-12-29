package danmaku

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"
)

type failTransport struct{}

func (failTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("offline")
}

// trackTestProvider 模拟国内/海外的弹幕源，可配置检索延迟与弹幕内容前缀。
type trackTestProvider struct {
	name      string
	delay     time.Duration
	noResult  bool
	mediaType string
}

func (p trackTestProvider) Name() string        { return p.name }
func (p trackTestProvider) DisplayName() string { return ProviderLabel(p.name) }

func (p trackTestProvider) Search(ctx context.Context, keyword string) ([]AnimeCandidate, error) {
	if p.delay > 0 {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(p.delay):
		}
	}
	if p.noResult {
		return nil, nil
	}
	mediaType := p.mediaType
	if mediaType == "" {
		mediaType = "tv"
	}
	return []AnimeCandidate{{
		Provider:     p.name,
		ProviderName: p.DisplayName(),
		ExternalID:   "id-" + p.name,
		Title:        keyword,
		MediaType:    mediaType,
		Year:         2026,
	}}, nil
}

func (p trackTestProvider) ListEpisodes(context.Context, AnimeCandidate) ([]EpisodeCandidate, error) {
	return []EpisodeCandidate{{EpisodeNum: 1, EpisodeID: "ep-1", Title: "第1集", DurationSec: 1200}}, nil
}

func (p trackTestProvider) FetchComments(context.Context, EpisodeCandidate) ([]Comment, error) {
	out := make([]Comment, 0, 59)
	for i := 1; i <= 59; i++ {
		out = append(out, Comment{TimeSec: float64(i * 20), Mode: ModeScroll, Text: fmt.Sprintf("%s专属弹幕%d", p.name, i)})
	}
	return out, nil
}

func newTrackTestService(domestic, overseas map[string]Provider) *Service {
	return &Service{
		hc:        &http.Client{Timeout: time.Second, Transport: failTransport{}},
		providers: domestic,
		overseas:  overseas,
	}
}

func TestMatchTracksMergesDomesticAndOverseas(t *testing.T) {
	s := newTrackTestService(
		map[string]Provider{"tencent": trackTestProvider{name: "tencent"}},
		map[string]Provider{"aiyifan": trackTestProvider{name: "aiyifan"}},
	)
	req := MatchRequest{Title: "测试剧集", MediaType: "tv", Year: 2026, Episode: 1, DurationSec: 1200}
	pq := ParseMatchQuery(req)
	w, had := s.matchTracks(context.Background(), seriesIdentity(pq, req), pq, req)
	if !had || w == nil {
		t.Fatalf("应命中合并结果: winner=%+v had=%t", w, had)
	}
	if w.cand.Score < 80 {
		t.Fatalf("候选分不足: %+v", w.cand)
	}
	if len(w.sources) != 2 {
		t.Fatalf("应合并国内与海外两个来源: %+v", w.sources)
	}
	seen := map[string]bool{}
	for _, src := range w.sources {
		seen[src.Provider] = true
	}
	if !seen["tencent"] || !seen["aiyifan"] {
		t.Fatalf("合并来源缺漏: %+v", w.sources)
	}
	if len(w.items) != 118 || w.rawCount != 118 {
		t.Fatalf("合并条目=%d raw=%d，期望 118", len(w.items), w.rawCount)
	}
}

func TestMatchTracksMergeDisabledPicksBest(t *testing.T) {
	s := newTrackTestService(
		map[string]Provider{"tencent": trackTestProvider{name: "tencent"}},
		map[string]Provider{"aiyifan": trackTestProvider{name: "aiyifan"}},
	)
	s.SetMergeSources(false)
	req := MatchRequest{Title: "测试剧集", MediaType: "tv", Year: 2026, Episode: 1, DurationSec: 1200}
	pq := ParseMatchQuery(req)
	w, had := s.matchTracks(context.Background(), seriesIdentity(pq, req), pq, req)
	if !had || w == nil {
		t.Fatalf("应命中单源结果: winner=%+v had=%t", w, had)
	}
	if len(w.sources) != 0 {
		t.Fatalf("关闭合并后不应附带多源: %+v", w.sources)
	}
	if len(w.items) != 59 {
		t.Fatalf("单源条目=%d，期望 59", len(w.items))
	}
	if w.cand.Provider != "tencent" && w.cand.Provider != "aiyifan" {
		t.Fatalf("来源异常: %+v", w.cand)
	}
}

func TestMatchTracksStrongDomesticSkipsSlowOverseas(t *testing.T) {
	s := newTrackTestService(
		map[string]Provider{"tencent": trackTestProvider{name: "tencent"}},
		map[string]Provider{"aiyifan": trackTestProvider{name: "aiyifan", delay: 5 * time.Second}},
	)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	req := MatchRequest{Title: "测试剧集", MediaType: "tv", Year: 2026, Episode: 1, DurationSec: 1200}
	pq := ParseMatchQuery(req)
	start := time.Now()
	w, had := s.matchTracks(ctx, seriesIdentity(pq, req), pq, req)
	elapsed := time.Since(start)
	if !had || w == nil || w.cand.Provider != "tencent" {
		t.Fatalf("应快速返回国内强结果: winner=%+v had=%t", w, had)
	}
	if elapsed >= 2500*time.Millisecond {
		t.Fatalf("强结果后等待过久: %s", elapsed)
	}
}

func TestMatchTracksStrongOverseasSkipsSlowDomestic(t *testing.T) {
	s := newTrackTestService(
		map[string]Provider{"tencent": trackTestProvider{name: "tencent", delay: 5 * time.Second}},
		map[string]Provider{"aiyifan": trackTestProvider{name: "aiyifan"}},
	)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	req := MatchRequest{Title: "测试剧集", MediaType: "tv", Year: 2026, Episode: 1, DurationSec: 1200}
	pq := ParseMatchQuery(req)
	start := time.Now()
	w, had := s.matchTracks(ctx, seriesIdentity(pq, req), pq, req)
	elapsed := time.Since(start)
	if !had || w == nil || w.cand.Provider != "aiyifan" {
		t.Fatalf("应快速返回海外强结果: winner=%+v had=%t", w, had)
	}
	if elapsed >= 2500*time.Millisecond {
		t.Fatalf("强结果后等待过久: %s", elapsed)
	}
}

// 复现真实问题场景：国内快源先给出弱结果，海外源稍后带回另一批弹幕；
// 慢搜索源（如超时的 360）不得阻塞快源候选评估，两者应在收尾窗口内合并。
func TestMatchTracksWeakFastOutcomeMergesLaterOverseasWithoutWaitingSlowSearch(t *testing.T) {
	anime := scriptedProvider{
		name: "animeko",
		search: func(string) []AnimeCandidate {
			return []AnimeCandidate{{Provider: "animeko", ExternalID: "a1", Title: "穹庐下的魔女", MediaType: "anime", Year: 2026, EpisodeCount: 12}}
		},
		eps:      []EpisodeCandidate{{EpisodeNum: 1, EpisodeID: "a-ep1", Title: "第1集", DurationSec: 0}},
		comments: func() []Comment { return scriptedComments("anime", 37, 1308) },
	}
	ov := scriptedProvider{
		name:  "aiyifan",
		delay: 250 * time.Millisecond,
		search: func(string) []AnimeCandidate {
			return []AnimeCandidate{{Provider: "aiyifan", ExternalID: "o1", Title: "穹庐下的魔女", MediaType: "anime", Year: 2026, EpisodeCount: 12}}
		},
		eps:      []EpisodeCandidate{{EpisodeNum: 1, EpisodeID: "o-ep1", Title: "01", DurationSec: 0}},
		comments: func() []Comment { return scriptedComments("ov", 8, 800) },
	}
	slow := scriptedProvider{name: "slow", delay: 4 * time.Second, search: func(string) []AnimeCandidate { return nil }}
	s := newTrackTestService(
		map[string]Provider{"animeko": anime, "slow": slow},
		map[string]Provider{"aiyifan": ov},
	)
	req := MatchRequest{Title: "穹庐下的魔女", MediaType: "anime", Year: 2026, Episode: 1}
	pq := ParseMatchQuery(req)
	start := time.Now()
	w, had := s.matchTracks(context.Background(), seriesIdentity(pq, req), pq, req)
	elapsed := time.Since(start)
	if !had || w == nil {
		t.Fatalf("应命中合并结果: winner=%+v had=%t", w, had)
	}
	if elapsed >= 2600*time.Millisecond {
		t.Fatalf("等待慢源或被收尾窗口拖太久: %s", elapsed)
	}
	if len(w.sources) != 2 {
		t.Fatalf("快速弱结果应与稍晚的海外结果合并: sources=%+v items=%d", w.sources, len(w.items))
	}
	if len(w.items) != 45 {
		t.Fatalf("合并后条目=%d，期望 45", len(w.items))
	}
}

func TestMatchTracksNoOverseasFallsBackToDomestic(t *testing.T) {
	s := newTrackTestService(
		map[string]Provider{"tencent": trackTestProvider{name: "tencent"}},
		nil,
	)
	req := MatchRequest{Title: "测试剧集", MediaType: "tv", Year: 2026, Episode: 1, DurationSec: 1200}
	pq := ParseMatchQuery(req)
	w, had := s.matchTracks(context.Background(), seriesIdentity(pq, req), pq, req)
	if !had || w == nil || w.cand.Provider != "tencent" {
		t.Fatalf("无海外源时应回退国内源: winner=%+v had=%t", w, had)
	}
}

func TestMatchTracksNoCandidates(t *testing.T) {
	s := newTrackTestService(
		map[string]Provider{"tencent": trackTestProvider{name: "tencent", noResult: true}},
		map[string]Provider{"aiyifan": trackTestProvider{name: "aiyifan", noResult: true}},
	)
	req := MatchRequest{Title: "不存在的剧", MediaType: "tv", Year: 2026, Episode: 1, DurationSec: 1200}
	pq := ParseMatchQuery(req)
	w, had := s.matchTracks(context.Background(), seriesIdentity(pq, req), pq, req)
	if w != nil || had {
		t.Fatalf("无候选应返回 nil,false: %+v %t", w, had)
	}
}
