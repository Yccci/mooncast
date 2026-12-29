package danmaku

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

func TestMatchRequestLogsFileNameAndParsedFields(t *testing.T) {
	var buf bytes.Buffer
	s := &Service{
		log: slog.New(slog.NewTextHandler(&buf, nil)),
		providers: map[string]Provider{
			"tencent": &tencentProvider{},
			"iqiyi":   &iqiyiProvider{},
		},
	}
	req := MatchRequest{
		Title:       "喜剧之王单口季 第三季",
		FileName:    "喜剧之王单口季 第三季 第1期(二).mp4",
		MediaType:   "variety",
		Year:        2025,
		Season:      3,
		Episode:     1,
		DurationSec: 3600,
	}
	pq := ParseMatchQuery(req)
	s.logRequest(context.Background(), req, pq)
	out := buf.String()
	for _, want := range []string{
		"[弹幕] 匹配请求",
		`原始文件名=\"喜剧之王单口季 第三季 第1期(二).mp4\"`,
		`季=3`,
		`集=1`,
		`片长=3600.0s`,
		"[弹幕] 解析结果",
		`清洗标题=\"喜剧之王单口季 第三季\"`,
		`搜索词=\"喜剧之王单口季 第三季\"`,
		`集/期=1`,
		`分段=\"二\"`,
		`搜索词列表=[\"喜剧之王单口季 第三季\" \"喜剧之王单口季3\"]`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %s", want, out)
		}
	}
}

func TestSearchCandidateLogsAndPrivacy(t *testing.T) {
	var buf bytes.Buffer
	s := &Service{
		log: slog.New(slog.NewTextHandler(&buf, nil)),
		providers: map[string]Provider{
			"tencent": &tencentProvider{},
			"iqiyi":   &iqiyiProvider{},
		},
	}
	req := MatchRequest{Title: "喜剧之王单口季 第三季", MediaType: "variety", Year: 2025, Season: 3, Episode: 1}
	pq := ParseMatchQuery(req)
	raw := []AnimeCandidate{
		{Provider: "tencent", ExternalID: "kan360:3:private-id:qq", Title: "喜剧之王单口季 第3季", MediaType: "variety", Year: 2025, Season: 3, EpisodeCount: 12},
		{Provider: "iqiyi", ExternalID: "private-native", PlayURL: "https://example.org/?token=private-token", Title: "喜剧之王单口季", MediaType: "tv", Year: 2024, EpisodeCount: 10},
	}
	ranked, rejects := s.filterAndRankCandidates(pq, raw)
	ctx := context.Background()
	s.logSearchRequest(ctx, "喜剧之王单口季 第三季", false)
	s.logSearchReturns(ctx, "喜剧之王单口季 第三季", raw, ranked, rejects)
	out := buf.String()
	for _, want := range []string{
		"[弹幕] 搜索请求",
		`关键词=\"喜剧之王单口季 第三季\"`,
		"来源=[",
		"360影视",
		"腾讯视频",
		"爱奇艺",
		"[弹幕] 搜索返回",
		"来源统计=[",
		"360聚合-腾讯视频=1",
		"原生-爱奇艺=1",
		"360聚合-腾讯视频《喜剧之王单口季 第3季》(variety,2025,第3季,12集)",
		"[弹幕] 候选筛选",
		"原生-爱奇艺《喜剧之王单口季》(tv,2024,10集) 原因=variety_year_conflict 得分=0",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %s", want, out)
		}
	}
	if strings.Contains(out, "private-") || strings.Contains(out, "https://") {
		t.Fatal("sensitive data leaked")
	}
}

func TestMatchLogsRequestOnCacheHit(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	s := NewService(t.TempDir(), logger)
	req := MatchRequest{
		Title:       "喜剧之王单口季 第三季",
		FileName:    "喜剧之王单口季 第三季 第1期(二).mp4",
		MediaType:   "variety",
		Year:        2025,
		Season:      3,
		Episode:     1,
		DurationSec: 3600,
	}
	pq := ParseMatchQuery(req)
	resp := &MatchResponse{
		Matched: true, rawCount: 2,
		Meta:  MatchMeta{Provider: "iqiyi", EpisodeNum: 1, Title: "喜剧之王单口季 第3季", EpisodeTitle: "第1期(二)", Confidence: 100},
		Items: []Comment{{Text: "body", TimeSec: 1}},
	}
	s.cache.Set(matchCacheKey(pq, req), resp)
	if _, err := s.Match(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		"[弹幕] 匹配请求",
		"[弹幕] 解析结果",
		`文件名=\"喜剧之王单口季 第三季 第1期(二).mp4\"`,
		"内存缓存命中",
		"源作品=",
		"源分集=",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %s", want, out)
		}
	}
	if strings.Contains(out, "body") {
		t.Fatal("comment body leaked")
	}
}
