package pansou

import "testing"

func TestSplitSearchCardTitle(t *testing.T) {
	for _, tc := range []struct{ title, query, name, detail string }{
		{"云初令 (2026) HDR · 高码率", "云初令", "云初令 (2026)", "HDR · 高码率"},
		{"云初令 S01E21 4K WEB-DL", "云初令", "云初令", "S01E21 4K WEB-DL"},
		{"云初令更新至5集", "云初令", "云初令", "更新至5集"},
		{"云初令前传 4K", "云初令", "云初令前传 4K", ""},
		{"其他标题 4K", "云初令", "其他标题 4K", ""},
		{"云初令", "云初令", "云初令", ""},
	} {
		name, detail := splitSearchCardTitle(tc.title, tc.query)
		if name != tc.name || detail != tc.detail {
			t.Errorf("%q: got %q, %q; want %q, %q", tc.title, name, detail, tc.name, tc.detail)
		}
	}
}
