package database

import (
	"context"
	"path/filepath"
	"testing"
)

func TestHistorySourceIdentityOnUpdate(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "history.db"))
	if err != nil { t.Fatal(err) }
	defer db.Close()
	h := &WatchHistoryItem{UserID: 1, MediaKey: "preview:x", Title: "test", QuarkFID: "saved1", ShareURL: "https://pan.quark.cn/s/a", SharePwd: "a", ShareFID: "original1"}
	if err := db.UpsertWatchHistory(ctx,h); err != nil { t.Fatal(err) }
	h.QuarkFID = "saved2"
	h.ShareFID = ""
	h.ShareURL = ""
	h.SharePwd = ""
	if err := db.UpsertWatchHistory(ctx,h); err != nil { t.Fatal(err) }
	got, err := db.GetWatchHistory(ctx,1,h.MediaKey)
	if err != nil || got == nil || got.ShareURL != "https://pan.quark.cn/s/a" || got.ShareFID != "" { t.Fatalf("source not preserved or stale FID retained: %+v %v",got,err) }
	h.ShareURL = "https://pan.quark.cn/s/b"
	if err := db.UpsertWatchHistory(ctx,h); err != nil { t.Fatal(err) }
	got, err = db.GetWatchHistory(ctx,1,h.MediaKey)
	if err != nil || got == nil || got.SharePwd != "" || got.ShareFID != "" { t.Fatalf("source switch kept old credentials: %+v %v",got,err) }
}
