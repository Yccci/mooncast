package server

import (
	"testing"

	"mooncast/internal/database"
)

func TestHistoryDisplayTitlePreservesLibraryAndCleansShare(t *testing.T) {
	library := database.WatchHistoryItem{MediaKey: "lib:42", Title: "电影 4K 珍藏版"}
	if got := historyDisplayTitle(library); got != library.Title {
		t.Fatalf("library title changed: %q", got)
	}
	share := database.WatchHistoryItem{MediaKey: "preview:test", Title: "三体 4K 全30集", EpisodeName: "三体.S01E01.mkv"}
	if got := historyDisplayTitle(share); got != "三体" {
		t.Fatalf("share display title = %q, want 三体", got)
	}
	if share.Title != "三体 4K 全30集" {
		t.Fatal("original history title modified")
	}
}
