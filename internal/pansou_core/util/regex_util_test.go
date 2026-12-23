package util

import "testing"

func TestGetLinkTypeAndPan115Pattern(t *testing.T) {
	cases := []string{
		"https://115.com/s/swabc123?password=ab12",
		"https://www.115.com/s/swabc123",
		"https://115cdn.com/s/swxyz99?password=xy89",
		"https://www.115cdn.com/s/swxyz99",
		"https://anxia.com/s/swanxia01",
		"https://www.anxia.com/s/swanxia01#ab12",
	}
	for _, u := range cases {
		if got := GetLinkType(u); got != "115" {
			t.Errorf("GetLinkType(%q)=%q, want 115", u, got)
		}
		if !Pan115Pattern.MatchString(u) {
			t.Errorf("Pan115Pattern should match %q", u)
		}
	}
	if GetLinkType("https://pan.quark.cn/s/abc") != "quark" {
		t.Fatal("quark URL should stay quark")
	}
	if Pan115Pattern.MatchString("https://pan.quark.cn/s/abc") {
		t.Fatal("Pan115Pattern should not match quark")
	}
}

func TestClean115PanURLStripsExtractCodeJunk(t *testing.T) {
	got := Clean115PanURL("https://115cdn.com/s/swlhgkr3h33?password=pa51%20%E6%8F%90%E5%8F%96%E7%A0%81:%20pa51")
	want := "https://115cdn.com/s/swlhgkr3h33?password=pa51"
	if got != want {
		t.Fatalf("Clean115PanURL=%q, want %q", got, want)
	}
}
