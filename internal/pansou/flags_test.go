package pansou

import "testing"

func TestSettingEnabled(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"", true},
		{"1", true},
		{"true", true},
		{"0", false},
		{"false", false},
		{"FALSE", false},
		{" 0 ", false},
	}
	for _, c := range cases {
		if got := SettingEnabled(c.in); got != c.want {
			t.Errorf("SettingEnabled(%q)=%v, want %v", c.in, got, c.want)
		}
	}
}
