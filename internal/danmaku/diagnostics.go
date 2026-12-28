package danmaku

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"time"
	"unicode"
)

// 日志只保留短片名，不记录播放链接、请求参数、原始错误或弹幕文本。
func logTitle(title string) string {
	if strings.ContainsAny(title, "/\\?=&") {
		return "已隐藏"
	}
	var b strings.Builder
	for i, r := range title {
		if i >= 144 {
			b.WriteRune('…')
			break
		}
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			r = ' '
		}
		b.WriteRune(r)
	}
	return b.String()
}

func (s *Service) logStage(ctx context.Context, provider, stage string, start time.Time, count int, err error) {
	if s.log == nil || errors.Is(ctx.Err(), context.Canceled) || errors.Is(err, context.Canceled) {
		return
	}
	level, status := slog.LevelDebug, "完成"
	if err != nil {
		var netErr net.Error
		switch {
		case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
			level, status = slog.LevelWarn, "超时"
		default:
			status = "失败"
		}
	}
	if s.log.Enabled(ctx, level) {
		s.log.Log(ctx, level, fmt.Sprintf("[弹幕] %s %s%s | 数量=%d | %dms",
			ProviderLabel(provider), stage, status, count, time.Since(start).Milliseconds()))
	}
}

func (s *Service) logMatch(ctx context.Context, pq ParsedQuery, req MatchRequest, resp *MatchResponse, start time.Time) {
	if s.log == nil || errors.Is(ctx.Err(), context.Canceled) {
		return
	}
	mode := "自动匹配"
	if req.BindProvider != "" && req.BindExternalID != "" {
		mode = "指定源"
	}
	level, status, detail := slog.LevelInfo, "加载成功", ""
	if resp == nil {
		level, status = slog.LevelWarn, "加载失败"
	} else {
		if resp.cacheTier != "" {
			detail += " | " + resp.cacheTier + "缓存命中"
		}
		if resp.Matched {
			detail += fmt.Sprintf(" | %s | 源集数=%d", ProviderLabel(resp.Meta.Provider), resp.Meta.EpisodeNum)
			if !resp.Meta.Cached {
				detail += fmt.Sprintf(" | 原始=%d | 清洗后=%d", resp.rawCount, len(resp.Items))
			} else {
				detail += fmt.Sprintf(" | 条数=%d", len(resp.Items))
			}
			if req.BindProvider == "" {
				detail += fmt.Sprintf(" | 匹配分=%d", resp.Meta.Confidence)
			}
		} else {
			switch resp.EmptyKind {
			case "no_match":
				status = "未匹配到作品"
			case "no_data":
				status = "暂无有效弹幕"
			default:
				status = "加载失败"
				if !resp.Meta.Cached {
					level = slog.LevelWarn
				}
			}
			if _, ok := s.providers[req.BindProvider]; ok {
				detail += " | " + ProviderLabel(req.BindProvider)
			}
		}
	}
	if req.EpisodeOverride > 0 || req.BindEpisodeOffset != 0 || req.BindOffsetSec != 0 {
		detail += fmt.Sprintf(" | 校准集数=%d", pq.Episode)
		if req.BindEpisodeOffset != 0 {
			detail += fmt.Sprintf(" | 集偏移=%+d", req.BindEpisodeOffset)
		}
		if req.BindOffsetSec != 0 {
			detail += fmt.Sprintf(" | 时间偏移=%+.2fs", req.BindOffsetSec)
		}
	}
	title := logTitle(firstNonEmpty(pq.CleanTitle, req.BindTitle))
	if pq.Season > 0 {
		title += fmt.Sprintf(" S%d", pq.Season)
	}
	if pq.Episode > 0 {
		title += fmt.Sprintf(" E%d", pq.Episode)
	}
	s.log.Log(ctx, level, fmt.Sprintf("[弹幕] %s%s | %s%s | %dms",
		mode, status, title, detail, time.Since(start).Milliseconds()))
}

func (s *Service) listEpisodes(ctx context.Context, p Provider, c AnimeCandidate) ([]EpisodeCandidate, error) {
	start := time.Now()
	eps, err := p.ListEpisodes(ctx, c)
	s.logStage(ctx, p.Name(), "查询分集", start, len(eps), err)
	return eps, err
}

func (s *Service) fetchComments(ctx context.Context, p Provider, ep EpisodeCandidate) ([]Comment, error) {
	start := time.Now()
	raw, err := p.FetchComments(ctx, ep)
	s.logStage(ctx, p.Name(), "拉取弹幕", start, len(raw), err)
	return raw, err
}
