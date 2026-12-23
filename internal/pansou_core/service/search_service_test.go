package service

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"mooncast/internal/pansou_core/model"
)

func TestMergeResultsByTypeDigestPostIsolation(t *testing.T) {
	var lines []string
	var links []model.Link
	for i := 1; i <= 10; i++ {
		title := fmt.Sprintf("无关剧集%d (2026) 4K", i)
		if i == 7 {
			title = "两|京|十|五|日 (2026) 4K HDR 更16集"
		}
		u := fmt.Sprintf("https://pan.quark.cn/s/digest%02d", i)
		lines = append(lines, title)
		lines = append(lines, "夸克链接："+u)
		links = append(links, model.Link{
			Type: "quark",
			URL:  u,
		})
	}

	digestResult := model.SearchResult{
		MessageID: "1001",
		Channel:   "TG654TG",
		Datetime:  time.Now(),
		Title:     "11/23 影视更新",
		Content:   strings.Join(lines, "\n"),
		Links:     links,
	}

	merged := mergeResultsByType([]model.SearchResult{digestResult}, "两京十五日", []string{"quark"})
	got := merged["quark"]
	if len(got) != 1 {
		t.Fatalf("expected exactly 1 matched link from 10-link digest post, got %d: %+v", len(got), got)
	}
	if got[0].URL != "https://pan.quark.cn/s/digest07" {
		t.Fatalf("expected digest07 link, got %s", got[0].URL)
	}
	if got[0].Source != "tg:TG654TG" {
		t.Fatalf("expected source tg:TG654TG, got %s", got[0].Source)
	}

	// 单部作品帖（<= 2 条链接且非泛汇总标题）仍支持正文关键词兜底放行与防和谐归一化匹配
	singlePost := model.SearchResult{
		MessageID: "1002",
		Channel:   "TG654TG",
		Datetime:  time.Now(),
		Title:     "热门新剧分享",
		Content:   "剧名：两·京·十·五·日 (2026)\n画质：4K HDR\n链接：https://pan.quark.cn/s/single01",
		Links: []model.Link{
			{Type: "quark", URL: "https://pan.quark.cn/s/single01"},
		},
	}
	mergedSingle := mergeResultsByType([]model.SearchResult{singlePost}, "两京十五日", []string{"quark"})
	if len(mergedSingle["quark"]) != 1 || mergedSingle["quark"][0].URL != "https://pan.quark.cn/s/single01" {
		t.Fatalf("expected single post fallback match to keep link, got %+v", mergedSingle["quark"])
	}
}

func TestMergeResultsByTypeInfers115FromURL(t *testing.T) {
	results := []model.SearchResult{
		{
			UniqueID: "plugin-115-1",
			Title:    "测试电影 4K",
			Content:  "https://115cdn.com/s/swabc123?password=ab12",
			Datetime: time.Now(),
			Links: []model.Link{
				{Type: "others", URL: "https://115cdn.com/s/swabc123?password=ab12", Password: "ab12"},
			},
		},
		{
			UniqueID: "plugin-115-2",
			Title:    "测试电影 1080P",
			Content:  "https://www.anxia.com/s/swanxia01",
			Datetime: time.Now(),
			Links: []model.Link{
				{Type: "", URL: "https://www.anxia.com/s/swanxia01"},
			},
		},
		{
			UniqueID: "plugin-quark-1",
			Title:    "测试电影 HDR",
			Content:  "https://pan.quark.cn/s/quark01",
			Datetime: time.Now(),
			Links: []model.Link{
				{Type: "quark", URL: "https://pan.quark.cn/s/quark01"},
			},
		},
	}

	merged := mergeResultsByType(results, "测试电影", []string{"quark", "115"})
	if len(merged["115"]) != 2 {
		t.Fatalf("expected 2 inferred 115 links, got %d: %+v", len(merged["115"]), merged["115"])
	}
	if len(merged["quark"]) != 1 {
		t.Fatalf("expected 1 quark link, got %d: %+v", len(merged["quark"]), merged["quark"])
	}
	if _, dropped := merged["others"]; dropped {
		t.Fatalf("115cdn URL tagged others should not stay in others bucket: %+v", merged["others"])
	}

	only115 := mergeResultsByType(results, "测试电影", []string{"115"})
	if len(only115["115"]) != 2 {
		t.Fatalf("115-only filter expected 2 inferred 115 links, got %d: %+v", len(only115["115"]), only115["115"])
	}
	if _, keepQuark := only115["quark"]; keepQuark {
		t.Fatalf("115-only filter should drop quark bucket: %+v", only115["quark"])
	}
}

func TestMergeResultsByType115PrefixFallsBackToResultTitle(t *testing.T) {
	results := []model.SearchResult{
		{
			UniqueID: "wanou-1",
			Title:    "此刻的生活 4K",
			Content:  "115链接：https://115cdn.com/s/swlife01?password=ab12",
			Datetime: time.Now(),
			Links: []model.Link{
				{Type: "others", URL: "https://115cdn.com/s/swlife01?password=ab12", Password: "ab12"},
			},
		},
	}
	merged := mergeResultsByType(results, "此刻的生活", []string{"115"})
	if len(merged["115"]) != 1 {
		t.Fatalf("expected 115 prefix line to keep the share, got %d: %+v", len(merged["115"]), merged["115"])
	}
	if !strings.Contains(merged["115"][0].Note, "此刻的生活") {
		t.Fatalf("expected result title as note, got %q", merged["115"][0].Note)
	}
}
