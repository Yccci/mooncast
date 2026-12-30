package scraper

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"mooncast/internal/httpx"
)

const maxDiscoveryCast = 6

type CastMember struct {
	Name       string `json:"name"`
	AvatarPath string `json:"avatar_path,omitempty"`
	avatarRef  string
}

type doubanPersonImage struct {
	Large  string `json:"large"`
	Normal string `json:"normal"`
	Small  string `json:"small"`
	Medium string `json:"medium"`
}

type doubanCastPerson struct {
	Name string `json:"name"`
	Pic doubanPersonImage `json:"pic"`
	Avatars doubanPersonImage `json:"avatars"`
	Avatar json.RawMessage `json:"avatar"`
}

func (p doubanCastPerson) imageURL() string {
	var avatar string
	var variants doubanPersonImage
	_ = json.Unmarshal(p.Avatar, &avatar)
	_ = json.Unmarshal(p.Avatar, &variants)
	for _, raw := range []string{p.Pic.Normal, p.Pic.Large, p.Pic.Medium, p.Pic.Small, p.Avatars.Normal, p.Avatars.Medium, p.Avatars.Large, p.Avatars.Small, avatar, variants.Normal, variants.Medium, variants.Large, variants.Small} {
		if doubanActorProxy(raw) != "" {
			return raw
		}
	}
	return ""
}

func doubanActorProxy(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Port() != "" || !httpx.IsDoubanPosterHost(u.Hostname()) {
		return ""
	}
	return "/api/v1/douban/poster?u=" + url.QueryEscape(u.String())
}

var tmdbActorPath = regexp.MustCompile("^/[A-Za-z0-9_-]+\\.(?:jpg|jpeg|png)$")

// Keep the selected cast order and fill only exact, unique name matches.
func discoveryCastMembers(m ScrapedMetadata) []CastMember {
	result := make([]CastMember, 0, maxDiscoveryCast)
	seen := make(map[string]bool)
	for _, name := range strings.Split(m.Cast, "/") {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] { continue }
		seen[name] = true
		person := CastMember{Name: name}
		var matches int
		for _, p := range m.CastMembers {
			if strings.TrimSpace(p.Name) == name {
				matches++
				person = p
				person.Name = name
			}
		}
		if matches != 1 { person = CastMember{Name: name} }
		result = append(result, person)
		if len(result) >= maxDiscoveryCast { break }
	}
	return result
}

func mergeDiscoveryCast(out *DiscoveryMetadata, m ScrapedMetadata) {
	if len(out.CastMembers) == 0 {
		out.CastMembers = discoveryCastMembers(out.ScrapedMetadata)
	}
	for i := range out.CastMembers {
		person := &out.CastMembers[i]
		if person.AvatarPath != "" { continue }
		var match CastMember
		count := 0
		for _, candidate := range m.CastMembers {
			if strings.TrimSpace(candidate.Name) == person.Name {
				match = candidate
				count++
			}
		}
		if count == 1 && match.AvatarPath != "" {
			person.AvatarPath = match.AvatarPath
		}
	}
}

// No extra metadata requests; cache TMDB thumbnails concurrently, bounded by the
// provider's deadline. Douban uses the existing allowlisted lazy image proxy.
func (s *Service) prepareDiscoveryCast(ctx context.Context, m *ScrapedMetadata) {
	m.CastMembers = discoveryCastMembers(*m)
	if m.Source == "douban" {
		for i := range m.CastMembers {
			m.CastMembers[i].AvatarPath = doubanActorProxy(m.CastMembers[i].avatarRef)
		}
		return
	}
	if m.Source != "tmdb" { return }
	work, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i := range m.CastMembers {
		person := &m.CastMembers[i]
		if !tmdbActorPath.MatchString(person.avatarRef) { continue }
		wg.Add(1)
		go func(p *CastMember) {
			defer wg.Done()
			hit := Candidate{SourceID: m.SourceID, TMDBSearchHit: TMDBSearchHit{Source: "tmdb", MediaType: m.MediaType}}
			p.AvatarPath = s.localImage(work, hit, "w185", p.avatarRef)
			if p.AvatarPath == "" {
				p.AvatarPath = "https://image.tmdb.org/t/p/w185" + p.avatarRef
			}
		}(person)
	}
	wg.Wait()
}
