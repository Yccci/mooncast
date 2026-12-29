package danmaku

import (
	"compress/gzip"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"mooncast/internal/httpx"
)

const (
	memCacheOKTTL      = 30 * time.Minute
	memCacheFailTTL    = 60 * time.Second
	memCacheMaxEntries = 200

	diskCacheTTL       = 30 * 24 * time.Hour
	diskCacheMaxBytes  = 500 << 20 // 500 MB 硬上限
	diskCacheTrimBytes = 400 << 20 // 超限自动淘汰至 400 MB
	diskPruneInterval  = 2 * time.Minute
)

type memCacheEntry struct {
	resp      *MatchResponse
	expiresAt time.Time
}

type diskCachePayload struct {
	SavedAt int64          `json:"saved_at"`
	Resp    *MatchResponse `json:"resp"`
}

// Cache 提供 L1 内存 TTL + L2 磁盘 gzip 持久化（500MB LRU + 正在播集保护）+ 失败短负缓存。
type Cache struct {
	dir string
	log *slog.Logger

	mu      sync.RWMutex
	mem     map[string]memCacheEntry
	playing map[string]time.Time // 正在播的集短期受保护，LRU 淘汰时跳过

	pruneMu   sync.Mutex
	lastPrune time.Time
}

func NewCache(dataDir string, log *slog.Logger) *Cache {
	dir := ""
	if dataDir != "" {
		dir = filepath.Join(dataDir, "danmaku")
		_ = os.MkdirAll(dir, 0o700)
	}
	return &Cache{
		dir:     dir,
		log:     log,
		mem:     make(map[string]memCacheEntry, 64),
		playing: make(map[string]time.Time, 16),
	}
}

func CacheKeyHash(key string) string {
	sum := sha1.Sum([]byte(key))
	return hex.EncodeToString(sum[:])
}

func cloneMatchResp(src *MatchResponse, cached bool) *MatchResponse {
	if src == nil {
		return nil
	}
	cp := *src
	cp.Meta.Cached = cached
	if len(src.Meta.Sources) > 0 {
		cp.Meta.Sources = append([]MatchSource(nil), src.Meta.Sources...)
	}
	if len(src.Items) > 0 {
		cp.Items = make([]Comment, len(src.Items))
		copy(cp.Items, src.Items)
	} else {
		cp.Items = []Comment{}
	}
	return &cp
}

func (c *Cache) markPlaying(hash string) {
	c.mu.Lock()
	c.playing[hash] = time.Now().Add(2 * time.Hour)
	c.mu.Unlock()
}

func (c *Cache) Get(key string) (*MatchResponse, bool) {
	if c == nil {
		return nil, false
	}
	hash := CacheKeyHash(key)
	now := time.Now()

	// L1 内存查询
	c.mu.RLock()
	ent, ok := c.mem[hash]
	c.mu.RUnlock()
	if ok && now.Before(ent.expiresAt) {
		if ent.resp != nil && ent.resp.Matched {
			c.markPlaying(hash)
		}
		hit := cloneMatchResp(ent.resp, true)
		hit.cacheTier = "内存"
		return hit, true
	}

	// L2 磁盘查询（仅持久化成功匹配结果）
	if c.dir == "" {
		return nil, false
	}
	diskPath := filepath.Join(c.dir, hash+".json.gz")
	info, err := os.Stat(diskPath)
	if err != nil {
		return nil, false
	}
	if now.Sub(info.ModTime()) > diskCacheTTL {
		_ = os.Remove(diskPath)
		return nil, false
	}
	f, err := os.Open(diskPath)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		_ = os.Remove(diskPath)
		return nil, false
	}
	defer gz.Close()
	raw, err := io.ReadAll(io.LimitReader(gz, 16<<20))
	if err != nil {
		return nil, false
	}
	var payload diskCachePayload
	if err := json.Unmarshal(raw, &payload); err != nil || payload.Resp == nil || !payload.Resp.Matched {
		_ = os.Remove(diskPath)
		return nil, false
	}
	// 刷新最近访问时间并回填 L1
	_ = os.Chtimes(diskPath, now, now)
	c.markPlaying(hash)
	c.putMem(hash, payload.Resp, memCacheOKTTL)
	hit := cloneMatchResp(payload.Resp, true)
	hit.cacheTier = "磁盘"
	return hit, true
}

func (c *Cache) Set(key string, resp *MatchResponse) {
	c.SetWithOptions(key, resp, true, memCacheOKTTL)
}

func (c *Cache) SetWithOptions(key string, resp *MatchResponse, persistDisk bool, okMemTTL time.Duration) {
	if c == nil || resp == nil {
		return
	}
	hash := CacheKeyHash(key)
	if !resp.Matched {
		// 失败或无匹配仅写 60 秒内存负缓存，绝不污染磁盘
		c.putMem(hash, resp, memCacheFailTTL)
		return
	}
	if okMemTTL <= 0 {
		okMemTTL = memCacheOKTTL
	}
	c.markPlaying(hash)
	c.putMem(hash, resp, okMemTTL)
	if persistDisk {
		c.writeDisk(hash, resp)
	}
}

func (c *Cache) Delete(key string) {
	if c == nil {
		return
	}
	hash := CacheKeyHash(key)
	c.mu.Lock()
	delete(c.mem, hash)
	c.mu.Unlock()
	if c.dir != "" {
		_ = os.Remove(filepath.Join(c.dir, hash+".json.gz"))
	}
}

func (c *Cache) putMem(hash string, resp *MatchResponse, ttl time.Duration) {
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	// 保持原有 200 × 6000 条的总容量，长视频按实际条数占用缓存。
	const maxItems = memCacheMaxEntries * minEpisodeBudget
	items := len(resp.Items)
	for k, entry := range c.mem {
		if k == hash || !now.Before(entry.expiresAt) {
			delete(c.mem, k)
			continue
		}
		items += len(entry.resp.Items)
	}
	for len(c.mem) > 0 && (len(c.mem) >= memCacheMaxEntries || items > maxItems) {
		var victim string
		var earliest time.Time
		for k, entry := range c.mem {
			if earliest.IsZero() || entry.expiresAt.Before(earliest) {
				victim, earliest = k, entry.expiresAt
			}
		}
		items -= len(c.mem[victim].resp.Items)
		delete(c.mem, victim)
	}
	c.mem[hash] = memCacheEntry{
		resp:      cloneMatchResp(resp, true),
		expiresAt: now.Add(ttl),
	}
}

func (c *Cache) writeDisk(hash string, resp *MatchResponse) {
	if c.dir == "" {
		return
	}
	payload := diskCachePayload{
		SavedAt: time.Now().Unix(),
		Resp:    cloneMatchResp(resp, true),
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	var buf []byte
	{
		var sb writeBytesBuf
		gz := gzip.NewWriter(&sb)
		if _, err := gz.Write(raw); err != nil {
			_ = gz.Close()
			return
		}
		if err := gz.Close(); err != nil {
			return
		}
		buf = sb.b
	}
	diskPath := filepath.Join(c.dir, hash+".json.gz")
	if err := httpx.WriteFileAtomic(diskPath, buf, 0o600); err != nil && c.log != nil {
		c.log.Warn("写入弹幕磁盘缓存失败", "file", filepath.Base(diskPath), "err", err)
		return
	}
	c.maybePruneDisk()
}

type writeBytesBuf struct{ b []byte }

func (w *writeBytesBuf) Write(p []byte) (int, error) {
	w.b = append(w.b, p...)
	return len(p), nil
}

func (c *Cache) maybePruneDisk() {
	now := time.Now()
	c.pruneMu.Lock()
	if !c.lastPrune.IsZero() && now.Sub(c.lastPrune) < diskPruneInterval {
		c.pruneMu.Unlock()
		return
	}
	c.lastPrune = now
	c.pruneMu.Unlock()
	go c.PruneDiskNow(diskCacheMaxBytes, diskCacheTrimBytes)
}

func (c *Cache) PruneDiskNow(maxBytes, targetBytes int64) {
	if c == nil || c.dir == "" || maxBytes <= 0 {
		return
	}
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return
	}
	now := time.Now()
	c.mu.RLock()
	protected := make(map[string]struct{}, len(c.playing))
	for h, exp := range c.playing {
		if now.Before(exp) {
			protected[h+".json.gz"] = struct{}{}
		}
	}
	c.mu.RUnlock()

	type fileMeta struct {
		name    string
		path    string
		size    int64
		modTime time.Time
	}
	var files []fileMeta
	var total int64
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		info, err := ent.Info()
		if err != nil {
			continue
		}
		total += info.Size()
		files = append(files, fileMeta{
			name:    ent.Name(),
			path:    filepath.Join(c.dir, ent.Name()),
			size:    info.Size(),
			modTime: info.ModTime(),
		})
	}
	if total <= maxBytes {
		return
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].modTime.Before(files[j].modTime)
	})
	removed := 0
	for _, f := range files {
		if total <= targetBytes {
			break
		}
		if _, isPlaying := protected[f.name]; isPlaying {
			continue
		}
		if os.Remove(f.path) == nil {
			total -= f.size
			removed++
		}
	}
	if removed > 0 && c.log != nil {
		c.log.Info("弹幕本地磁盘缓存超限已自动淘汰旧集", "removed", removed, "remain_bytes", total)
	}
}
