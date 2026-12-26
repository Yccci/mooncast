package database

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func TestPruneWatchHistoryPerUserAndAge(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "history.db"))
	if err != nil { t.Fatal(err) }
	defer db.Close()
	now := time.Now().Unix()
	for _, uid := range []int64{1, 2} {
		for i := 0; i < 5; i++ {
			key := fmt.Sprintf("media:%d", i)
			if err := db.UpsertWatchHistory(ctx, &WatchHistoryItem{UserID:uid, MediaKey:key, Title:key}); err != nil { t.Fatal(err) }
			if err := db.SetWatchHistoryUpdatedAt(ctx, uid, key, now-int64(i)*86400); err != nil { t.Fatal(err) }
		}
	}
	n, err := db.PruneWatchHistory(ctx, 0, 0)
	if err != nil || n != 0 { t.Fatalf("disabled: %d %v",n,err) }
	page, err := db.ListWatchHistoryPage(ctx, 1, 2, 2)
	if err != nil || len(page)!=2 || page[0].MediaKey!="media:2" { t.Fatalf("page: %+v %v",page,err) }
	n, err = db.PruneWatchHistory(ctx, 3, now-86400)
	if err != nil || n != 6 { t.Fatalf("pruned: %d %v",n,err) }
	for _, uid := range []int64{1,2} {
		items, err := db.ListWatchHistory(ctx, uid, 50)
		if err != nil || len(items)!=2 || items[0].MediaKey!="media:0" { t.Fatalf("user %d: %+v %v",uid,items,err) }
	}
}

func TestPruneWatchHistoryCountOnly(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "count.db"))
	if err != nil { t.Fatal(err) }
	defer db.Close()
	for i:=0;i<4;i++ {
		key:=fmt.Sprintf("item:%d",i)
		if err:=db.UpsertWatchHistory(ctx,&WatchHistoryItem{UserID:1,MediaKey:key,Title:key});err!=nil{t.Fatal(err)}
		if err:=db.SetWatchHistoryUpdatedAt(ctx,1,key,100);err!=nil{t.Fatal(err)}
	}
	n,err:=db.PruneWatchHistory(ctx,2,0)
	if err!=nil||n!=2{t.Fatalf("count: %d %v",n,err)}
	items,err:=db.ListWatchHistory(ctx,1,50)
	if err!=nil||len(items)!=2||items[0].MediaKey!="item:3"{t.Fatalf("stable ordering: %+v %v",items,err)}
}
