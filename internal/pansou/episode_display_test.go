package pansou

import "testing"

func TestShareEpisodeLabel(t *testing.T) {
	for _, tc := range []struct{ title, want string }{
		{"云初令 更新至05集 IQ 4K SDR", "更至5集"},
		{"云初令 (2026) 4K HDR 超前更新24集完结", "更至24集"},
		{"云初令 24集完结", "全24集"},
		{"云初令 全24集", "全24集"},
		{"云初令 共24集", "共24集"},
		{"云初令 S01E21 4K WEB-DL", "第21集"},
		{"云初令 第21集（共24集）", "第21集"},
		{"云初令 1-5集", "1-5集"},
		{"云初令 S01E01-E05", "1-5集"},
		{"云初令 1-24集 完结", "全24集"},
		{"云初令 更新至10集（共40集）", "更至10集"},
		{"综艺 更新至1120期", ""},
		{"电影 2026 4K 36.1GB", ""},
	} {
		t.Run(tc.title, func(t *testing.T) {
			if got := shareEpisodeLabel(tc.title); got != tc.want {
				t.Fatalf("label = %q, want %q", got, tc.want)
			}
		})
	}
}
