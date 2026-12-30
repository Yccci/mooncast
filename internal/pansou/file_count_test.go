package pansou

import "testing"

func TestConfirmedShareFileCount(t *testing.T) {
	for _, tc := range []struct {
		name string
		filesOnly, topCount, listed int
		hasDir bool
		want int
	}{
		{"provider total", 24, 1, 1, true, 24},
		{"complete flat list", -1, 5, 5, false, 5},
		{"partial list", -1, 24, 10, false, 0},
		{"folder count is not file count", -1, 1, 1, true, 0},
		{"unknown", -1, 0, 5, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := confirmedShareFileCount(tc.filesOnly, tc.topCount, tc.listed, tc.hasDir); got != tc.want {
				t.Fatalf("count = %d, want %d", got, tc.want)
			}
		})
	}
}
