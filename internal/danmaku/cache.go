package danmaku

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const cacheTTL = 24 * time.Hour

// Bounded in-memory cache. Keys include a hash of upstream configuration,
// so changing endpoint or token cannot return data from the previous source.
type cacheEntry[T any] struct {
	value T
	size int
	expires time.Time
	used time.Time
}

type flightCache[T any] struct {
	mu sync.Mutex
	items map[string]cacheEntry[T]
	bytes int
	active int
	group singleflight.Group
}

func cacheKey(parts ...string) string {
	b, _ := json.Marshal(parts)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (c *flightCache[T]) lookup(key string) (T, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.items[key]
	if ok {
		now := time.Now()
		if now.Before(entry.expires) {
			entry.used = now
			c.items[key] = entry
			return entry.value, true
		}
		delete(c.items, key)
		c.bytes -= entry.size
	}
	var zero T
	return zero, false
}

func (c *flightCache[T]) store(key string, value T, size, maxEntries, maxBytes int) {
	if size > maxBytes { return }
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if c.items == nil { c.items = make(map[string]cacheEntry[T]) }
	for k, v := range c.items {
		if k == key || !now.Before(v.expires) {
			delete(c.items, k)
			c.bytes -= v.size
		}
	}
	for len(c.items) >= maxEntries || c.bytes + size > maxBytes {
		oldestKey := ""
		var oldest time.Time
		for k, v := range c.items {
			if oldestKey == "" || v.used.Before(oldest) { oldestKey, oldest = k, v.used }
		}
		if oldestKey == "" { break }
		c.bytes -= c.items[oldestKey].size
		delete(c.items, oldestKey)
	}
	c.items[key] = cacheEntry[T]{value: value, size: size, expires: now.Add(cacheTTL), used: now}
	c.bytes += size
}

// A cancelled caller stops waiting immediately, but a shared in-flight fetch
// can complete and warm the cache for other callers. Both time and concurrent
// distinct upstream operations are bounded, even if clients disconnect.
type flightValue[T any] struct {
	value T
	source string
}

func (c *flightCache[T]) get(ctx context.Context, key string, timeout time.Duration, maxEntries, maxBytes int,
	load func(context.Context) (T, int, bool, error)) (T, error) {
	value, _, err := c.getWithSource(ctx, key, timeout, maxEntries, maxBytes, load)
	return value, err
}

// Source describes how the successful result was obtained, without guessing
// from a separate cache lookup that could race with an in-flight fetch.
func (c *flightCache[T]) getWithSource(ctx context.Context, key string, timeout time.Duration, maxEntries, maxBytes int,
	load func(context.Context) (T, int, bool, error)) (T, string, error) {
	var zero T
	if err := ctx.Err(); err != nil { return zero, "", err }
	if value, ok := c.lookup(key); ok { return value, "cache", nil }
	ch := c.group.DoChan(key, func() (any, error) {
		if value, ok := c.lookup(key); ok { return flightValue[T]{value, "cache"}, nil }
		c.mu.Lock()
		if c.active >= 8 {
			c.mu.Unlock()
			return zero, errors.New("danmaku upstream busy")
		}
		c.active++
		c.mu.Unlock()
		defer func(){ c.mu.Lock(); c.active--; c.mu.Unlock() }()
		work, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		value, size, cacheable, err := load(work)
		if err == nil && cacheable { c.store(key, value, size, maxEntries, maxBytes) }
		return flightValue[T]{value, "upstream"}, err
	})
	select {
	case <-ctx.Done():
		return zero, "", ctx.Err()
	case result := <-ch:
		if result.Err != nil { return zero, "", result.Err }
		v := result.Val.(flightValue[T])
		source := v.source
		if source == "upstream" && result.Shared { source = "shared" }
		return v.value, source, nil
	}
}
