package danmaku

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestParseMatchQueryAndAntiMismatch(t *testing.T) {
	// 1. 电影《功夫》绝不能错配《功夫熊猫》
	pq := ParseMatchQuery(MatchRequest{
		FileName:    "功夫.Kung.Fu.Hustle.2004.Remux.mkv",
		MediaType:   "movie",
		DurationSec: 5940,
	})
	if pq.CleanTitle != "功夫" || pq.Year != 2004 {
		t.Fatalf("unexpected parse: %+v", pq)
	}
	if sc, rej := ScoreCandidate(pq, AnimeCandidate{
		Provider: "iqiyi", Title: "功夫熊猫", MediaType: "movie", Year: 2008,
	}); rej == "" || sc >= MinCandidateScore {
		t.Fatalf("expected 功夫熊猫 rejected for 功夫, got sc=%d rej=%s", sc, rej)
	}
	if sc, rej := ScoreCandidate(pq, AnimeCandidate{
		Provider: "iqiyi", Title: "功夫", MediaType: "movie", Year: 2004,
	}); rej != "" || sc < 140 {
		t.Fatalf("expected exact 功夫(2004) high score, got sc=%d rej=%s", sc, rej)
	}

	// 2. 《庆余年》第二季(2024) 必须拒绝 2026 第三季预告 & 2019 第一季
	pqS2 := ParseMatchQuery(MatchRequest{
		FileName:  "庆余年.第二季.S02E01.2160p.HQ.mkv",
		MediaType: "tv",
		Year:      2024,
	})
	if pqS2.Season != 2 || pqS2.Episode != 1 {
		t.Fatalf("expected S2E1, got %+v", pqS2)
	}
	if _, rej := ScoreCandidate(pqS2, AnimeCandidate{
		Provider: "tencent", Title: "庆余年第三季", MediaType: "tv", Year: 2026,
	}); rej == "" {
		t.Fatal("expected 庆余年第三季 rejected for S2")
	}
	if _, rej := ScoreCandidate(pqS2, AnimeCandidate{
		Provider: "tencent", Title: "庆余年", MediaType: "tv", Year: 2019,
	}); rej == "" {
		t.Fatal("expected 庆余年(2019 S1) rejected for S2(2024)")
	}
	if sc, rej := ScoreCandidate(pqS2, AnimeCandidate{
		Provider: "tencent", Title: "庆余年第二季", MediaType: "tv", Year: 2024,
	}); rej != "" || sc < 150 {
		t.Fatalf("expected 庆余年第二季 accepted, got sc=%d rej=%s", sc, rej)
	}

	// 3. 真人剧《三体》(2023 · 45分钟) 得分必须严格压过动画版《三体》
	pq3Body := ParseMatchQuery(MatchRequest{
		Title: "三体", FileName: "三体.Three-Body.2023.S01E05.4K.mkv", MediaType: "tv", Year: 2023, DurationSec: 2700,
	})
	liveScore, liveRej := ScoreCandidate(pq3Body, AnimeCandidate{
		Provider: "tencent", Title: "三体", MediaType: "tv", Year: 2023, EpisodeCount: 30,
	})
	animeScore, animeRej := ScoreCandidate(pq3Body, AnimeCandidate{
		Provider: "bilibili", Title: "三体", MediaType: "anime", Year: 2022, Channel: "国创",
	})
	if liveRej != "" || (animeRej == "" && animeScore >= liveScore) {
		t.Fatalf("expected live-action tv 三体 (sc=%d,rej=%s) to strictly beat anime 三体 (sc=%d,rej=%s)", liveScore, liveRej, animeScore, animeRej)
	}

	// 4. 爱奇艺片花必须一票否决
	pqKB := ParseMatchQuery(MatchRequest{Title: "狂飙", MediaType: "tv", Year: 2023, Episode: 1})
	if _, rej := ScoreCandidate(pqKB, AnimeCandidate{
		Provider: "iqiyi", Title: "强哥强被捕入狱 #狂飙", Channel: "片花",
	}); rej == "" {
		t.Fatal("expected 片花 rejected")
	}

	// 5. 列表序号(Episode=32) 与 文件名显式集数(S01E206) 冲突时，必须以文件名为准
	pqEpOverride := ParseMatchQuery(MatchRequest{
		Title:       "凡人修仙传",
		FileName:    "S01E206.2160p.WEB-DL.H264.AAC.mp4",
		MediaType:   "tv",
		Episode:     32,
		DurationSec: 1261,
	})
	if pqEpOverride.Episode != 206 {
		t.Fatalf("expected filename S01E206 to override playlist index 32, got episode=%d", pqEpOverride.Episode)
	}

	// 6. 客户端传 media_type=tv 播动漫（如 凡人修仙传 21分钟 E206）时，必须保留 B站 anime 且得分高于 30集真人剧
	biliSc, biliRej := ScoreCandidate(pqEpOverride, AnimeCandidate{
		Provider: "bilibili", Title: "凡人修仙传", MediaType: "anime", Year: 2020, EpisodeCount: 329,
	})
	tvSc, tvRej := ScoreCandidate(pqEpOverride, AnimeCandidate{
		Provider: "youku", Title: "凡人修仙传", MediaType: "tv", Year: 2025, EpisodeCount: 30,
	})
	if biliRej != "" || biliSc <= tvSc {
		t.Fatalf("expected bilibili anime (sc=%d,rej=%s) to beat 30-ep tv (sc=%d,rej=%s)", biliSc, biliRej, tvSc, tvRej)
	}

	// 7. 手动搜索类型过滤：tv 模式下必须允许 anime 候选出现
	if !manualSearchTypeAllowed("tv", "anime") {
		t.Fatal("expected manualSearchTypeAllowed(\"tv\", \"anime\") == true")
	}
}

func TestValidateCommentStream_DurationAndPeakShare(t *testing.T) {
	// 120 分钟电影抓到只有 20 分钟的弹幕（疑似错配短片/单集剧）必须拒绝
	shortItems := make([]Comment, 200)
	for i := range shortItems {
		shortItems[i] = Comment{TimeSec: float64(i * 6), Mode: ModeScroll, Color: DefaultColorRGB, Text: "test"}
	}
	pqMovie := ParsedQuery{MediaType: "movie"}
	if _, ok, reason := ValidateCommentStream(shortItems, pqMovie, 7200); ok {
		t.Fatalf("expected short stream rejected for 120m movie, reason=%s", reason)
	}

	// 正常覆盖全片 115 分钟的电影弹幕应通过
	goodItems := make([]Comment, 200)
	for i := range goodItems {
		goodItems[i] = Comment{TimeSec: float64(i * 35), Mode: ModeScroll, Color: DefaultColorRGB, Text: "good"}
	}
	if _, ok, reason := ValidateCommentStream(goodItems, pqMovie, 7200); !ok {
		t.Fatalf("expected full movie stream accepted, rejected=%s", reason)
	}

	// 21 分钟动漫 (1261s) 错配到 45 分钟真人剧弹幕 (P95 ≈ 2600s) 必须拒绝
	longDramaItems := make([]Comment, 200)
	for i := range longDramaItems {
		longDramaItems[i] = Comment{TimeSec: float64(i * 13), Mode: ModeScroll, Color: DefaultColorRGB, Text: "drama"}
	}
	pqAnime := ParsedQuery{MediaType: "tv", Episode: 206, DurationSec: 1261}
	if _, ok, reason := ValidateCommentStream(longDramaItems, pqAnime, 1261); ok {
		t.Fatalf("expected 45m drama stream rejected for 21m anime, reason=%s", reason)
	}
}

func TestCleanAndSampleAndCompactJSON(t *testing.T) {
	var raw []Comment
	for i := 0; i < 100; i++ {
		raw = append(raw, Comment{TimeSec: 10.5, Mode: ModeScroll, Color: 0xFF0000, Text: "刷屏刷屏"})
	}
	cleaned := CleanAndSampleComments(raw, 50)
	if len(cleaned) != 2 {
		t.Fatalf("expected duplicate spam capped at 2 per 2s window, got %d", len(cleaned))
	}
	b, err := json.Marshal(cleaned[0])
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `[10.5,1,16711680,"刷屏刷屏"]` {
		t.Fatalf("unexpected compact JSON: %s", string(b))
	}
	var decoded Comment
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Text != "刷屏刷屏" || decoded.Color != 16711680 || decoded.TimeSec != 10.5 {
		t.Fatalf("unexpected decoded comment: %+v", decoded)
	}
}

func TestCacheDiskAndMem(t *testing.T) {
	c := NewCache(t.TempDir(), nil)
	resp := &MatchResponse{
		Matched: true,
		Meta:    MatchMeta{Provider: "iqiyi", Title: "狂飙", Count: 1},
		Items:   []Comment{{TimeSec: 12.3, Mode: ModeScroll, Color: DefaultColorRGB, Text: "高能"}},
	}
	c.Set("k1", resp)
	got, ok := c.Get("k1")
	if !ok || !got.Matched || len(got.Items) != 1 || got.Items[0].Text != "高能" {
		t.Fatalf("cache hit mismatch: ok=%v got=%+v", ok, got)
	}
	// 清空内存验证 L2 磁盘 gzip 回读
	c.mu.Lock()
	c.mem = make(map[string]memCacheEntry)
	c.mu.Unlock()
	got2, ok2 := c.Get("k1")
	if !ok2 || !got2.Matched || len(got2.Items) != 1 || got2.Items[0].Text != "高能" {
		t.Fatalf("disk cache hit mismatch: ok=%v got=%+v", ok2, got2)
	}
}

func TestParseEpisodePureNumericFileNamesAndOffsets(t *testing.T) {
	cases := []struct {
		name string
		req  MatchRequest
		want int
	}{
		{
			name: "pure numeric mkv overrides P1 list index",
			req:  MatchRequest{Title: "云初令", FileName: "20.mkv", MediaType: "tv", Episode: 1},
			want: 20,
		},
		{
			name: "leading zero with 4K tag",
			req:  MatchRequest{Title: "云初令", FileName: "020.2160p.WEB-DL.H265.mp4", MediaType: "tv", Episode: 1},
			want: 20,
		},
		{
			name: "bracketed numeric filename",
			req:  MatchRequest{Title: "云初令", FileName: "[24].mkv", MediaType: "tv", Episode: 5},
			want: 24,
		},
		{
			name: "title separator trailing episode number",
			req:  MatchRequest{Title: "云初令", FileName: "云初令 - 20.4K.mkv", MediaType: "tv", Episode: 1},
			want: 20,
		},
		{
			name: "movie sequel number must NOT be misread as episode",
			req:  MatchRequest{Title: "流浪地球2", FileName: "流浪地球2.2023.2160p.mkv", MediaType: "movie", Episode: 0},
			want: 0,
		},
		{
			name: "year filename must NOT be misread as episode",
			req:  MatchRequest{Title: "某片", FileName: "2026.mkv", MediaType: "tv", Episode: 3},
			want: 3,
		},
		{
			name: "episode_override wins over auto parse",
			req:  MatchRequest{Title: "云初令", FileName: "part1.mkv", MediaType: "tv", Episode: 1, EpisodeOverride: 20},
			want: 20,
		},
		{
			name: "bind_episode_offset shifts consecutive episodes",
			req:  MatchRequest{Title: "云初令", FileName: "part2.mkv", MediaType: "tv", Episode: 2, BindEpisodeOffset: 19},
			want: 21,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pq := ParseMatchQuery(tc.req)
			if pq.Episode != tc.want {
				t.Fatalf("got episode=%d want=%d (pq=%+v)", pq.Episode, tc.want, pq)
			}
		})
	}
}

func TestLiveYunChuLing20MkvAndNoEmptyShells(t *testing.T) {
	if os.Getenv("MOONCAST_LIVE_DANMAKU") != "1" {
		t.Skip("set MOONCAST_LIVE_DANMAKU=1 to run live network regression")
	}
	svc := NewService(t.TempDir(), nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// 1. 验证《云初令》20.mkv (P1 -> episode=1) 自动识别为第 20 集
	resp, err := svc.Match(ctx, MatchRequest{
		Title:       "云初令",
		FileName:    "20.mkv",
		MediaType:   "tv",
		Episode:     1,
		DurationSec: 2580,
		Force:       true,
	})
	if err != nil {
		t.Fatalf("Match err: %v", err)
	}
	if !resp.Matched || resp.Meta.EpisodeNum != 20 {
		t.Fatalf("expected matched episode 20, got matched=%v meta=%+v reason=%s", resp.Matched, resp.Meta, resp.EmptyReason)
	}
	t.Logf("LIVE OK: %s · %s 第%d集 (%d条)", resp.Meta.ProviderLabel, resp.Meta.Title, resp.Meta.EpisodeNum, resp.Meta.Count)

	// 2. 验证 SearchManual("云初令", "tv") 已过滤优酷/腾讯站外空壳卡与解说假剧
	cands := svc.SearchManual(ctx, "云初令", "tv")
	if len(cands) == 0 {
		t.Fatalf("expected at least 1 valid candidate for 云初令")
	}
	for _, c := range cands {
		t.Logf("  cand: [%s] %s (%d) ext=%s", c.ProviderName, c.Title, c.Year, c.ExternalID)
		if c.Provider == "tencent" && strings.HasPrefix(strings.ToLower(c.ExternalID), "sdp") {
			t.Fatalf("leaked Tencent off-site sdp shell card: %+v", c)
		}
		if c.Provider == "youku" && strings.Contains(c.Title, "解读") {
			t.Fatalf("leaked Youku commentary card: %+v", c)
		}
		if c.Provider == "youku" && c.ExternalID == "feef040a1412496e8da8" {
			t.Fatalf("leaked Youku isYouku=0 shell card: %+v", c)
		}
	}
}

func TestLiveYoukuNoUnlicensedOrUnreleasedShells(t *testing.T) {
	if os.Getenv("MOONCAST_LIVE_DANMAKU") != "1" {
		t.Skip("set MOONCAST_LIVE_DANMAKU=1 to run live network regression")
	}
	svc := NewService(t.TempDir(), nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// 1. 《尚气》在优酷仅有无版权空壳(hasYouku=0)与未上映《尚气2》(isYouku=-1)，必须全部过滤
	candsSQ := svc.SearchManual(ctx, "尚气", "movie")
	for _, c := range candsSQ {
		if c.Provider == "youku" {
			t.Fatalf("leaked Youku unlicensed/unreleased shell for 尚气: %+v", c)
		}
	}

	// 2. 《流浪地球》优酷搜索中未上映《流浪地球3》(hasYouku=0) 必须过滤，同时保留《流浪地球》/《流浪地球2》正片
	candsLL := svc.SearchManual(ctx, "流浪地球", "movie")
	hasRealYouku := false
	for _, c := range candsLL {
		if c.Provider == "youku" && strings.Contains(c.Title, "流浪地球3") {
			t.Fatalf("leaked Youku unreleased shell 流浪地球3: %+v", c)
		}
		if c.Provider == "youku" && strings.Contains(c.Title, "流浪地球") {
			hasRealYouku = true
		}
	}
	if !hasRealYouku {
		t.Fatalf("expected real Youku 流浪地球 movie candidate to remain, got %+v", candsLL)
	}
}
