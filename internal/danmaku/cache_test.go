package danmaku

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestFlightCacheCancelAndReuse(t *testing.T) {
	var c flightCache[string]
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	load := func(context.Context) (string, int, bool, error) {
		if calls.Add(1) == 1 { close(started) }
		<-release
		return "comments", 8, true, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		_, err := c.get(ctx, "episode", time.Second, 8, 1024, load)
		finished <- err
	}()
	<-started
	cancel()
	if err := <-finished; !errors.Is(err, context.Canceled) { t.Fatalf("cancel: %v", err) }
	close(release)
	value, err := c.get(context.Background(), "episode", time.Second, 8, 1024, load)
	if err != nil || value != "comments" || calls.Load() != 1 { t.Fatalf("shared fetch: %q %v calls=%d", value, err, calls.Load()) }
	value, err = c.get(context.Background(), "episode", time.Second, 8, 1024, load)
	if err != nil || value != "comments" || calls.Load() != 1 { t.Fatalf("cache hit: %q %v calls=%d", value, err, calls.Load()) }
}

func TestFlightCacheBoundsAndExpiration(t *testing.T) {
	var c flightCache[string]
	c.store("a", "a", 6, 2, 10)
	c.store("b", "b", 6, 2, 10)
	if _, ok := c.lookup("a"); ok { t.Fatal("byte limit not enforced") }
	c.mu.Lock()
	entry := c.items["b"]
	entry.expires = time.Now().Add(-time.Second)
	c.items["b"] = entry
	c.mu.Unlock()
	if _, ok := c.lookup("b"); ok { t.Fatal("expired entry returned") }
	if c.bytes != 0 { t.Fatal("expired size not removed") }
	if cacheKey("base", "token1", "episode") == cacheKey("base", "token2", "episode") { t.Fatal("configuration isolation") }
}

func TestFlightCacheDoesNotCacheErrors(t *testing.T) {
	var c flightCache[string]
	var calls int
	load := func(context.Context) (string, int, bool, error) {
		calls++
		if calls == 1 { return "", 0, true, errors.New("temporary") }
		return "ok", 2, true, nil
	}
	_, _ = c.get(context.Background(), "episode", time.Second, 8, 1024, load)
	value, err := c.get(context.Background(), "episode", time.Second, 8, 1024, load)
	if err != nil || value != "ok" || calls != 2 { t.Fatalf("failed fetch was cached: %q %v %d", value, err, calls) }
}
