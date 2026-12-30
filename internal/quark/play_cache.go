package quark

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
	"mooncast/internal/domain"
)

// 每个客户端独立计时，限流期间只拦截网络请求，已有缓存仍可用。
type cooldown struct {
	mu sync.Mutex
	until time.Time
}

func (c *Client) CircuitBreaker() *cooldown { return &c.gate }

func (g *cooldown) IsOpen() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return time.Now().Before(g.until)
}

func (g *cooldown) trip() {
	g.mu.Lock()
	g.until = time.Now().Add(time.Minute)
	g.mu.Unlock()
}

func IsRateLimitOrBanError(err error) bool {
	if err == nil { return false }
	s := err.Error()
	return strings.Contains(s, "HTTP 429") || rateLimitedMessage(s)
}

func rateLimitedMessage(s string) bool {
	return strings.Contains(s, "请求过于频繁") || strings.Contains(s, "访问频繁")
}

type refreshPlaybackKey struct{}

func WithFreshPlayback(ctx context.Context) context.Context {
	return context.WithValue(ctx, refreshPlaybackKey{}, true)
}

type playResult[T any] struct {
	value T
	expires time.Time
}

type playCache[T any] struct {
	capacity int
	mu sync.Mutex
	items map[string]playResult[T]
	group singleflight.Group
}

func (c *playCache[T]) get(ctx context.Context, key string, fetch func(context.Context) (T, error)) (T, error) {
	return c.getFor(ctx, key, 3*time.Minute, fetch)
}

func (c *playCache[T]) getFor(ctx context.Context, key string, ttl time.Duration, fetch func(context.Context) (T, error)) (T, error) {
	var zero T
	if err := ctx.Err(); err != nil { return zero, err }
	fresh, _ := ctx.Value(refreshPlaybackKey{}).(bool)
	if fresh {
		c.mu.Lock()
		delete(c.items, key)
		c.mu.Unlock()
	}
	ch := c.group.DoChan(key, func() (any, error) {
		c.mu.Lock()
		entry, ok := c.items[key]
		c.mu.Unlock()
		if !fresh && ok && time.Now().Before(entry.expires) { return entry.value, nil }
		work, cancel := context.WithTimeout(context.WithoutCancel(ctx), 25*time.Second)
		defer cancel()
		value, err := fetch(work)
		if err != nil { return nil, err }
		c.mu.Lock()
		if c.items == nil { c.items = make(map[string]playResult[T]) }
		limit := c.capacity
		if limit <= 0 { limit = 256 }
		if len(c.items) >= limit {
			for k, v := range c.items {
				if time.Now().After(v.expires) { delete(c.items, k) }
			}
			if len(c.items) >= limit {
				for k := range c.items { delete(c.items, k); break }
			}
		}
		c.items[key] = playResult[T]{value, time.Now().Add(ttl)}
		c.mu.Unlock()
		return value, nil
	})
	select {
	case <-ctx.Done(): return zero, ctx.Err()
	case result := <-ch:
		if result.Err != nil { return zero, result.Err }
		return result.Val.(T), nil
	}
}

func (c *Client) cachedDownload(ctx context.Context, base, fid string) (*downloadEntry, error) {
	key := fmt.Sprintf("%x:%s:%s", sha256.Sum256([]byte(c.CurrentCookie())), base, fid)
	return c.downloads.get(ctx, key, func(work context.Context) (*downloadEntry, error) {
		return c.requestDownloadOnceTo(work, base, fid)
	})
}

type qualitySet struct {
	list []StreamingQuality
	best *streamingResult
}

func (c *TVClient) ListStreamingQualities(ctx context.Context, fid string, pref StreamingPreference) ([]StreamingQuality, *streamingResult, error) {
	_, _, token, _ := c.Snapshot()
	key := fmt.Sprintf("%x:%s:%s:%t", sha256.Sum256([]byte(token)), fid, pref.PreferredResolution, pref.AllowDolby)
	set, err := c.qualities.get(ctx, key, func(work context.Context) (qualitySet, error) {
		list, best, err := c.fetchQualities(work, fid, pref)
		return qualitySet{list, best}, err
	})
	var best *streamingResult
	if set.best != nil {
		copy := *set.best
		if copy.Info != nil {
			info := *copy.Info
			copy.Info = &info
		}
		best = &copy
	}
	return append([]StreamingQuality(nil), set.list...), best, err
}

func (c *TVClient) ResolveOriginalDownload(ctx context.Context, fid string) (*domain.DownloadInfo, error) {
	_, _, token, _ := c.Snapshot()
	key := fmt.Sprintf("%x:%s", sha256.Sum256([]byte(token)), fid)
	info, err := c.originals.getFor(ctx, key, originalDownloadTTL, func(work context.Context) (*domain.DownloadInfo, error) {
		return c.fetchOriginal(work, fid)
	})
	if info == nil { return nil, err }
	copy := *info
	return &copy, err
}
