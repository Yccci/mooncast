package lifecycle

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"mooncast/internal/database"
	"mooncast/internal/pan115"
	"mooncast/internal/quark"
)

func (s *Service) rememberShareDirectory(ctx context.Context, uid int64, url,pwd string, files []quark.ShareFileItem) {
	if uid <= 0 || len(files)==0 || len(files)>10000 { return }
	clean := make([]quark.ShareFileItem,0,len(files))
	complete := true
	for _, f := range files {
		if f.IsDir { complete=false; continue }
		if f.IsVideo && strings.TrimSpace(f.FID)=="" { complete=false }
		if !f.IsVideo && !f.IsSubtitle { continue }
		clean=append(clean,quark.ShareFileItem{FID:f.FID,FileName:f.FileName,RelPath:f.RelPath,Size:f.Size,IsVideo:f.IsVideo,IsSubtitle:f.IsSubtitle})
	}
	if len(clean)==0 { return }
	raw,err:=json.Marshal(clean)
	if err==nil { _=s.db.StoreShareDirectory(ctx,uid,strings.TrimSpace(url),strings.TrimSpace(pwd),raw,complete) }
}

// HistoryDirectory validates through the existing provider cache and refreshes the snapshot.
func (s *Service) HistoryDirectory(ctx context.Context, uid int64, url,pwd string) ([]quark.ShareFileItem,error) {
	var files []quark.ShareFileItem
	if pan115.IsShareURL(url) {
		if err:=s.require115();err!=nil{return nil,err}
		_,_,_,items,err:=s.pan115.InspectShareFiles(ctx,url,pwd)
		if err!=nil{return nil,fmt.Errorf("share_inspect_failed: %w",err)}
		files=toQuarkShareItems(items)
	} else {
		_,_,_,items,err:=s.quark.InspectShareFiles(ctx,url,pwd)
		if err!=nil{return nil,fmt.Errorf("share_inspect_failed: %w",err)}
		files=items
	}
	sort.SliceStable(files,func(i,j int)bool{return files[i].RelPath<files[j].RelPath})
	s.rememberShareDirectory(ctx,uid,url,pwd,files)
	return files,nil
}

// CompleteHistoryDirectory only skips share validation when every known source
// video has an exact transfer mapping and is present in an actual cloud directory.
// Direct 115 share-play sessions, incomplete directory walks and unknown snapshots
// cannot prove completeness.
func (s *Service) CompleteHistoryDirectory(ctx context.Context, uid int64,url,pwd string) ([]quark.ShareFileItem,map[string]database.SavedPreviewFile,bool) {
	raw,complete,err:=s.db.GetShareDirectory(ctx,uid,strings.TrimSpace(url),strings.TrimSpace(pwd))
	if err!=nil || !complete || len(raw)==0 {return nil,nil,false}
	var files []quark.ShareFileItem
	if json.Unmarshal(raw,&files)!=nil {return nil,nil,false}
	mapped:=s.verifiedHistoryTransfers(ctx,uid,url,pwd,files,true)
	if len(mapped)==0 {return nil,nil,false}
	count:=0
	for _,f:=range files {
		if !f.IsVideo {continue}
		count++
		saved,ok:=mapped[f.FID]
		if !ok || saved.FileName!=f.FileName || (f.Size>0 && saved.Size!=f.Size) {return nil,nil,false}
	}
	return files,mapped,count>0
}

// VerifiedHistoryTransfers lists actual cached cloud files for an explicit cached-only resume.
func (s *Service) VerifiedHistoryTransfers(ctx context.Context, uid int64,url,pwd string) map[string]database.SavedPreviewFile {
	return s.verifiedHistoryTransfers(ctx,uid,url,pwd,nil,false)
}

func (s *Service) verifiedHistoryTransfers(ctx context.Context,uid int64,url,pwd string,files []quark.ShareFileItem,requireAll bool) map[string]database.SavedPreviewFile {
	sessions,err:=s.db.ListCachedOrActivePreviews(ctx)
	if err!=nil{return nil}
	type candidate struct{ file database.SavedPreviewFile; dir string }
	candidates:=make(map[string][]candidate)
	for _,sess:=range sessions {
		if sess.UserID!=uid || sess.ShareURL!=url || sess.SharePwd!=pwd || sess.QuarkTmpDirFID=="" {continue}
		for sfid,saved:=range sess.ShareFIDMap {
			if saved.IsVideo && saved.FID!="" && saved.FID!=sfid {
				candidates[sfid]=append(candidates[sfid],candidate{saved,sess.QuarkTmpDirFID})
			}
		}
	}
	if requireAll {
		for _,f:=range files {
			if f.IsVideo && (f.FID=="" || len(candidates[f.FID])==0) {return nil}
		}
	}
	if len(candidates)==0{return nil}
	drive,_,_,err:=s.driveForURL(url)
	if err!=nil{return nil}
	checked:=make(map[string]map[string]database.SavedPreviewFile)
	mapped:=make(map[string]database.SavedPreviewFile)
	for sfid,cs:=range candidates {
		for _,c:=range cs {
			byFID,seen:=checked[c.dir]
			if !seen {
				byFID=make(map[string]database.SavedPreviewFile)
				actual,e:=s.collectSavedFilesFrom(ctx,drive,c.dir,"",0)
				if e==nil {for _,a:=range actual{if a.IsVideo{byFID[a.FID]=a}}}
				checked[c.dir]=byFID
			}
			a,ok:=byFID[c.file.FID]
			if ok && a.FileName==c.file.FileName && (c.file.Size<=0 || a.Size==c.file.Size) {mapped[sfid]=c.file;break}
		}
	}
	return mapped
}
