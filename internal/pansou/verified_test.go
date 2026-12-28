package pansou

import "testing"

func TestVerifiedFirstKeepsOrderAndPool(t *testing.T) {
	pool := []SearchItem{
		{URL: "a"}, {URL: "b", Verified: true}, {URL: "c"}, {URL: "d", Verified: true},
	}
	got := verifiedFirst(pool)
	for i, want := range []string{"b", "d", "a", "c"} {
		if got[i].URL != want { t.Fatalf("position %d: %s", i, got[i].URL) }
	}
	if pool[0].URL != "a" { t.Fatal("reordered shared pool") }
}
