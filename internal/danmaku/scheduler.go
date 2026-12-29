package danmaku

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

type searchEntry struct {
	rows  []AnimeCandidate
	until time.Time
}

type sourceHealth struct {
	failures int
	until    time.Time
}

type rememberedSource struct {
	candidate AnimeCandidate
	until     time.Time
}

type matchScheduler struct {
	mu       sync.Mutex
	searches map[string]searchEntry
	health   map[string]sourceHealth
	history  map[string]rememberedSource
	flights  singleflight.Group
	pending  map[string]*time.Timer
	warm     map[string]warmEpisode
	active   bool
}

func (s *Service) searchSource(ctx context.Context, name, kw string, search func(context.Context, string) ([]AnimeCandidate, error)) []AnimeCandidate {
	m := &s.scheduler
	key := name + "\x00" + kw
	m.mu.Lock()
	if ent, ok := m.searches[key]; ok && time.Now().Before(ent.until) {
		m.mu.Unlock()
		return ent.rows
	}
	blocked := time.Now().Before(m.health[name].until)
	m.mu.Unlock()
	if blocked || ctx.Err() != nil {
		return nil
	}
	ch := m.flights.DoChan(key, func() (any, error) {
		// 合并请求不随第一个等待者退出，所有上游访问仍有独立时限。
		budget := 3700 * time.Millisecond
		if name == "animeko" || name == "bahamut" {
			budget = 2200 * time.Millisecond
		}
		work, cancel := context.WithTimeout(context.WithoutCancel(ctx), budget)
		defer cancel()
		// 标记弹幕源 ID：传输层按源选择直连或代理，取消/超时不随调用方结束。
		work = withDanmakuSource(work, name)
		start := time.Now()
		rows, err := search(work, kw)
		if err == nil && work.Err() != nil {
			err = work.Err()
		}
		s.logStage(work, name, "搜索", start, len(rows), err)
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.health == nil {
			m.health = make(map[string]sourceHealth)
		}
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				h := m.health[name]
				h.failures++
				if h.failures >= 3 {
					h.until = time.Now().Add(time.Minute)
					h.failures = 0
				}
				m.health[name] = h
			}
			return nil, err
		}
		delete(m.health, name)
		if m.searches == nil || len(m.searches) >= 128 {
			m.searches = make(map[string]searchEntry)
		}
		ttl := 3 * time.Minute
		if len(rows) == 0 {
			ttl = 20 * time.Second
		}
		m.searches[key] = searchEntry{rows, time.Now().Add(ttl)}
		return rows, nil
	})
	select {
	case <-ctx.Done():
		return nil
	case result := <-ch:
		if result.Err != nil {
			return nil
		}
		return result.Val.([]AnimeCandidate)
	}
}

func seriesIdentity(pq ParsedQuery, req MatchRequest) string {
	return fmt.Sprintf("%d/%q/%q/%q/%q/%d/%d/%d", req.Viewer, req.LibraryIdentity, req.MediaKey,
		pq.NormCore, pq.MediaType, pq.Year, pq.Season, pq.part)
}

func (m *matchScheduler) recall(key string) (AnimeCandidate, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.history[key]
	if ok && time.Now().Before(entry.until) {
		return entry.candidate, true
	}
	delete(m.history, key)
	return AnimeCandidate{}, false
}

func (m *matchScheduler) remember(key string, c AnimeCandidate) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.history == nil || len(m.history) >= 256 {
		m.history = make(map[string]rememberedSource)
	}
	c.Episodes = nil
	m.history[key] = rememberedSource{c, time.Now().Add(24 * time.Hour)}
}

type warmEpisode struct {
	items []Comment
	until time.Time
}

func warmKey(series string, c AnimeCandidate, ep EpisodeCandidate) string {
	return fmt.Sprintf("%s/%q/%q/%q", series, c.Provider, c.ExternalID, ep.EpisodeID)
}

func (m *matchScheduler) takeWarm(key string) []Comment {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry := m.warm[key]
	delete(m.warm, key)
	if time.Now().Before(entry.until) {
		return entry.items
	}
	return nil
}

// 只预取同季已明确编号的下一集。每个进程最多一个后台请求，原始结果仍需按实际播放时长复验。
func (s *Service) scheduleNext(series string, c AnimeCandidate, next EpisodeCandidate) {
	m := &s.scheduler
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pending == nil {
		m.pending = make(map[string]*time.Timer)
	}
	if old := m.pending[series]; old != nil {
		old.Stop()
		delete(m.pending, series)
	}
	if next.EpisodeID == "" || len(m.pending) >= 8 {
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(25*time.Second, func() {
		m.mu.Lock()
		if m.pending[series] != timer {
			m.mu.Unlock()
			return
		}
		delete(m.pending, series)
		history := m.history[series]
		if m.active || !time.Now().Before(history.until) ||
			history.candidate.Provider != c.Provider || history.candidate.ExternalID != c.ExternalID {
			m.mu.Unlock()
			return
		}
		m.active = true
		m.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		prov := s.provider(c.Provider)
		if prov == nil {
			m.mu.Lock()
			m.active = false
			m.mu.Unlock()
			return
		}
		raw, err := s.fetchComments(ctx, prov, next)
		m.mu.Lock()
		defer m.mu.Unlock()
		m.active = false
		if err == nil && len(raw) > 0 && len(raw) <= maxEpisodeBudget {
			if m.warm == nil || len(m.warm) >= 2 {
				m.warm = make(map[string]warmEpisode)
			}
			m.warm[warmKey(series, c, next)] = warmEpisode{raw, time.Now().Add(90 * time.Minute)}
		}
	})
	m.pending[series] = timer
}
