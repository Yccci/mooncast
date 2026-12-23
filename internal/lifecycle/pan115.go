package lifecycle

import (
	"context"
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"mooncast/internal/database"
	"mooncast/internal/domain"
	"mooncast/internal/pan115"
	"mooncast/internal/quark"
)

func (s *Service) require115() error {
	if s.pan115 == nil || !s.pan115.HasCookie() {
		return domain.Errorf(domain.CodeValidation, "尚未配置 115 Cookie，请先在设置中登录 115 网盘")
	}
	return nil
}

func (s *Service) prepare115(ctx context.Context, req PrepareRequest) (*PrepareResponse, error) {
	if err := s.require115(); err != nil {
		return nil, err
	}
	title, pwdID, stoken, pItems, err := s.pan115.InspectShareFiles(ctx, req.ShareURL, req.SharePwd)
	if err != nil {
		return nil, fmt.Errorf("share_inspect_failed: %w", err)
	}
	items := toQuarkShareItems(pItems)
	var chosen []quark.ShareFileItem
	chosenMap := map[string]bool{}
	if len(req.FileIDs) > 0 {
		want := make(map[string]struct{}, len(req.FileIDs))
		for _, id := range req.FileIDs {
			want[id] = struct{}{}
		}
		for _, it := range items {
			if _, ok := want[it.FID]; ok {
				chosen = append(chosen, it)
				chosenMap[it.FID] = true
			}
		}
	}
	if len(chosen) == 0 {
		for _, it := range items {
			if it.IsVideo {
				chosen = append(chosen, it)
				chosenMap[it.FID] = true
				break
			}
		}
	}
	if len(chosen) == 0 {
		return nil, domain.Errorf(domain.CodeNotFound, "该分享链接中暂无可直接播放的视频文件（可能为压缩包或非视频资源）")
	}

	targetDirSet := map[string]bool{}
	var baseDirs []string
	for _, it := range chosen {
		d := parentDirOfRel(it.RelPath)
		if !targetDirSet[d] {
			targetDirSet[d] = true
			baseDirs = append(baseDirs, d)
		}
	}
	for _, sub := range collectSiblingSubtitles(items, baseDirs, chosenMap, nil, 12) {
		chosen = append(chosen, sub)
		chosenMap[sub.FID] = true
	}

	primaryShare := chosen[0]
	for _, c := range chosen {
		if c.IsVideo {
			primaryShare = c
			break
		}
	}
	for _, it := range chosen {
		s.pan115.RememberSharePlay(pwdID, stoken, it.FID, it.FileName, it.Size)
	}
	cacheHours, _ := s.cachePolicy(ctx)
	if cacheHours > 0 {
		minHB := time.Now().Add(-time.Duration(cacheHours) * time.Hour).Unix()
		if cachedSess, cerr := s.db.FindReusableCachedPreview(ctx, pwdID, primaryShare.FID, minHB); cerr == nil && cachedSess != nil {
			if hit, ok := cachedSess.ShareFIDMap[primaryShare.FID]; ok && hit.FID != "" {
				if playResp, perr := s.play.ResolvePlayWithHint(ctx, hit.FID, req.ClientType, req.UserAgent, hit.FileName, hit.Size); perr == nil {
					sameOwner := (req.UserID > 0 && cachedSess.UserID == req.UserID) ||
						(req.UserID == 0 && cachedSess.UserID == 0 && cachedSess.VisitorID == req.VisitorID)
					if sameOwner {
						_ = s.db.ReactivatePreviewSession(ctx, cachedSess.ID)
						cachedSess.Status = "active"
						cachedSess.LastHeartbeat = time.Now().Unix()
						cachedSess.PrimaryFID = hit.FID
						return &PrepareResponse{
							Session:   cachedSess,
							Play:      playResp,
							Subtitles: s.buildCloudSubtitles(ctx, cachedSess.Files),
						}, nil
					}
					now := time.Now().Unix()
					reusedSess := &database.PreviewSession{
						ID:             uuid.NewString(),
						UserID:         req.UserID,
						VisitorID:      req.VisitorID,
						ShareURL:       req.ShareURL,
						SharePwd:       req.SharePwd,
						SharePwdID:     pwdID,
						QuarkTmpDirFID: cachedSess.QuarkTmpDirFID,
						PrimaryFID:     hit.FID,
						FileName:       cachedSess.FileName,
						Files:          cachedSess.Files,
						ShareFIDMap:    cachedSess.ShareFIDMap,
						TotalBytes:     cachedSess.TotalBytes,
						MediaType:      cachedSess.MediaType,
						Status:         "active",
						LastHeartbeat:  now,
						CreatedAt:      now,
					}
					if cerr2 := s.db.CreatePreviewSession(ctx, reusedSess); cerr2 == nil {
						return &PrepareResponse{
							Session:   reusedSess,
							Play:      playResp,
							Subtitles: s.buildCloudSubtitles(ctx, reusedSess.Files),
						}, nil
					}
				} else {
					_ = s.db.UpdatePreviewStatus(ctx, cachedSess.ID, "destroyed")
				}
			}
		}
	}

	tmpRootID, err := s.pan115.EnsureDirPath(ctx, s.Tmp115RootPath(ctx))
	if err != nil {
		return nil, err
	}
	sessID := uuid.NewString()
	sessFolder, err := s.pan115.CreateFolder(ctx, tmpRootID, sessID)
	if err != nil {
		return nil, err
	}
	cleanupOnErr := func() {
		s.deleteCloudDirAsync(true, []string{sessFolder.ID}, "115 预览失败回滚")
	}
	if _, err := s.pan115.SaveShareFiles(ctx, pwdID, stoken, sessFolder.ID, fromQuarkShareItems(chosen)); err != nil {
		cleanupOnErr()
		if hit, herr := s.prepare115SharePlay(ctx, req, title, pwdID, stoken, items, chosen, primaryShare); herr == nil {
			return hit, nil
		}
		return nil, err
	}

	savedFiles, err := s.collectSavedFilesFrom(ctx, s.pan115, sessFolder.ID, "", 0)
	if err != nil || len(savedFiles) == 0 {
		cleanupOnErr()
		if hit, herr := s.prepare115SharePlay(ctx, req, title, pwdID, stoken, items, chosen, primaryShare); herr == nil {
			return hit, nil
		}
		if err != nil {
			return nil, err
		}
		return nil, domain.Errorf(domain.CodeNotFound, "转存后未检测到视频文件")
	}
	sort.SliceStable(savedFiles, func(i, j int) bool {
		if savedFiles[i].IsVideo != savedFiles[j].IsVideo {
			return savedFiles[i].IsVideo
		}
		return savedFiles[i].FileName < savedFiles[j].FileName
	})
	primary := savedFiles[0]
	foundVideo := false
	for _, f := range savedFiles {
		if f.IsVideo {
			primary = f
			foundVideo = true
			break
		}
	}
	if !foundVideo {
		cleanupOnErr()
		if hit, herr := s.prepare115SharePlay(ctx, req, title, pwdID, stoken, items, chosen, primaryShare); herr == nil {
			return hit, nil
		}
		return nil, domain.Errorf(domain.CodeNotFound, "转存后未检测到可播放视频文件")
	}

	displayTitle := strings.TrimSpace(req.TitleHint)
	if displayTitle == "" {
		displayTitle = strings.TrimSpace(title)
	}
	if displayTitle == "" {
		displayTitle = primary.FileName
	}
	var itemVideoNames []string
	for _, it := range items {
		if it.IsVideo {
			itemVideoNames = append(itemVideoNames, it.FileName)
		}
	}
	if len(itemVideoNames) == 0 {
		for _, f := range savedFiles {
			if f.IsVideo {
				itemVideoNames = append(itemVideoNames, f.FileName)
			}
		}
	}
	mediaType := inferMediaType(req.MediaType, displayTitle, itemVideoNames, len(itemVideoNames))
	shareMap := map[string]database.SavedPreviewFile{}
	for _, f := range savedFiles {
		if strings.EqualFold(path.Base(f.FileName), path.Base(primaryShare.FileName)) {
			shareMap[primaryShare.FID] = f
			break
		}
	}
	if _, ok := shareMap[primaryShare.FID]; !ok {
		shareMap[primaryShare.FID] = primary
	}
	var totalBytes int64
	for _, f := range savedFiles {
		totalBytes += f.Size
	}
	now := time.Now().Unix()
	sess := &database.PreviewSession{
		ID:             sessID,
		UserID:         req.UserID,
		VisitorID:      req.VisitorID,
		ShareURL:       req.ShareURL,
		SharePwd:       req.SharePwd,
		SharePwdID:     pwdID,
		QuarkTmpDirFID: sessFolder.ID,
		PrimaryFID:     primary.FID,
		FileName:       displayTitle,
		Files:          savedFiles,
		ShareFIDMap:    shareMap,
		TotalBytes:     totalBytes,
		MediaType:      mediaType,
		Status:         "active",
		LastHeartbeat:  now,
		CreatedAt:      now,
	}
	if err := s.db.CreatePreviewSession(ctx, sess); err != nil {
		cleanupOnErr()
		return nil, err
	}
	playResp, err := s.play.ResolvePlayWithHint(ctx, primary.FID, req.ClientType, req.UserAgent, primary.FileName, primary.Size)
	if err != nil {
		_ = s.DestroyPreview(context.Background(), sessID, 0, "", true, true)
		return nil, err
	}
	return &PrepareResponse{
		Session:   sess,
		Play:      playResp,
		Subtitles: s.buildCloudSubtitles(ctx, savedFiles),
	}, nil
}

func (s *Service) prepare115SharePlay(ctx context.Context, req PrepareRequest, title, pwdID, receiveCode string, items, chosen []quark.ShareFileItem, primaryShare quark.ShareFileItem) (*PrepareResponse, error) {
	for _, it := range chosen {
		s.pan115.RememberSharePlay(pwdID, receiveCode, it.FID, it.FileName, it.Size)
	}
	playResp, err := s.play.ResolvePlayWithHint(ctx, primaryShare.FID, req.ClientType, req.UserAgent, primaryShare.FileName, primaryShare.Size)
	if err != nil {
		return nil, err
	}
	displayTitle := strings.TrimSpace(req.TitleHint)
	if displayTitle == "" {
		displayTitle = strings.TrimSpace(title)
	}
	if displayTitle == "" {
		displayTitle = primaryShare.FileName
	}
	var saved []database.SavedPreviewFile
	var videoNames []string
	var totalBytes int64
	for _, it := range chosen {
		saved = append(saved, database.SavedPreviewFile{
			FID:        it.FID,
			FileName:   it.FileName,
			RelPath:    it.RelPath,
			Size:       it.Size,
			IsVideo:    it.IsVideo,
			IsSubtitle: it.IsSubtitle,
		})
		totalBytes += it.Size
		if it.IsVideo {
			videoNames = append(videoNames, it.FileName)
		}
	}
	if len(videoNames) == 0 {
		for _, it := range items {
			if it.IsVideo {
				videoNames = append(videoNames, it.FileName)
			}
		}
	}
	if len(saved) == 0 {
		return nil, domain.Errorf(domain.CodeNotFound, "该分享链接中暂无可直接播放的视频文件（可能为压缩包或非视频资源）")
	}
	now := time.Now().Unix()
	sess := &database.PreviewSession{
		ID:            uuid.NewString(),
		UserID:        req.UserID,
		VisitorID:     req.VisitorID,
		ShareURL:      req.ShareURL,
		SharePwd:      req.SharePwd,
		SharePwdID:    pwdID,
		PrimaryFID:    primaryShare.FID,
		FileName:      displayTitle,
		Files:         saved,
		ShareFIDMap:   map[string]database.SavedPreviewFile{primaryShare.FID: saved[0]},
		TotalBytes:    totalBytes,
		MediaType:     inferMediaType(req.MediaType, displayTitle, videoNames, len(videoNames)),
		Status:        "active",
		LastHeartbeat: now,
		CreatedAt:     now,
	}
	if err := s.db.CreatePreviewSession(ctx, sess); err != nil {
		return nil, err
	}
	return &PrepareResponse{
		Session:   sess,
		Play:      playResp,
		Subtitles: s.buildCloudSubtitles(ctx, saved),
	}, nil
}

func (s *Service) deleteCloudDirAsync(use115 bool, fileIDs []string, logTag string) {
	clean := make([]string, 0, len(fileIDs))
	for _, id := range fileIDs {
		if id = strings.TrimSpace(id); id != "" {
			clean = append(clean, id)
		}
	}
	if len(clean) == 0 {
		return
	}
	go func() {
		bg, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		var err error
		if use115 {
			if s.pan115 == nil {
				return
			}
			err = s.pan115.PermanentDelete(bg, clean)
		} else if s.quark != nil {
			err = s.quark.PermanentDelete(bg, clean)
		}
		if err != nil && s.log != nil {
			s.log.Warn(logTag+"失败", "ids", clean, "err", err)
		}
	}()
}

func (s *Service) deleteSessionTmpAsync(sess *database.PreviewSession, logTag string) {
	if sess == nil {
		return
	}
	dirFID := strings.TrimSpace(sess.QuarkTmpDirFID)
	if dirFID == "" {
		return
	}
	used, uerr := s.db.HasOtherActiveOrCachedPreviewByDirFID(context.Background(), dirFID, sess.ID)
	if uerr != nil || used {
		return
	}
	s.deleteCloudDirAsync(pan115.IsShareURL(sess.ShareURL), []string{dirFID}, logTag)
}

type shareDrive interface {
	fileLister
	InspectShareFiles(ctx context.Context, shareURL, passcode string) (string, string, string, []quark.ShareFileItem, error)
	SaveShareFiles(ctx context.Context, pwdID, stoken, toPdirFID string, items []quark.ShareFileItem) ([]string, error)
	SaveShareFilesBySubDir(ctx context.Context, pwdID, stoken, rootDirFID, basePrefix string, items []quark.ShareFileItem, existingDirMap map[string]string, allShareItems []quark.ShareFileItem) ([]string, error)
	EnsureDirPath(ctx context.Context, dirPath string) (string, error)
	CreateFolder(ctx context.Context, parentID, name string) (*domain.FileItem, error)
	MoveFiles(ctx context.Context, fileIDs []string, targetParentID, sourceParentID string) error
	PermanentDelete(ctx context.Context, fileIDs []string) error
}

func toQuarkShareItems(in []pan115.ShareFileItem) []quark.ShareFileItem {
	out := make([]quark.ShareFileItem, 0, len(in))
	for _, it := range in {
		out = append(out, quark.ShareFileItem{
			FID:           it.FID,
			FileName:      it.FileName,
			Size:          it.Size,
			IsDir:         it.IsDir,
			ShareFidToken: it.ShareFidToken,
			RelPath:       it.RelPath,
			IsVideo:       it.IsVideo,
			IsSubtitle:    it.IsSubtitle,
		})
	}
	return out
}

func fromQuarkShareItems(in []quark.ShareFileItem) []pan115.ShareFileItem {
	out := make([]pan115.ShareFileItem, 0, len(in))
	for _, it := range in {
		out = append(out, pan115.ShareFileItem{
			FID:           it.FID,
			FileName:      it.FileName,
			Size:          it.Size,
			IsDir:         it.IsDir,
			ShareFidToken: it.ShareFidToken,
			RelPath:       it.RelPath,
			IsVideo:       it.IsVideo,
			IsSubtitle:    it.IsSubtitle,
		})
	}
	return out
}

type pan115Drive struct{ *pan115.Client }

func (d pan115Drive) InspectShareFiles(ctx context.Context, shareURL, passcode string) (string, string, string, []quark.ShareFileItem, error) {
	title, code, tok, items, err := d.Client.InspectShareFiles(ctx, shareURL, passcode)
	return title, code, tok, toQuarkShareItems(items), err
}

func (d pan115Drive) SaveShareFiles(ctx context.Context, pwdID, stoken, toPdirFID string, items []quark.ShareFileItem) ([]string, error) {
	return d.Client.SaveShareFiles(ctx, pwdID, stoken, toPdirFID, fromQuarkShareItems(items))
}

func (d pan115Drive) SaveShareFilesBySubDir(ctx context.Context, pwdID, stoken, rootDirFID, basePrefix string, items []quark.ShareFileItem, existingDirMap map[string]string, allShareItems []quark.ShareFileItem) ([]string, error) {
	return d.Client.SaveShareFilesBySubDir(ctx, pwdID, stoken, rootDirFID, basePrefix, fromQuarkShareItems(items), existingDirMap, fromQuarkShareItems(allShareItems))
}

func (s *Service) driveForURL(shareURL string) (d shareDrive, libRoot, tmpRoot func(context.Context) string, err error) {
	if pan115.IsShareURL(shareURL) {
		if err := s.require115(); err != nil {
			return nil, nil, nil, err
		}
		return pan115Drive{s.pan115}, s.LibraryRootPath, s.TmpRootPath, nil
	}
	if s.quark == nil {
		return nil, nil, nil, domain.Errorf(domain.CodeInternal, "夸克客户端未初始化")
	}
	return s.quark, s.LibraryRootPath, s.TmpRootPath, nil
}
