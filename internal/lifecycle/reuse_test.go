package lifecycle

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"mooncast/internal/database"
	"mooncast/internal/quark"
)

func TestExactPreviewHit(t *testing.T) {
	sess := database.PreviewSession{ShareFIDMap: map[string]database.SavedPreviewFile{
		"share-1": {FID:"saved-1", FileName:"episode.mkv", Size:100, IsVideo:true},
	}}
	item := quark.ShareFileItem{FID:"share-1", FileName:"episode.mkv", Size:100, IsVideo:true}
	if _, ok := exactPreviewHit(sess,item); !ok { t.Fatal("exact mapping not reused") }
	item.FID="share-2"
	if _, ok := exactPreviewHit(sess,item); ok { t.Fatal("same name must not match different FID") }
	item.FID="share-1"; item.Size=101
	if _, ok := exactPreviewHit(sess,item); ok { t.Fatal("changed size must not be reused") }
}

func TestReuseCandidatePriorityAndZeroCache(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(filepath.Join(t.TempDir(),"reuse.db"))
	if err != nil { t.Fatal(err) }
	defer db.Close()
	svc := NewService(db,nil,nil,nil,nil)
	now := time.Now().Unix()
	for _, row := range []database.PreviewSession{
		{ID:"cached", UserID:1, SharePwdID:"share", Status:"cached", LastHeartbeat:now, CreatedAt:now},
		{ID:"active", UserID:1, SharePwdID:"share", Status:"active", LastHeartbeat:now, CreatedAt:now},
		{ID:"promoted", UserID:1, SharePwdID:"share", Status:"promoted", LastHeartbeat:now, CreatedAt:now},
		{ID:"other", UserID:2, SharePwdID:"share", Status:"promoted", LastHeartbeat:now, CreatedAt:now},
	} {
		if err := db.CreatePreviewSession(ctx,&row); err != nil { t.Fatal(err) }
	}
	req := PrepareRequest{UserID:1}
	got,err := svc.reusableCandidates(ctx,req,"share")
	if err != nil || len(got)!=3 || got[0].ID!="promoted" || got[1].ID!="active" || got[2].ID!="cached" { t.Fatalf("unexpected order: %+v %v",got,err) }
	if err := db.SetSetting(ctx,"preview_cache_hours","0"); err != nil { t.Fatal(err) }
	got,err=svc.reusableCandidates(ctx,req,"share")
	if err != nil || len(got)!=2 || got[1].ID!="active" { t.Fatalf("zero policy: %+v %v",got,err) }
}

func TestShareTransferLock(t *testing.T) {
	svc := &Service{}
	unlock := svc.lockShareTransfer("https://pan.quark.cn/s/test","test")
	acquired := make(chan struct{})
	go func(){ release:=svc.lockShareTransfer("https://pan.quark.cn/s/test","test"); close(acquired); release() }()
	select { case <-acquired: unlock(); t.Fatal("same share entered concurrently"); case <-time.After(20*time.Millisecond): }
	unlock()
	select { case <-acquired: case <-time.After(time.Second): t.Fatal("lock not released") }
}
