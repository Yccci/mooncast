package scraper

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestDiscoveryDetailValidationAndCache(t *testing.T) {
	s := &Service{}
	_, _, digest := s.scraperSettings(context.Background())
	key := digest + "\x00123\x00tv\x00测试\x002026\x00douban"
	s.discoveryCache = map[string]discoveryDetailEntry{
		key: {detail: ScrapedMetadata{Title: "测试", DoubanID: "123", MediaType: "tv", Source: "douban"}, expires: time.Now().Add(time.Hour)},
	}
	for _, input := range [][2]string{{"../123", "tv"}, {"123", "other"}, {"", "movie"}} {
		if _, err := s.DiscoveryDetail(context.Background(), input[0], input[1], "", "", false); !errors.Is(err, ErrInput) {
			t.Fatalf("invalid input accepted: %v", input)
		}
	}
	detail, err := s.DiscoveryDetail(context.Background(), "123", "tv", "测试", "2026", true)
	if err != nil || detail.Title != "测试" || detail.FieldSources["title"] != "douban" {
		t.Fatalf("cache miss: %+v %v", detail, err)
	}
	detail.Title = "changed"
	detail.FieldSources["title"] = "changed"
	again, err := s.DiscoveryDetail(context.Background(), "123", "tv", "测试", "2026", true)
	if err != nil || again.Title != "测试" || again.FieldSources["title"] != "douban" {
		t.Fatal("caller changed cached detail")
	}
}

func TestOrderedDiscovery(t *testing.T) {
	var calls []string
	load := func(_ context.Context, source string) *ScrapedMetadata {
		calls = append(calls, source)
		switch source {
		case "fnos":
			return nil
		case "tmdb":
			return &ScrapedMetadata{Source: source, Title: "Test", MediaType: "tv", Rating: 7.2, BackdropPath: "tmdb.jpg", SeasonCount: 1}
		case "douban":
			return &ScrapedMetadata{Source: source, Title: "测试", MediaType: "tv", Rating: 8.6, Overview: "简介", Cast: "演员"}
		}
		return nil
	}
	order := []string{"fnos", "tmdb", "douban"}
	primary, err := orderedDiscovery(context.Background(), order, true, load)
	if err != nil || primary.Source != "tmdb" || !primary.HasMoreSources || !reflect.DeepEqual(calls, []string{"fnos", "tmdb"}) {
		t.Fatalf("bad primary: %+v calls=%v err=%v", primary, calls, err)
	}
	calls = nil
	full, err := orderedDiscovery(context.Background(), order, false, load)
	if err != nil || !reflect.DeepEqual(calls, order) || full.Rating != 7.2 || full.FieldSources["rating"] != "tmdb" ||
		full.Overview != "简介" || full.FieldSources["overview"] != "douban" || full.FieldSources["backdrop_path"] != "tmdb" {
		t.Fatalf("bad merge: %+v calls=%v err=%v", full, calls, err)
	}
	reverse, err := orderedDiscovery(context.Background(), []string{"douban", "tmdb"}, false, load)
	if err != nil || reverse.Rating != 8.6 || reverse.FieldSources["rating"] != "douban" || reverse.FieldSources["backdrop_path"] != "tmdb" {
		t.Fatalf("bad reversed merge: %+v err=%v", reverse, err)
	}
	only, err := orderedDiscovery(context.Background(), []string{"douban"}, false, load)
	if err != nil || only.BackdropPath != "" || only.FieldSources["rating"] != "douban" {
		t.Fatalf("disabled provider used: %+v err=%v", only, err)
	}
}

func TestDiscoveryCandidateStrictIdentity(t *testing.T) {
	hit := Candidate{SourceID: "1", TMDBSearchHit: TMDBSearchHit{Title: "测试 第四季", Year: "2026", MediaType: "tv"}}
	wrong := Candidate{SourceID: "2", TMDBSearchHit: TMDBSearchHit{Title: "测试", Year: "2026", MediaType: "tv"}}
	if got := discoveryCandidate([]Candidate{wrong, hit}, "测试 第四季", "2026", "tv"); got == nil || got.SourceID != "1" {
		t.Fatal("exact season title not selected")
	}
	if discoveryCandidate([]Candidate{hit}, "测试 第四季", "", "tv") != nil ||
		discoveryCandidate([]Candidate{hit}, "测试 第四季", "2025", "tv") != nil ||
		discoveryCandidate([]Candidate{hit}, "测试 第四季", "2026", "movie") != nil {
		t.Fatal("accepted unknown year or mismatched identity")
	}
	duplicate := hit
	duplicate.SourceID = "3"
	if discoveryCandidate([]Candidate{hit, duplicate}, "测试 第四季", "2026", "tv") != nil {
		t.Fatal("ambiguous result accepted")
	}
}

func TestDiscoveryCastMerge(t *testing.T) {
	out := &DiscoveryMetadata{}
	mergeDiscovery(out, ScrapedMetadata{Source:"fnos",Title:"片名",Cast:"甲 / 乙"})
	mergeDiscovery(out, ScrapedMetadata{Source:"tmdb",Title:"片名",Cast:"乙 / 丙",CastMembers:[]CastMember{{Name:"乙",AvatarPath:"/b.jpg"},{Name:"丙",AvatarPath:"/c.jpg"}}})
	if len(out.CastMembers) != 2 || out.CastMembers[0].Name != "甲" || out.CastMembers[0].AvatarPath != "" || out.CastMembers[1].AvatarPath != "/b.jpg" {
		t.Fatalf("incorrect actor match or order: %+v",out.CastMembers)
	}
	mergeDiscovery(out,ScrapedMetadata{Source:"douban",Title:"片名",Cast:"乙",CastMembers:[]CastMember{{Name:"乙",AvatarPath:"/other.jpg"}}})
	if out.CastMembers[1].AvatarPath != "/b.jpg" { t.Fatal("overwrote higher-priority image") }
	if doubanActorProxy("https://example.com/a.jpg") != "" { t.Fatal("accepted non-Douban host") }
}
