package scraper

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestDiscoveryDetailValidationAndCache(t *testing.T) {
	s := &Service{discoveryCache: map[string]discoveryDetailEntry{
		"tv:123": {detail: ScrapedMetadata{Title: "测试", DoubanID: "123", MediaType: "tv"}, expires: time.Now().Add(time.Hour)},
	}}
	for _, input := range [][2]string{{"../123", "tv"}, {"123", "other"}, {"", "movie"}} {
		if _, err := s.DiscoveryDetail(context.Background(), input[0], input[1]); !errors.Is(err, ErrInput) {
			t.Fatalf("invalid input accepted: %v", input)
		}
	}
	detail, err := s.DiscoveryDetail(context.Background(), "123", "tv")
	if err != nil || detail.Title != "测试" {
		t.Fatalf("cache miss: %+v %v", detail, err)
	}
	detail.Title = "changed"
	again, err := s.DiscoveryDetail(context.Background(), "123", "tv")
	if err != nil || again.Title != "测试" {
		t.Fatal("caller changed cached detail")
	}
}
