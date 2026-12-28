//go:build live_danmaku

package danmaku

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

type goldenCase struct {
	Category string
	Name     string
	Req      MatchRequest
	// MustNotContain 若命中标题包含这些关键词则判定为严重错配（红线）
	MustNotContain []string
	// AllowNoSource 少数国内已下架版权作品允许诚实返回未命中（但绝不能错配！）
	AllowNoSource bool
}

func TestGolden20Live(t *testing.T) {
	cases := []goldenCase{
		// ---- 5 部新电影 ----
		{Category: "新电影", Name: "哪吒之魔童闹海(2025)", Req: MatchRequest{Title: "哪吒之魔童闹海", FileName: "哪吒之魔童闹海.2025.2160p.HDR.mkv", MediaType: "movie", Year: 2025, DurationSec: 8640}, MustNotContain: []string{"魔童降世"}},
		{Category: "新电影", Name: "流浪地球2(2023)", Req: MatchRequest{Title: "流浪地球2", FileName: "流浪地球2.The.Wandering.Earth.II.2023.4K.mkv", MediaType: "movie", Year: 2023, DurationSec: 10380}},
		{Category: "新电影", Name: "抓娃娃(2024)", Req: MatchRequest{Title: "抓娃娃", FileName: "抓娃娃.Successor.2024.1080p.mp4", MediaType: "movie", Year: 2024, DurationSec: 7980}},
		{Category: "新电影", Name: "周处除三害(2023)", Req: MatchRequest{Title: "周处除三害", FileName: "周处除三害.2023.4K.60fps.mkv", MediaType: "movie", Year: 2023, DurationSec: 8040}},
		{Category: "新电影", Name: "沙丘2(2024)", Req: MatchRequest{Title: "沙丘2", FileName: "Dune.Part.Two.沙丘2.2024.2160p.DV.mkv", MediaType: "movie", Year: 2024, DurationSec: 9960}},

		// ---- 5 部老电影 ----
		{Category: "老电影", Name: "霸王别姬(1993)", Req: MatchRequest{Title: "霸王别姬", FileName: "霸王别姬.1993.修复版.BluRay.mkv", MediaType: "movie", Year: 1993, DurationSec: 10260}},
		{Category: "老电影", Name: "让子弹飞(2010)", Req: MatchRequest{Title: "让子弹飞", FileName: "让子弹飞.Let.the.Bullets.Fly.2010.1080p.mkv", MediaType: "movie", Year: 2010, DurationSec: 7920}},
		{Category: "老电影", Name: "功夫(2004)", Req: MatchRequest{Title: "功夫", FileName: "功夫.Kung.Fu.Hustle.2004.Remux.mkv", MediaType: "movie", Year: 2004, DurationSec: 5940}, MustNotContain: []string{"熊猫", "瑜伽", "小子"}},
		{Category: "老电影", Name: "大话西游之大圣娶亲(1995)", Req: MatchRequest{Title: "大话西游之大圣娶亲", FileName: "大话西游之大圣娶亲.1995.国粤双语.mkv", MediaType: "movie", Year: 1995, DurationSec: 5940}, MustNotContain: []string{"月光宝盒"}},
		{Category: "老电影", Name: "肖申克的救赎(1994)", Req: MatchRequest{Title: "肖申克的救赎", FileName: "肖申克的救赎.1994.4K.HDR.mkv", MediaType: "movie", Year: 1994, DurationSec: 8520}},

		// ---- 5 部电视剧 ----
		{Category: "电视剧", Name: "庆余年第二季 S02E01", Req: MatchRequest{Title: "庆余年", FileName: "庆余年.第二季.S02E01.2160p.HQ.mkv", MediaType: "tv", Year: 2024, Season: 2, Episode: 1, DurationSec: 2760}, MustNotContain: []string{"第三季"}},
		{Category: "电视剧", Name: "狂飙 S01E01", Req: MatchRequest{Title: "狂飙", FileName: "狂飙.E01.2023.4K.mkv", MediaType: "tv", Year: 2023, Season: 1, Episode: 1, DurationSec: 2700}},
		{Category: "电视剧", Name: "三体真人剧 S01E05", Req: MatchRequest{Title: "三体", FileName: "三体.Three-Body.2023.S01E05.4K.mkv", MediaType: "tv", Year: 2023, Season: 1, Episode: 5, DurationSec: 2700}, MustNotContain: []string{"动画"}},
		{Category: "电视剧", Name: "漫长的季节 S01E01", Req: MatchRequest{Title: "漫长的季节", FileName: "漫长的季节.S01E01.2023.1080p.mkv", MediaType: "tv", Year: 2023, Season: 1, Episode: 1, DurationSec: 3900}},
		{Category: "电视剧", Name: "甄嬛传 S01E10", Req: MatchRequest{Title: "甄嬛传", FileName: "后宫甄嬛传.EP10.2011.1080p.mkv", MediaType: "tv", Year: 2011, Season: 1, Episode: 10, DurationSec: 2700}},

		// ---- 5 部动漫 ----
		{Category: "动漫", Name: "凡人修仙传 S01E01", Req: MatchRequest{Title: "凡人修仙传", FileName: "凡人修仙传.S01E01.4K.mkv", MediaType: "anime", Year: 2020, Season: 1, Episode: 1, DurationSec: 1200}},
		{Category: "动漫", Name: "斗破苍穹年番 E01", Req: MatchRequest{Title: "斗破苍穹", FileName: "斗破苍穹.年番.E01.4K.mkv", MediaType: "anime", Year: 2022, Episode: 1, DurationSec: 1200}},
		{Category: "动漫", Name: "进击的巨人最终季 S04E01", Req: MatchRequest{Title: "进击的巨人", FileName: "进击的巨人.S04E01.1080p.mkv", MediaType: "anime", Year: 2020, Season: 4, Episode: 1, DurationSec: 1440}, AllowNoSource: true},
		{Category: "动漫", Name: "鬼灭之刃 S01E19", Req: MatchRequest{Title: "鬼灭之刃", FileName: "鬼灭之刃.S01E19.1080p.mkv", MediaType: "anime", Year: 2019, Season: 1, Episode: 19, DurationSec: 1440}},
		{Category: "动漫", Name: "铃芽之旅(2022剧场版)", Req: MatchRequest{Title: "铃芽之旅", FileName: "铃芽之旅.Suzume.2022.4K.mkv", MediaType: "movie", Year: 2022, DurationSec: 7320}},
	}

	svc := NewService(t.TempDir(), nil)
	matchedCount := 0
	mismatchCount := 0
	var totalMs int64

	fmt.Println("\n| # | 分类 | 样本 | 平台 | 命中标题 | 年份 | 集 | 条数 | P95/片长 | 耗时ms | 结论 |")
	fmt.Println("|---|---|---|---|---|---|---|---|---|---|---|")
	for idx, tc := range cases {
		ctx, cancel := context.WithTimeout(context.Background(), 14*time.Second)
		t0 := time.Now()
		res, err := svc.Match(ctx, tc.Req)
		elapsed := time.Since(t0).Milliseconds()
		cancel()
		totalMs += elapsed

		status := "PASS"
		if err != nil {
			status = "ERR:" + err.Error()
		} else if !res.Matched {
			if tc.AllowNoSource {
				status = "PASS(无源诚实降级)"
			} else {
				status = "MISS(" + res.EmptyReason + ")"
			}
		} else {
			matchedCount++
			for _, bad := range tc.MustNotContain {
				if strings.Contains(res.Meta.Title, bad) {
					mismatchCount++
					status = "FAIL(严重错配:" + bad + ")"
					break
				}
			}
		}

		prov, title, yr, ep, cnt, cov := "-", "-", 0, 0, 0, "-"
		if res != nil && res.Matched {
			prov = res.Meta.ProviderLabel
			title = res.Meta.Title
			yr = res.Meta.Year
			ep = res.Meta.EpisodeNum
			cnt = res.Meta.Count
			cov = fmt.Sprintf("%.0f%%", res.Meta.Cover*100)
		}
		fmt.Printf("| %d | %s | %s | %s | %s | %d | %d | %d | %s | %d | %s |\n",
			idx+1, tc.Category, tc.Name, prov, title, yr, ep, cnt, cov, elapsed, status)
	}
	fmt.Printf("\nSUMMARY: matched=%d/20 mismatch=%d avg_ms=%d\n", matchedCount, mismatchCount, totalMs/int64(len(cases)))
	if mismatchCount > 0 {
		t.Fatalf("detected %d serious mismatches!", mismatchCount)
	}
}
