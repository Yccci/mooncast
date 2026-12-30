package scraper

import (
	"context"
	"time"
)

type discoveryDetailEntry struct {
	detail ScrapedMetadata
	expires time.Time
}

// DiscoveryDetail is read-only and does not create a library item.
func (s *Service) DiscoveryDetail(ctx context.Context, id, mediaType string) (*ScrapedMetadata, error) {
	if !numericID.MatchString(id) || len(id) > 20 || (mediaType != "movie" && mediaType != "tv") {
		return nil, ErrInput
	}
	key := mediaType + ":" + id
	now := time.Now()
	s.discoveryMu.Lock()
	if entry, ok := s.discoveryCache[key]; ok && now.Before(entry.expires) {
		s.discoveryMu.Unlock()
		detail := entry.detail
		return &detail, nil
	}
	s.discoveryMu.Unlock()

	work, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	detail := s.doubanDetail(work, id, mediaType, "", "", "", false)
	if detail == nil || detail.Title == "" || detail.DoubanID != id {
		return nil, ErrUnavailable
	}
	s.discoveryMu.Lock()
	defer s.discoveryMu.Unlock()
	if s.discoveryCache == nil {
		s.discoveryCache = make(map[string]discoveryDetailEntry)
	}
	if len(s.discoveryCache) >= 256 {
		for k, entry := range s.discoveryCache {
			if !now.Before(entry.expires) {
				delete(s.discoveryCache, k)
			}
		}
		if len(s.discoveryCache) >= 256 {
			for k := range s.discoveryCache {
				delete(s.discoveryCache, k)
				break
			}
		}
	}
	s.discoveryCache[key] = discoveryDetailEntry{detail: *detail, expires: time.Now().Add(time.Hour)}
	return detail, nil
}
