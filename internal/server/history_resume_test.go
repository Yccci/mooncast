package server

import (
	"testing"

	"mooncast/internal/database"
	"mooncast/internal/quark"
)

func TestExtractShareURLFromMediaKey(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "normal https share key",
			in:   "  share:https://pan.quark.cn/s/abcd1234  ",
			want: "https://pan.quark.cn/s/abcd1234",
		},
		{
			name: "case insensitive share prefix and http",
			in:   "SHARE:HTTP://pan.quark.cn/s/xyz",
			want: "HTTP://pan.quark.cn/s/xyz",
		},
		{
			name: "non share media key",
			in:   "lib:8",
			want: "",
		},
		{
			name: "share without url",
			in:   "share:not-a-url",
			want: "",
		},
		{
			name: "empty",
			in:   "",
			want: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := extractShareURLFromMediaKey(tt.in); got != tt.want {
				t.Fatalf("extractShareURLFromMediaKey(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestMatchShareFileByEpisodeName(t *testing.T) {
	files := []quark.ShareFileItem{
		{FID: "fid-148", FileName: "148.mkv", IsVideo: true},
		{FID: "fid-e05", FileName: "Show.S01E05.2160p.mkv", IsVideo: true},
		{FID: "fid-e12", FileName: "S01E12.2160p.mkv", IsVideo: true},
		{FID: "fid-exact", FileName: "第 12 集.mp4", IsVideo: true},
		{FID: "fid-sub", RelPath: "Season1/E05 Special.mp4", IsVideo: true},
		{FID: "fid-doc", FileName: "readme.txt", IsVideo: false},
	}

	t.Run("exact filename match", func(t *testing.T) {
		if got := matchShareFileByEpisodeName(files, "第 12 集.mp4"); got != "fid-exact" {
			t.Fatalf("got %q, want fid-exact", got)
		}
	})

	t.Run("strip extension exact match", func(t *testing.T) {
		if got := matchShareFileByEpisodeName(files, "第 12 集"); got != "fid-exact" {
			t.Fatalf("got %q, want fid-exact", got)
		}
	})

	t.Run("episode number from 148 4K.mp4 vs 148.mkv", func(t *testing.T) {
		if got := matchShareFileByEpisodeName(files, "148 4K.mp4"); got != "fid-148" {
			t.Fatalf("got %q, want fid-148", got)
		}
	})

	t.Run("episode number from 148 vs 148.mkv", func(t *testing.T) {
		if got := matchShareFileByEpisodeName(files, "148"); got != "fid-148" {
			t.Fatalf("got %q, want fid-148", got)
		}
	})

	t.Run("chinese episode vs s01e12 with 2160p", func(t *testing.T) {
		epFiles := []quark.ShareFileItem{
			{FID: "fid-e11", FileName: "S01E11.2160p.mkv", IsVideo: true},
			{FID: "fid-e12", FileName: "S01E12.2160p.mkv", IsVideo: true},
		}
		if got := matchShareFileByEpisodeName(epFiles, "第 12 集"); got != "fid-e12" {
			t.Fatalf("got %q, want fid-e12", got)
		}
	})

	t.Run("e05 token match", func(t *testing.T) {
		if got := matchShareFileByEpisodeName(files, "E05"); got != "fid-e05" {
			t.Fatalf("got %q, want fid-e05", got)
		}
	})

	t.Run("relpath basename exact match without panic when FileName empty", func(t *testing.T) {
		if got := matchShareFileByEpisodeName(files, "E05 Special.mp4"); got != "fid-sub" {
			t.Fatalf("got %q, want fid-sub", got)
		}
	})

	t.Run("no false match on resolution or year only name", func(t *testing.T) {
		onlyRes := []quark.ShareFileItem{
			{FID: "fid-a", FileName: "Movie.2160p.mkv", IsVideo: true},
			{FID: "fid-b", FileName: "Show.4K.2019.mkv", IsVideo: true},
		}
		if got := matchShareFileByEpisodeName(onlyRes, "2160p"); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
		if got := matchShareFileByEpisodeName(onlyRes, "4K"); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
		if got := matchShareFileByEpisodeName(onlyRes, "2019"); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
	})

	t.Run("fallback to all entries when no video flag", func(t *testing.T) {
		mixed := []quark.ShareFileItem{
			{FID: "fid-x", FileName: "E03.mp4", IsVideo: false},
		}
		if got := matchShareFileByEpisodeName(mixed, "E03"); got != "fid-x" {
			t.Fatalf("got %q, want fid-x", got)
		}
	})

	t.Run("prefer video entries when any video exists", func(t *testing.T) {
		mixed := []quark.ShareFileItem{
			{FID: "fid-wrong", FileName: "E07.mp4", IsVideo: false},
			{FID: "fid-right", FileName: "Show.S01E07.mkv", IsVideo: true},
		}
		if got := matchShareFileByEpisodeName(mixed, "E07"); got != "fid-right" {
			t.Fatalf("got %q, want fid-right", got)
		}
	})

	t.Run("not found", func(t *testing.T) {
		if got := matchShareFileByEpisodeName(files, "第 99 集"); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
	})
}

func TestExtractEpisodeNumber(t *testing.T) {
	tests := []struct {
		in   string
		want int
	}{
		{"148 4K.mp4", 148},
		{"第 12 集", 12},
		{"第5话", 5},
		{"S01E03.mkv", 3},
		{"EP05", 5},
		{"E05", 5},
		{"S01E12.2160p.mkv", 12},
		{"Movie.2160p.mkv", 0},
		{"Show.4K.2019.mkv", 0},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			if got := extractEpisodeNumber(tt.in); got != tt.want {
				t.Fatalf("extractEpisodeNumber(%q) = %d, want %d", tt.in, got, tt.want)
			}
		})
	}
}

func TestMergeHistoryShare(t *testing.T) {
	item := database.WatchHistoryItem{UserID: 1, QuarkFID: "saved"}
	session := &database.PreviewSession{UserID: 2, ShareURL: "https://pan.quark.cn/s/a", SharePwd: "pwd", ShareFIDMap: map[string]database.SavedPreviewFile{"source": {FID:"saved"}}}
	mergeHistoryShare(&item, session)
	if item.ShareURL != "" { t.Fatal("cross-user source leak") }
	session.UserID = 1
	mergeHistoryShare(&item, session)
	if item.ShareURL != session.ShareURL || item.SharePwd != "pwd" || item.ShareFID != "source" { t.Fatalf("source not recovered: %+v", item) }
	item.ShareURL = "https://pan.quark.cn/s/b"
	item.ShareFID = ""
	mergeHistoryShare(&item, session)
	if item.ShareFID != "" { t.Fatal("wrong source mapping") }
}

func TestHistoryDirectorySiblingSelection(t *testing.T) {
	files := []quark.ShareFileItem{
		{FID:"a",FileName:"E01.mkv",RelPath:"S1/E01.mkv",IsVideo:true,ShareFidToken:"secret"},
		{FID:"b",FileName:"E02.mkv",RelPath:"S1/E02.mkv",IsVideo:true},
		{FID:"c",FileName:"E01.mkv",RelPath:"S2/E01.mkv",IsVideo:true},
		{FID:"s",FileName:"E01.srt",RelPath:"S1/E01.srt",IsSubtitle:true},
	}
	if uniqueHistoryShareFID(files,"E01.mkv")!="" {t.Fatal("ambiguous file name accepted")}
	if uniqueHistoryShareFID(files,"E02.mkv")!="b" {t.Fatal("unique file name not found")}
	if !historyDirectoryContainsVideo(files,"a") || historyDirectoryContainsVideo(files,"s") {t.Fatal("video identity incorrect")}
	got:=historySiblingFiles(files,"a")
	if len(got)!=3 || got[0].FID!="a" || got[0].ShareFidToken!="" {t.Fatalf("wrong directory or token disclosure: %+v",got)}
	if len(historySiblingFiles(files,"unknown"))!=0 {t.Fatal("guessed an unrelated directory")}
}
