package danmaku

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestDanmakuLogCacheAndPrivacy(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	dir := t.TempDir()
	s := NewService(dir, logger)
	req := MatchRequest{Title: "测试剧", Episode: 2, BindProvider: "youku", BindExternalID: "private-id", BindOffsetSec: 1.5}
	pq := ParseMatchQuery(req)
	resp := &MatchResponse{
		Matched: true, rawCount: 3,
		Meta:  MatchMeta{Provider: "youku", EpisodeNum: 2},
		Items: []Comment{{Text: "private-body", TimeSec: 1}},
	}
	ctx := context.Background()
	s.logMatch(ctx, pq, req, resp, time.Now())
	s.cache.Set(matchCacheKey(pq, req), resp)
	for _, tier := range []string{"内存", "磁盘"} {
		if tier == "磁盘" {
			s = NewService(dir, logger)
		}
		s.providers = nil // 缓存未命中时也不访问真实平台。
		hit, err := s.Match(ctx, req)
		if err != nil || hit == nil || !hit.Matched || hit.cacheTier != tier {
			t.Fatalf("expected %s hit, got %+v, err=%v", tier, hit, err)
		}
	}
	s.logMatch(ctx, pq, req, &MatchResponse{EmptyKind: "failed", EmptyReason: "private-error"}, time.Now())
	for _, want := range []string{"[弹幕]", "优酷", "原始=3", "清洗后=1", "内存缓存命中", "磁盘缓存命中", "时间偏移=+1.50s", "加载失败"} {
		if !strings.Contains(buf.String(), want) {
			t.Fatalf("missing %q in %s", want, buf.String())
		}
	}
	if strings.Contains(buf.String(), "private-") || strings.Contains(logTitle("https://example.org/?token=secret"), "secret") {
		t.Fatal("sensitive data leaked")
	}
}

func TestDanmakuLogStageLevels(t *testing.T) {
	var buf bytes.Buffer
	s := &Service{log: slog.New(slog.NewTextHandler(&buf, nil))}
	ctx := context.Background()
	s.logStage(ctx, "youku", "搜索", time.Now(), 1, nil)
	s.logStage(ctx, "youku", "搜索", time.Now(), 0, context.Canceled)
	if buf.Len() != 0 {
		t.Fatal(buf.String())
	}
	s.logStage(ctx, "youku", "搜索", time.Now(), 0, context.DeadlineExceeded)
	if !strings.Contains(buf.String(), "WARN") || !strings.Contains(buf.String(), "搜索超时") {
		t.Fatal(buf.String())
	}
	buf.Reset()
	s.log = slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	s.logStage(ctx, "youku", "搜索", time.Now(), 0, errors.New("sensitive"))
	if !strings.Contains(buf.String(), "搜索失败") || strings.Contains(buf.String(), "sensitive") {
		t.Fatal(buf.String())
	}
}

func TestEpisodeMissDiagnostics(t *testing.T) {
	var buf bytes.Buffer
	s := &Service{log: slog.New(slog.NewTextHandler(&buf, nil))}
	pq := ParseMatchQuery(MatchRequest{Title: "测试综艺", FileName: "2026.11.21.第7期上.mkv"})
	c := AnimeCandidate{Provider: "tencent", ExternalID: "kan360:3:private-id:qq", Title: "测试综艺", Score: 95}
	s.logEpisodeMiss(context.Background(), pq, c, []EpisodeCandidate{
		{Title: "20261121", EpisodeNum: 7, EpisodeID: "private-episode"},
		{Title: "20261121下", PlayURL: "https://example.org/?token=private-token"},
		{Title: "20261120上"},
		{Title: "20261121上 加更"},
	})
	for _, want := range []string{"360聚合-腾讯视频", "分集=4", "segment_missing", "segment_mismatch", "date_mismatch", "edition_mismatch"} {
		if !strings.Contains(buf.String(), want) {
			t.Fatalf("missing %q in %s", want, buf.String())
		}
	}
	if strings.Contains(buf.String(), "private-") {
		t.Fatal("sensitive data leaked")
	}
}
