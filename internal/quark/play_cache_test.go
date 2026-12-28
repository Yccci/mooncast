package quark

import (
	"context"
	"errors"
	"testing"
)

func TestPlaybackCacheRefreshAndIsolation(t *testing.T) {
	var cache playCache[int]
	calls := 0
	fetch := func(context.Context) (int, error) {
		calls++
		return calls, nil
	}
	ctx := context.Background()
	for _, step := range []struct{
		ctx context.Context
		key string
		want int
	}{
		{ctx, "a", 1}, {ctx, "a", 1}, {ctx, "b", 2},
		{WithFreshPlayback(ctx), "a", 3}, {ctx, "a", 3},
	} {
		if got, err := cache.get(step.ctx, step.key, fetch); err != nil || got != step.want {
			t.Fatalf("key %q: got %d, %v, want %d", step.key, got, err, step.want)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := cache.get(cancelled, "a", fetch); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled request returned cached data")
	}
}

func TestPlaybackCacheDoesNotRetainFailure(t *testing.T) {
	var cache playCache[int]
	ctx := context.Background()
	_, err := cache.get(ctx, "item", func(context.Context) (int, error) {
		return 0, errors.New("temporary")
	})
	if err == nil { t.Fatal("missing error") }
	value, err := cache.get(ctx, "item", func(context.Context) (int, error) { return 7, nil })
	if err != nil || value != 7 { t.Fatal("failed fetch blocked recovery") }
}

func TestPlaybackCooldown(t *testing.T) {
	var gate cooldown
	if gate.IsOpen() { t.Fatal("new gate is open") }
	gate.trip()
	if !gate.IsOpen() { t.Fatal("gate did not open") }
	if IsRateLimitOrBanError(errors.New("file 42900 missing")) { t.Fatal("file id treated as rate limit") }
	if !IsRateLimitOrBanError(errors.New("夸克 HTTP 429")) { t.Fatal("rate limit missed") }
}
