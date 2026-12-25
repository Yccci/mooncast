package database

import (
	"context"
	"path/filepath"
	"testing"
)

func TestLibraryProviderStorageStats(t *testing.T) {
	ctx := context.Background()
	d, err := Open(filepath.Join(t.TempDir(), "storage.db"))
	if err != nil { t.Fatal(err) }
	defer d.Close()
	for _, row := range []struct { dir, fid string; size int64 }{
		{"12345678","1234567890",100},
		{"12345678","1234567890",100},
		{"quark-dir","quark-file",200},
	} {
		id, err := d.InsertMediaItem(ctx, &MediaItem{UserID:1, MediaType:"movie", Title:row.fid, QuarkDirFID:row.dir})
		if err != nil { t.Fatal(err) }
		_, err = d.InsertMediaEpisode(ctx, &MediaEpisode{MediaItemID:id, QuarkFID:row.fid, FileSize:row.size})
		if err != nil { t.Fatal(err) }
	}
	p, err := d.GetLibraryPoolStats(ctx,"115")
	if err != nil || p.TotalBytes != 100 || p.UniqueFiles != 1 || p.ItemCount != 2 { t.Fatalf("115 stats: %+v %v",p,err) }
	q, err := d.GetLibraryPoolStats(ctx,"quark")
	if err != nil || q.TotalBytes != 200 || q.ItemCount != 1 { t.Fatalf("quark stats: %+v %v",q,err) }
	items, err := d.ListAllMediaStorageDetails(ctx,"115")
	if err != nil || len(items) != 2 { t.Fatalf("115 details: %+v %v",items,err) }
}
