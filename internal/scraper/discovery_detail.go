package scraper

import (
	"context"
	"strings"
	"time"
)

type discoveryDetailEntry struct {
	detail  ScrapedMetadata
	expires time.Time
}

// DiscoveryMetadata carries provenance per field, not just the first source.
type DiscoveryMetadata struct {
	ScrapedMetadata
	FieldSources   map[string]string `json:"field_sources"`
	HasMoreSources bool `json:"has_more_sources"`
}

func discoveryMatches(title, year, mediaType string, hit TMDBSearchHit) bool {
	title = strings.TrimSpace(title)
	return title != "" && yearPattern.MatchString(year) &&
		hit.MediaType == mediaType && hit.Year == year &&
		(strings.EqualFold(strings.TrimSpace(hit.Title), title) ||
			strings.EqualFold(strings.TrimSpace(hit.OriginalTitle), title))
}

// Never guess from the first search hit, or strip a season suffix.
func discoveryCandidate(hits []Candidate, title, year, mediaType string) *Candidate {
	var match *Candidate
	for i := range hits {
		if !discoveryMatches(title, year, mediaType, hits[i].TMDBSearchHit) {
			continue
		}
		if match != nil && match.SourceID != hits[i].SourceID {
			return nil
		}
		match = &hits[i]
	}
	return match
}

func mergeDiscovery(out *DiscoveryMetadata, m ScrapedMetadata) {
	if m.Source == "" || m.Title == "" {
		return
	}
	if out.FieldSources == nil {
		out.FieldSources = make(map[string]string)
	}
	if out.Source == "" {
		out.Source, out.SourceID, out.MediaType = m.Source, m.SourceID, m.MediaType
	}
	fill := func(key string, dst *string, src string) {
		if strings.TrimSpace(*dst) == "" && strings.TrimSpace(src) != "" {
			*dst = src
			out.FieldSources[key] = m.Source
		}
	}
	fill("title", &out.Title, m.Title)
	fill("original_title", &out.OriginalTitle, m.OriginalTitle)
	fill("year", &out.Year, m.Year)
	fill("overview", &out.Overview, m.Overview)
	fill("poster_path", &out.PosterPath, m.PosterPath)
	fill("backdrop_path", &out.BackdropPath, m.BackdropPath)
	fill("genres", &out.Genres, m.Genres)
	fill("director", &out.Director, m.Director)
	fill("cast", &out.Cast, m.Cast)
	mergeDiscoveryCast(out, m)
	if out.Rating <= 0 && m.Rating > 0 && m.Rating <= 10 {
		out.Rating = m.Rating
		out.FieldSources["rating"] = m.Source
	}
	if out.SeasonCount <= 0 && m.SeasonCount > 0 {
		out.SeasonCount = m.SeasonCount
		out.FieldSources["season_count"] = m.Source
	}
	if out.TMDBID == 0 {
		out.TMDBID = m.TMDBID
	}
	if out.DoubanID == "" {
		out.DoubanID = m.DoubanID
	}
}

func discoveryNeedsMore(m *DiscoveryMetadata) bool {
	for _, person := range m.CastMembers {
		if person.AvatarPath == "" { return true }
	}
	return m.Overview == "" || m.PosterPath == "" || m.BackdropPath == "" ||
		m.Year == "" || m.Genres == "" || m.Rating <= 0 || m.Cast == "" ||
		m.Director == "" || (m.MediaType == "tv" && m.SeasonCount <= 0)
}

// The primary response stops at the first successful configured provider.
// The full response reuses cached provider results and fills only missing fields.
func orderedDiscovery(ctx context.Context, order []string, primary bool, load func(context.Context, string) *ScrapedMetadata) (*DiscoveryMetadata, error) {
	out := &DiscoveryMetadata{}
	for i, source := range order {
		if ctx.Err() != nil {
			break
		}
		m := load(ctx, source)
		if m == nil {
			continue
		}
		mergeDiscovery(out, *m)
		if out.Title == "" {
			continue
		}
		if !discoveryNeedsMore(out) {
			break
		}
		if primary {
			out.HasMoreSources = i+1 < len(order)
			break
		}
	}
	if out.Title == "" {
		return nil, ErrUnavailable
	}
	return out, nil
}

func (s *Service) discoverySource(ctx context.Context, key, source, id, mediaType, title, year string) *ScrapedMetadata {
	now := time.Now()
	s.discoveryMu.Lock()
	if entry, ok := s.discoveryCache[key]; ok && now.Before(entry.expires) {
		s.discoveryMu.Unlock()
		if entry.detail.Title == "" {
			return nil
		}
		detail := entry.detail
		return &detail
	}
	s.discoveryMu.Unlock()

	work, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	var m *ScrapedMetadata
	switch source {
	case "douban":
		detail := s.doubanDetail(work, id, mediaType, "", "", "", false)
		if detail != nil && detail.DoubanID == id && detail.Title != "" {
			m = detail
		}
	case "tmdb", "fnos":
		if title != "" && yearPattern.MatchString(year) {
			q := Query{Text: title, Type: mediaType, Year: year, KeywordType: "title", Source: source}
			hits, err := s.searchOne(work, source, q)
			if err == nil {
				if hit := discoveryCandidate(hits, title, year, mediaType); hit != nil {
					detail, err := s.resolveWithPosterFallback(work, *hit, false)
					if err == nil && detail != nil && (detail.DoubanID == "" || detail.DoubanID == id) &&
						discoveryMatches(title, year, mediaType, TMDBSearchHit{Title: detail.Title, OriginalTitle: detail.OriginalTitle, Year: detail.Year, MediaType: detail.MediaType}) {
						m = detail
					}
				}
			}
		}
	}
	if m != nil {
		s.prepareDiscoveryCast(work, m)
	}
	if ctx.Err() != nil {
		return m
	}
	entry := discoveryDetailEntry{expires: time.Now().Add(30*time.Second)}
	if m != nil {
		entry.detail = *m
		entry.expires = time.Now().Add(time.Hour)
	}
	s.discoveryMu.Lock()
	defer s.discoveryMu.Unlock()
	if s.discoveryCache == nil {
		s.discoveryCache = make(map[string]discoveryDetailEntry)
	}
	if len(s.discoveryCache) >= 256 {
		for k, v := range s.discoveryCache {
			if !now.Before(v.expires) {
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
	s.discoveryCache[key] = entry
	return m
}

// DiscoveryDetail follows the configured scraper order and never writes to the library.
func (s *Service) DiscoveryDetail(ctx context.Context, id, mediaType, title, year string, primary bool) (*DiscoveryMetadata, error) {
	title, year = strings.TrimSpace(title), strings.TrimSpace(year)
	if !numericID.MatchString(id) || (mediaType != "movie" && mediaType != "tv") ||
		len(title) > 512 || (year != "" && !yearPattern.MatchString(year)) {
		return nil, ErrInput
	}
	settings, _, digest := s.scraperSettings(ctx)
	order := SourceOrder(settings["scraper_source_order"])
	enabled := make([]string, 0, len(order))
	for _, source := range order {
		if source == "tmdb" && strings.TrimSpace(settings["tmdb_api_key"]) == "" {
			continue
		}
		if source == "fnos" && s.fn == nil {
			continue
		}
		enabled = append(enabled, source)
	}
	work, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	return orderedDiscovery(work, enabled, primary, func(sub context.Context, source string) *ScrapedMetadata {
		key := strings.Join([]string{digest, id, mediaType, title, year, source}, "\x00")
		m := s.discoverySource(sub, key, source, id, mediaType, title, year)
		// Older clients may not send the list hints. Learn them only from
		// the exact Douban ID, for subsequent sources in the configured order.
		if m != nil && source == "douban" {
			if title == "" {
				title = m.Title
			}
			if year == "" && yearPattern.MatchString(m.Year) {
				year = m.Year
			}
		}
		return m
	})
}
