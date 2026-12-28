package danmaku

import (
	"math"
	"strconv"
	"testing"
	"time"
)

func TestDynamicEpisodeBudget(t *testing.T) {
	for seconds, want := range map[int]int{0: 6000, 600: 6000, 1500: 6000, 2700: 10800, 7200: 28800, 14400: 30000} {
		if got := episodeBudget(float64(seconds), nil); got != want {
			t.Fatalf("%ds: got %d, want %d", seconds, got, want)
		}
	}
	if preferredDuration(2700, 7200) != 2700 || preferredDuration(0, 7200) != 7200 {
		t.Fatal("duration priority")
	}
	if got := episodeBudget(math.NaN(), []Comment{{TimeSec: 3600}, {TimeSec: 86400}}); got != 14400 {
		t.Fatalf("outlier changed estimate: %d", got)
	}
}

func TestLongEpisodeSamplingKeepsTailAndLikes(t *testing.T) {
	raw := make([]Comment, 0, 36000)
	for i := 0; i < 36000; i++ {
		raw = append(raw, Comment{Text: strconv.Itoa(i), TimeSec: float64(i)/5, Like: i%50})
	}
	got := cleanEpisode(raw, 0, 7200)
	if len(got) != 28800 {
		t.Fatalf("got %d", len(got))
	}
	for i, c := range got {
		if c.Like < 10 || (i > 0 && got[i-1].TimeSec > c.TimeSec) {
			t.Fatalf("sampling or ordering error at %d", i)
		}
	}
	if got[len(got)-1].TimeSec < 7199 {
		t.Fatal("missing tail")
	}
}

func TestDynamicSamplingSparseAndExplicitLimits(t *testing.T) {
	raw := []Comment{{TimeSec: 0, Text: "a"}, {TimeSec: 1, Text: "a"}, {TimeSec: 1, Text: "a"},
		{TimeSec: 11, Text: "b"}, {TimeSec: 7200, Text: "end"}}
	if got := CleanAndSampleComments(raw, 3); len(got) != 3 || got[2].Text != "end" {
		t.Fatal(got)
	}
	if got := CleanAndSampleComments(raw, 2); len(got) != 2 {
		t.Fatal(got)
	}
	if got := cleanEpisode(raw, 0, 7200); len(got) != 4 {
		t.Fatal("deduplication changed")
	}
}

func TestLongEpisodesShareCacheBudget(t *testing.T) {
	cache := NewCache("", nil)
	items := make([]Comment, maxEpisodeBudget)
	for i := 0; i < 40; i++ {
		cache.mem[strconv.Itoa(i)] = memCacheEntry{resp: &MatchResponse{Items: items}, expiresAt: time.Now().Add(time.Hour)}
	}
	cache.putMem("new", &MatchResponse{Items: items}, time.Hour)
	if len(cache.mem) != 40 || cache.mem["new"].resp == nil {
		t.Fatal("cache exceeded comment budget or evicted new episode")
	}
}
