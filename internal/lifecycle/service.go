package lifecycle

import (
	"context"
	"fmt"
	"log/slog"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"mooncast/internal/database"
	"mooncast/internal/domain"
	"mooncast/internal/logger"
	"mooncast/internal/pan115"
	"mooncast/internal/quark"
	"mooncast/internal/scraper"
	"mooncast/internal/scraper/rules"
)

const (
	DefaultTmpRootPath     = "/_MoonCast_Tmp"
	DefaultLibraryRootPath = "/MoonCast_Library"
)

func normalizeQuarkPath(raw, fallback string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		s = fallback
	}
	s = strings.ReplaceAll(s, "\\", "/")
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	s = strings.TrimRight(s, "/")
	if s == "" {
		return fallback
	}
	return s
}

func (s *Service) TmpRootPath(ctx context.Context) string {
	v, _ := s.db.GetSetting(ctx, "tmp_quark_path")
	return normalizeQuarkPath(v, DefaultTmpRootPath)
}

func (s *Service) LibraryRootPath(ctx context.Context) string {
	v, _ := s.db.GetSetting(ctx, "library_quark_path")
	return normalizeQuarkPath(v, DefaultLibraryRootPath)
}

func (s *Service) Tmp115RootPath(ctx context.Context) string {
	return s.TmpRootPath(ctx)
}

func (s *Service) Library115RootPath(ctx context.Context) string {
	return s.LibraryRootPath(ctx)
}

func (s *Service) cachePolicy(ctx context.Context) (hours int, maxBytes int64) {
	hStr, _ := s.db.GetSetting(ctx, "preview_cache_hours")
	h, err := strconv.Atoi(strings.TrimSpace(hStr))
	if err != nil || h < 0 {
		h = 72
	}
	gStr, _ := s.db.GetSetting(ctx, "preview_cache_max_gb")
	g, err := strconv.ParseInt(strings.TrimSpace(gStr), 10, 64)
	if err != nil || g <= 0 {
		g = 500
	}
	return h, g * 1024 * 1024 * 1024
}

type cachedDirSubtitles struct {
	subs      []CloudSubtitle
	expiresAt time.Time
}

type Service struct {
	db      *database.DB
	quark   *quark.Client
	pan115  *pan115.Client
	play    *quark.PlayService
	scraper *scraper.Service
	log     *slog.Logger

	dirSubMu    sync.RWMutex
	dirSubCache map[string]cachedDirSubtitles

	transferLocks [64]sync.Mutex

	sweepMu sync.Mutex
	orphanMu          sync.Mutex
	lastOrphanSweepAt time.Time
	orphanFirstSeen   map[string]time.Time
}

func NewService(db *database.DB, q *quark.Client, p *quark.PlayService, sc *scraper.Service, log *slog.Logger) *Service {
	return &Service{
		db:              db,
		quark:           q,
		play:            p,
		scraper:         sc,
		log:             log,
		dirSubCache:     make(map[string]cachedDirSubtitles),
		orphanFirstSeen: make(map[string]time.Time),
	}
}

func (s *Service) SetPan115(c *pan115.Client) { s.pan115 = c }

type fileLister interface {
	ListFiles(ctx context.Context, parentID string) ([]domain.FileItem, error)
}

func inferMediaType(requested, titleHint string, fileNames []string, videoCount int) string {
	if requested == "tv" || requested == "movie" {
		return requested
	}
	for _, fn := range fileNames {
		if rules.HasExplicitTVEpisodePattern(fn) {
			return "tv"
		}
	}
	if videoCount > 1 && !rules.IsCollectionHint(titleHint) {
		return "tv"
	}
	return "movie"
}

func seasonFromRelPath(relPath string) int {
	clean := strings.Trim(strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/"), "/")
	if clean == "" {
		return 0
	}
	dir := path.Dir(clean)
	if dir == "" || dir == "." {
		return 0
	}
	segs := strings.Split(dir, "/")
	for i := len(segs) - 1; i >= 0; i-- {
		seg := strings.TrimSpace(segs[i])
		if seg == "" || seg == "." {
			continue
		}
		if sn := rules.ParseSeasonDirNumber(seg); sn != nil && *sn > 0 {
			return *sn
		}
	}
	return 0
}

func parseSeasonAndEpisode(relPath, fileName string) (season int, epNum int, isSpecial bool) {
	if rules.IsVarietyOrSpecial(fileName) {
		se := seasonFromRelPath(relPath)
		if se <= 0 {
			se, _ = scraper.ParseEpisodeNumbers(fileName)
		}
		if se <= 0 {
			se = 1
		}
		return se, 0, true
	}
	se, ep := scraper.ParseEpisodeNumbers(fileName)
	if !rules.HasExplicitSeasonToken(fileName) {
		if dirSe := seasonFromRelPath(relPath); dirSe > 0 {
			se = dirSe
		}
	}
	if se <= 0 {
		se = 1
	}
	return se, ep, false
}

type InspectResult struct {
	Title string                `json:"title"`
	PwdID string                `json:"pwd_id"`
	Files []quark.ShareFileItem `json:"files"`
}

func (s *Service) InspectShare(ctx context.Context, shareURL, passcode string) (*InspectResult, error) {
	if pan115.IsShareURL(shareURL) {
		if s.pan115 == nil {
			return nil, domain.Errorf(domain.CodeValidation, "115 网盘未启用")
		}
		title, pwdID, _, pItems, err := s.pan115.InspectShareFiles(ctx, shareURL, passcode)
		if err != nil {
			return nil, err
		}
		items := toQuarkShareItems(pItems)
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].IsVideo != items[j].IsVideo {
				return items[i].IsVideo
			}
			return items[i].RelPath < items[j].RelPath
		})
		return &InspectResult{Title: title, PwdID: pwdID, Files: items}, nil
	}
	title, pwdID, _, items, err := s.quark.InspectShareFiles(ctx, shareURL, passcode)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].IsVideo != items[j].IsVideo {
			return items[i].IsVideo
		}
		return items[i].RelPath < items[j].RelPath
	})
	return &InspectResult{
		Title: title,
		PwdID: pwdID,
		Files: items,
	}, nil
}

type PrepareRequest struct {
	ShareURL   string   `json:"share_url"`
	SharePwd   string   `json:"share_pwd"`
	FileIDs    []string `json:"file_ids"`
	TitleHint  string   `json:"title_hint"`
	MediaType  string   `json:"media_type"`
	ClientType string   `json:"client_type"`
	UserAgent  string   `json:"-"`
	UserID     int64    `json:"-"`
	VisitorID  string   `json:"-"`
}

type CloudSubtitle struct {
	FID      string `json:"fid"`
	FileName string `json:"file_name"`
	URL      string `json:"url"`
}

type PrepareResponse struct {
	Session   *database.PreviewSession `json:"session"`
	Play      *quark.PlayResponse      `json:"play"`
	Subtitles []CloudSubtitle          `json:"subtitles,omitempty"`
}

func parentDirOfRel(rel string) string {
	rel = strings.TrimPrefix(strings.TrimSpace(rel), "/")
	idx := strings.LastIndexByte(rel, '/')
	if idx < 0 {
		return ""
	}
	return rel[:idx]
}

var commonSubtitleSubdirs = []string{"sub", "subs", "subtitle", "subtitles", "字幕"}

func allowedSubtitleDirs(baseDirs []string) map[string]bool {
	allowed := make(map[string]bool, len(baseDirs)*(len(commonSubtitleSubdirs)+1))
	for _, d := range baseDirs {
		norm := strings.ToLower(strings.Trim(strings.TrimSpace(d), "/"))
		allowed[norm] = true
		for _, sub := range commonSubtitleSubdirs {
			if norm == "" {
				allowed[sub] = true
			} else {
				allowed[norm+"/"+sub] = true
			}
		}
	}
	return allowed
}

func collectSiblingSubtitles(items []quark.ShareFileItem, baseDirs []string, excludeFIDs, excludeNames map[string]bool, limit int) []quark.ShareFileItem {
	if limit <= 0 || len(baseDirs) == 0 {
		return nil
	}
	allowed := allowedSubtitleDirs(baseDirs)
	var out []quark.ShareFileItem
	for _, it := range items {
		if len(out) >= limit {
			break
		}
		if !(it.IsSubtitle || quark.IsSubtitleFilename(it.FileName)) {
			continue
		}
		if excludeFIDs != nil && excludeFIDs[it.FID] {
			continue
		}
		if excludeNames != nil && excludeNames[it.FileName] {
			continue
		}
		dir := strings.ToLower(strings.Trim(parentDirOfRel(it.RelPath), "/"))
		if !allowed[dir] {
			continue
		}
		out = append(out, it)
	}
	return out
}

func (s *Service) BuildCloudSubtitles(ctx context.Context, files []database.SavedPreviewFile) []CloudSubtitle {
	return s.buildCloudSubtitles(ctx, files)
}

func (s *Service) buildCloudSubtitles(ctx context.Context, files []database.SavedPreviewFile) []CloudSubtitle {
	var subs []CloudSubtitle
	for _, f := range files {
		if f.IsSubtitle || quark.IsSubtitleFilename(f.FileName) {
			subs = append(subs, CloudSubtitle{
				FID:      f.FID,
				FileName: f.FileName,
				URL:      s.play.SignSubtitleURL(ctx, f.FID),
			})
		}
	}
	return subs
}

func (s *Service) PreparePreview(ctx context.Context, req PrepareRequest) (*PrepareResponse, error) {
	if pan115.IsShareURL(req.ShareURL) {
		return s.prepare115(ctx, req)
	}
	title, pwdID, stoken, items, err := s.quark.InspectShareFiles(ctx, req.ShareURL, req.SharePwd)
	if err != nil {
		return nil, fmt.Errorf("share_inspect_failed: %w", err)
	}
	s.rememberShareDirectory(ctx, req.UserID, req.ShareURL, req.SharePwd, items)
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
	unlock := s.lockShareTransfer(req.ShareURL, pwdID)
	defer unlock()
	if err := ctx.Err(); err != nil { return nil, err }
	if reused, err := s.reusePreview(ctx, req, pwdID, primaryShare, chosen); err != nil || reused != nil {
		return reused, err
	}

	tmpRootID, err := s.quark.EnsureDirPath(ctx, s.TmpRootPath(ctx))
	if err != nil {
		return nil, err
	}
	sessID := uuid.NewString()
	sessFolder, err := s.quark.CreateFolder(ctx, tmpRootID, sessID)
	if err != nil {
		return nil, err
	}

	cleanupOnErr := func() {
		s.permanentDeleteAsync([]string{sessFolder.ID}, "预览失败回滚")
	}

	topFIDs, err := s.quark.SaveShareFiles(ctx, pwdID, stoken, sessFolder.ID, chosen)
	if err != nil {
		cleanupOnErr()
		return nil, err
	}

	allFlat := true
	for _, it := range chosen {
		if it.IsDir {
			allFlat = false
			break
		}
	}
	shareMap := map[string]database.SavedPreviewFile{}
	var totalBytes int64
	var savedFiles []database.SavedPreviewFile
	if allFlat && len(topFIDs) == len(chosen) {
		savedFiles = make([]database.SavedPreviewFile, 0, len(chosen))
		for i, it := range chosen {
			sf := database.SavedPreviewFile{
				FID:          topFIDs[i],
				FileName:     it.FileName,
				RelPath:      it.RelPath,
				ParentDirFID: sessFolder.ID,
				Size:         it.Size,
				IsVideo:      it.IsVideo,
				IsSubtitle:   it.IsSubtitle,
			}
			savedFiles = append(savedFiles, sf)
			shareMap[it.FID] = sf
		}
	} else {
		savedFiles, err = s.collectSavedFiles(ctx, sessFolder.ID, "", 0)
		if err != nil || len(savedFiles) == 0 {
			cleanupOnErr()
			if err != nil {
				return nil, err
			}
			return nil, domain.Errorf(domain.CodeNotFound, "转存后未检测到视频文件")
		}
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

	for _, f := range savedFiles {
		totalBytes += f.Size
	}
	if _, ok := shareMap[primaryShare.FID]; !ok {
		shareMap[primaryShare.FID] = primary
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
		// Transfer succeeded. Retain the registered file for retries rather
		// than deleting it merely because the playback URL failed.
		if s.confirmedMissing(ctx, req.ShareURL, primary.FID) {
			_ = s.DestroyPreview(context.Background(), sessID, 0, "", true, true)
		}
		return nil, err
	}
	return &PrepareResponse{
		Session:   sess,
		Play:      playResp,
		Subtitles: s.buildCloudSubtitles(ctx, savedFiles),
	}, nil
}

func (s *Service) collectSavedFiles(ctx context.Context, dirFID, prefix string, depth int) ([]database.SavedPreviewFile, error) {
	return s.collectSavedFilesFrom(ctx, s.quark, dirFID, prefix, depth)
}

func (s *Service) collectSavedFilesFrom(ctx context.Context, lister fileLister, dirFID, prefix string, depth int) ([]database.SavedPreviewFile, error) {
	if lister == nil {
		return nil, domain.Errorf(domain.CodeInternal, "网盘客户端未初始化")
	}
	items, err := lister.ListFiles(ctx, dirFID)
	if err != nil {
		return nil, err
	}
	type subJob struct {
		idx     int
		dirID   string
		relPath string
	}
	var subJobs []subJob
	slotJobIdx := make([]int, len(items))
	for i := range slotJobIdx {
		slotJobIdx[i] = -1
	}
	if depth < 4 {
		for i, it := range items {
			if it.IsDir {
				slotJobIdx[i] = len(subJobs)
				subJobs = append(subJobs, subJob{
					idx:     len(subJobs),
					dirID:   it.ID,
					relPath: path.Join(prefix, it.Name),
				})
			}
		}
	}

	subResults := make([][]database.SavedPreviewFile, len(subJobs))
	if len(subJobs) == 1 {
		if sub, serr := s.collectSavedFilesFrom(ctx, lister, subJobs[0].dirID, subJobs[0].relPath, depth+1); serr == nil {
			subResults[0] = sub
		}
	} else if len(subJobs) > 1 {
		jobs := make(chan subJob, len(subJobs))
		for _, job := range subJobs {
			jobs <- job
		}
		close(jobs)

		workers := 4
		if len(subJobs) < workers {
			workers = len(subJobs)
		}
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for job := range jobs {
					if ctx.Err() != nil {
						return
					}
					if sub, serr := s.collectSavedFilesFrom(ctx, lister, job.dirID, job.relPath, depth+1); serr == nil {
						subResults[job.idx] = sub
					}
				}
			}()
		}
		wg.Wait()
	}

	var out []database.SavedPreviewFile
	for i, it := range items {
		relPath := path.Join(prefix, it.Name)
		if !it.IsDir {
			out = append(out, database.SavedPreviewFile{
				FID:          it.ID,
				FileName:     it.Name,
				RelPath:      relPath,
				ParentDirFID: dirFID,
				Size:         it.Size,
				IsVideo:      quark.IsVideoFilename(it.Name),
				IsSubtitle:   quark.IsSubtitleFilename(it.Name),
			})
		} else if j := slotJobIdx[i]; j >= 0 {
			out = append(out, subResults[j]...)
		}
	}
	return out, nil
}

func (s *Service) permanentDeleteAsync(fileIDs []string, logTag string) {
	if s.quark == nil {
		return
	}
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
		if err := s.quark.PermanentDelete(bg, clean); err != nil && s.log != nil {
			s.log.Warn(logTag+"失败", "ids", clean, "err", err)
		}
	}()
}

// ClosePreviewAsync 关闭预览会话并按缓存策略处理临时网盘目录，绝不阻塞 HTTP 请求。
func (s *Service) ClosePreviewAsync(ctx context.Context, sessionID string, actorUserID int64, visitorID string, isAdmin bool, force bool) error {
	sess, err := s.db.GetPreviewSession(ctx, sessionID)
	if err != nil {
		return err
	}
	if sess == nil {
		return nil
	}
	if force && !isAdmin {
		return domain.Errorf(domain.CodePermissionDenied, "仅管理员可强制销毁预览缓存")
	}
	if !isAdmin {
		if sess.UserID > 0 && sess.UserID != actorUserID {
			return domain.Errorf(domain.CodePermissionDenied, "无权清理他人预览会话")
		}
		if sess.UserID == 0 && sess.VisitorID != "" && sess.VisitorID != visitorID && actorUserID == 0 {
			return domain.Errorf(domain.CodePermissionDenied, "无权清理他人预览会话")
		}
	}
	if sess.Status == "promoted" || sess.Status == "destroyed" {
		return nil
	}
	if !force {
		cacheHours, _ := s.cachePolicy(ctx)
		if cacheHours == 0 {
			if err := s.db.UpdatePreviewStatus(ctx, sessionID, "destroyed"); err != nil {
				return err
			}
			if dirFID := strings.TrimSpace(sess.QuarkTmpDirFID); dirFID != "" {
				used, uerr := s.db.HasOtherActiveOrCachedPreviewByDirFID(ctx, dirFID, sess.ID)
				if uerr == nil && !used {
					s.deleteCloudDirAsync(pan115.IsShareURL(sess.ShareURL), []string{dirFID}, "关闭预览即播即焚异步清理")
				}
			}
			return nil
		}
		if sess.Status == "active" {
			_ = s.db.UpdatePreviewStatus(ctx, sessionID, "cached")
		}
		go func() {
			bg, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			s.SweepExpired(bg)
		}()
		return nil
	}
	if err := s.db.UpdatePreviewStatus(ctx, sessionID, "destroyed"); err != nil {
		return err
	}
	if dirFID := strings.TrimSpace(sess.QuarkTmpDirFID); dirFID != "" {
		used, uerr := s.db.HasOtherActiveOrCachedPreviewByDirFID(ctx, dirFID, sess.ID)
		if uerr == nil && !used {
			s.deleteCloudDirAsync(pan115.IsShareURL(sess.ShareURL), []string{dirFID}, "强制关闭预览异步清理")
		}
	}
	return nil
}

func (s *Service) DestroyPreview(ctx context.Context, sessionID string, actorUserID int64, visitorID string, isAdmin bool, force bool) error {
	sess, err := s.db.GetPreviewSession(ctx, sessionID)
	if err != nil {
		return err
	}
	if sess == nil {
		return nil
	}
	if force && !isAdmin {
		return domain.Errorf(domain.CodePermissionDenied, "仅管理员可强制销毁预览缓存")
	}
	if !isAdmin {
		if sess.UserID > 0 && sess.UserID != actorUserID {
			return domain.Errorf(domain.CodePermissionDenied, "无权清理他人预览会话")
		}
		if sess.UserID == 0 && sess.VisitorID != "" && sess.VisitorID != visitorID && actorUserID == 0 {
			return domain.Errorf(domain.CodePermissionDenied, "无权清理他人预览会话")
		}
	}
	if sess.Status == "promoted" || sess.Status == "destroyed" {
		return nil
	}
	if !force {
		cacheHours, _ := s.cachePolicy(ctx)
		if cacheHours > 0 {
			if sess.Status == "active" {
				_ = s.db.UpdatePreviewStatus(ctx, sessionID, "cached")
			}
			go func() {
				bg, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				s.SweepExpired(bg)
			}()
			return nil
		}
	}
	if (sess.Status == "active" || sess.Status == "cached") && strings.TrimSpace(sess.QuarkTmpDirFID) != "" {
		used, uerr := s.db.HasOtherActiveOrCachedPreviewByDirFID(ctx, sess.QuarkTmpDirFID, sess.ID)
		if uerr != nil {
			return uerr
		}
		if !used {
			var err error
			if pan115.IsShareURL(sess.ShareURL) {
				if s.pan115 != nil {
					err = s.pan115.PermanentDelete(ctx, []string{sess.QuarkTmpDirFID})
				}
			} else if s.quark != nil {
				err = s.quark.PermanentDelete(ctx, []string{sess.QuarkTmpDirFID})
			}
			if err != nil {
				msg := strings.ToLower(err.Error())
				if strings.Contains(msg, "23004") || strings.Contains(msg, "文件已经删除") || strings.Contains(msg, "not found") || strings.Contains(msg, "不存在") {
					return s.db.UpdatePreviewStatus(ctx, sessionID, "destroyed")
				}
				if s.log != nil {
					_, ip := logger.RequestActorFromContext(ctx)
					if ip == "" {
						ip = "local"
					}
					s.log.Warn("清理临时预览目录失败", "ip", ip, "session", sessionID, "dir_fid", sess.QuarkTmpDirFID, "err", err)
				}
				return err
			}
		}
	}
	return s.db.UpdatePreviewStatus(ctx, sessionID, "destroyed")
}

func (s *Service) CleanupAllTmp(ctx context.Context) (int, error) {
	actives, err := s.db.ListCachedOrActivePreviews(ctx)
	if err != nil {
		return 0, err
	}
	seen := make(map[string]struct{}, len(actives))
	var quarkIDs, ids115 []string
	for _, sess := range actives {
		_ = s.db.UpdatePreviewStatus(ctx, sess.ID, "destroyed")
		if fid := strings.TrimSpace(sess.QuarkTmpDirFID); fid != "" {
			if _, ok := seen[fid]; !ok {
				seen[fid] = struct{}{}
				if pan115.IsShareURL(sess.ShareURL) {
					ids115 = append(ids115, fid)
				} else {
					quarkIDs = append(quarkIDs, fid)
				}
			}
		}
	}
	if s.quark != nil {
		if tmpRootID, err := s.quark.EnsureDirPath(ctx, s.TmpRootPath(ctx)); err == nil {
			if items, lerr := s.quark.ListFiles(ctx, tmpRootID); lerr == nil {
				for _, it := range items {
					if fid := strings.TrimSpace(it.ID); fid != "" {
						if _, ok := seen[fid]; !ok {
							seen[fid] = struct{}{}
							quarkIDs = append(quarkIDs, fid)
						}
					}
				}
			}
		}
	}
	if s.pan115 != nil && s.pan115.HasCookie() {
		if tmpRootID, err := s.pan115.EnsureDirPath(ctx, s.Tmp115RootPath(ctx)); err == nil {
			if items, lerr := s.pan115.ListFiles(ctx, tmpRootID); lerr == nil {
				for _, it := range items {
					if fid := strings.TrimSpace(it.ID); fid != "" {
						if _, ok := seen[fid]; !ok {
							seen[fid] = struct{}{}
							ids115 = append(ids115, fid)
						}
					}
				}
			}
		}
	}
	if len(quarkIDs) > 0 {
		ids := quarkIDs
		go func() {
			bg, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			if s.quark != nil {
				if err := s.quark.PermanentDelete(bg, ids); err != nil && s.log != nil {
					s.log.Warn("后台异步清空夸克临时目录失败", "count", len(ids), "err", err)
				}
			}
		}()
	}
	if len(ids115) > 0 {
		ids := ids115
		go func() {
			bg, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			if s.pan115 != nil {
				if err := s.pan115.PermanentDelete(bg, ids); err != nil && s.log != nil {
					s.log.Warn("后台异步清空 115 临时目录失败", "count", len(ids), "err", err)
				}
			}
		}()
	}
	cleaned := len(quarkIDs) + len(ids115)
	if len(actives) > cleaned {
		cleaned = len(actives)
	}
	return cleaned, nil
}

func sessionHistoryLastWatchAt(sess database.PreviewSession, protected *database.HistoryProtectionSet) int64 {
	if protected == nil {
		return 0
	}
	var latest int64
	checkFID := func(fid string) {
		fid = strings.TrimSpace(fid)
		if fid == "" {
			return
		}
		if ts, ok := protected.QuarkFIDs[fid]; ok && ts > latest {
			latest = ts
		}
	}
	checkFID(sess.PrimaryFID)
	for _, f := range sess.Files {
		checkFID(f.FID)
	}
	for _, sf := range sess.ShareFIDMap {
		checkFID(sf.FID)
	}
	if normURL := database.NormalizeHistoryShareURL(sess.ShareURL); normURL != "" {
		if ts, ok := protected.ShareURLs[normURL]; ok && ts > latest {
			latest = ts
		}
	}
	return latest
}

type PreviewCachePoolStats struct {
	TotalBytes         int64 `json:"total_bytes"`
	MaxBytes           int64 `json:"max_bytes"`
	CacheHours         int   `json:"cache_hours"`
	ActiveCount        int   `json:"active_count"`
	NormalCachedCount  int   `json:"normal_cached_count"`
	NormalCachedBytes  int64 `json:"normal_cached_bytes"`
	HistoryCachedCount int   `json:"history_cached_count"`
	HistoryCachedBytes int64 `json:"history_cached_bytes"`
}

func previewSessionDirKey(sess database.PreviewSession) string {
	if fid := strings.TrimSpace(sess.QuarkTmpDirFID); fid != "" {
		return "dir:" + fid
	}
	return "sess:" + sess.ID
}

// Provider-specific storage statistics count only files actually transferred into
// a temporary cloud directory. A share-only preview has no directory to charge.
func previewInStorageProvider(sess database.PreviewSession, provider string) bool {
	if provider == "" {
		return true
	}
	if strings.TrimSpace(sess.QuarkTmpDirFID) == "" {
		return false
	}
	is115 := pan115.IsShareURL(sess.ShareURL) || pan115.LooksLikeFileID(sess.QuarkTmpDirFID)
	return (provider == "115" && is115) || (provider == "quark" && !is115)
}

func (s *Service) GetPreviewCachePoolStats(ctx context.Context, providers ...string) PreviewCachePoolStats {
	provider := ""
	if len(providers) > 0 {
		provider = providers[0]
	}
	cacheHours, maxBytes := s.cachePolicy(ctx)
	stats := PreviewCachePoolStats{
		MaxBytes:   maxBytes,
		CacheHours: cacheHours,
	}
	if s.db == nil {
		return stats
	}
	all, err := s.db.ListCachedOrActivePreviews(ctx)
	if err != nil {
		return stats
	}
	protected, _ := s.db.ListRecentHistoryProtectedKeys(ctx, 0)

	type dirGroup struct {
		bytes            int64
		hasActive        bool
		hasHistoryCached bool
		hasNormalCached  bool
	}
	groups := make(map[string]*dirGroup)
	for _, sess := range all {
		if !previewInStorageProvider(sess, provider) {
			continue
		}
		dk := previewSessionDirKey(sess)
		g, ok := groups[dk]
		if !ok {
			g = &dirGroup{}
			groups[dk] = g
		}
		if sess.TotalBytes > g.bytes {
			g.bytes = sess.TotalBytes
		}
		if sess.Status == "active" {
			stats.ActiveCount++
			g.hasActive = true
			continue
		}
		if sess.Status == "cached" {
			if sessionHistoryLastWatchAt(sess, protected) > 0 {
				stats.HistoryCachedCount++
				g.hasHistoryCached = true
			} else {
				stats.NormalCachedCount++
				g.hasNormalCached = true
			}
		}
	}
	for _, g := range groups {
		stats.TotalBytes += g.bytes
		if g.hasActive {
			continue
		}
		if g.hasHistoryCached {
			stats.HistoryCachedBytes += g.bytes
		} else if g.hasNormalCached {
			stats.NormalCachedBytes += g.bytes
		}
	}
	return stats
}

type PreviewSessionDetail struct {
	ID             string `json:"id"`
	UserID         int64  `json:"user_id"`
	Username       string `json:"username"`
	FileName       string `json:"file_name"`
	MediaType      string `json:"media_type"`
	Status         string `json:"status"`
	Category       string `json:"category"` // "active" | "history_cached" | "normal_cached"
	TotalBytes     int64  `json:"total_bytes"`
	FileCount      int    `json:"file_count"`
	LastHeartbeat  int64  `json:"last_heartbeat_at"`
	LastWatchAt    int64  `json:"last_watch_at"`
	CreatedAt      int64  `json:"created_at"`
	QuarkTmpDirFID string `json:"quark_tmp_dir_fid"`
}

func (s *Service) ListPreviewSessionDetails(ctx context.Context, category string, providers ...string) ([]PreviewSessionDetail, error) {
	provider := ""
	if len(providers) > 0 {
		provider = providers[0]
	}
	if s.db == nil {
		return []PreviewSessionDetail{}, nil
	}
	all, err := s.db.ListCachedOrActivePreviews(ctx)
	if err != nil {
		return nil, err
	}
	protected, _ := s.db.ListRecentHistoryProtectedKeys(ctx, 0)
	users, _ := s.db.ListUsers(ctx)
	userNames := make(map[int64]string, len(users))
	for _, u := range users {
		name := strings.TrimSpace(u.DisplayName)
		if name == "" {
			name = strings.TrimSpace(u.Username)
		}
		if name != "" {
			userNames[u.ID] = name
		}
	}

	catFilter := strings.TrimSpace(category)
	if catFilter == "all" {
		catFilter = ""
	}
	out := make([]PreviewSessionDetail, 0)
	for _, sess := range all {
		if !previewInStorageProvider(sess, provider) {
			continue
		}
		var cat string
		var lastWatch int64
		if sess.Status == "active" {
			cat = "active"
			lastWatch = sessionHistoryLastWatchAt(sess, protected)
		} else if sess.Status == "cached" {
			lastWatch = sessionHistoryLastWatchAt(sess, protected)
			if lastWatch > 0 {
				cat = "history_cached"
			} else {
				cat = "normal_cached"
			}
		} else {
			continue
		}
		if catFilter != "" && cat != catFilter {
			continue
		}
		uname := "游客"
		if sess.UserID > 0 {
			if n, ok := userNames[sess.UserID]; ok {
				uname = n
			} else {
				uname = fmt.Sprintf("用户#%d", sess.UserID)
			}
		}
		fc := len(sess.Files)
		if fc == 0 && sess.PrimaryFID != "" {
			fc = 1
		}
		out = append(out, PreviewSessionDetail{
			ID:             sess.ID,
			UserID:         sess.UserID,
			Username:       uname,
			FileName:       sess.FileName,
			MediaType:      sess.MediaType,
			Status:         sess.Status,
			Category:       cat,
			TotalBytes:     sess.TotalBytes,
			FileCount:      fc,
			LastHeartbeat:  sess.LastHeartbeat,
			LastWatchAt:    lastWatch,
			CreatedAt:      sess.CreatedAt,
			QuarkTmpDirFID: sess.QuarkTmpDirFID,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if catFilter == "active" {
			if out[i].LastHeartbeat != out[j].LastHeartbeat {
				return out[i].LastHeartbeat > out[j].LastHeartbeat
			}
			return out[i].TotalBytes > out[j].TotalBytes
		}
		if out[i].TotalBytes != out[j].TotalBytes {
			return out[i].TotalBytes > out[j].TotalBytes
		}
		return out[i].LastHeartbeat > out[j].LastHeartbeat
	})
	return out, nil
}

func (s *Service) reconcileOrphanTmpDirs(ctx context.Context, force bool) {
	if s.quark == nil || s.db == nil {
		return
	}
	now := time.Now()
	s.orphanMu.Lock()
	if !force && !s.lastOrphanSweepAt.IsZero() && now.Sub(s.lastOrphanSweepAt) < 6*time.Hour {
		s.orphanMu.Unlock()
		return
	}
	s.lastOrphanSweepAt = now
	s.orphanMu.Unlock()

	tmpRootID, err := s.quark.EnsureDirPath(ctx, s.TmpRootPath(ctx))
	if err != nil {
		return
	}
	items, err := s.quark.ListFiles(ctx, tmpRootID)
	if err != nil {
		return
	}
	actives, err := s.db.ListCachedOrActivePreviews(ctx)
	if err != nil {
		return
	}
	known := make(map[string]struct{}, len(actives))
	for _, sess := range actives {
		if fid := strings.TrimSpace(sess.QuarkTmpDirFID); fid != "" {
			known[fid] = struct{}{}
		}
	}

	presentDirs := make(map[string]struct{}, len(items))
	var toDelete []string

	s.orphanMu.Lock()
	if s.orphanFirstSeen == nil {
		s.orphanFirstSeen = make(map[string]time.Time)
	}
	for _, it := range items {
		if !it.IsDir || strings.TrimSpace(it.ID) == "" {
			continue
		}
		presentDirs[it.ID] = struct{}{}
		if _, ok := known[it.ID]; ok {
			delete(s.orphanFirstSeen, it.ID)
			continue
		}
		if !it.ModTime.IsZero() {
			if now.Sub(it.ModTime) >= 2*time.Hour {
				toDelete = append(toDelete, it.ID)
			}
			continue
		}
		seenAt, ok := s.orphanFirstSeen[it.ID]
		if !ok {
			s.orphanFirstSeen[it.ID] = now
		} else if now.Sub(seenAt) >= 2*time.Hour {
			toDelete = append(toDelete, it.ID)
			delete(s.orphanFirstSeen, it.ID)
		}
	}
	for id := range s.orphanFirstSeen {
		if _, ok := presentDirs[id]; !ok {
			delete(s.orphanFirstSeen, id)
		}
	}
	s.orphanMu.Unlock()

	if len(toDelete) > 0 {
		_, ip := logger.RequestActorFromContext(ctx)
		if ip == "" {
			ip = "local"
		}
		if err := s.quark.PermanentDelete(ctx, toDelete); err != nil && s.log != nil {
			s.log.Warn("清理孤儿临时预览目录失败", "ip", ip, "count", len(toDelete), "err", err)
		} else if s.log != nil {
			s.log.Info("已清理孤儿临时预览目录", "ip", ip, "count", len(toDelete))
		}
	}
}

func (s *Service) SweepExpired(ctx context.Context) {
	if !s.sweepMu.TryLock() { return }
	defer s.sweepMu.Unlock()
	now := time.Now()
	_, _ = s.db.DowngradeStaleActivePreviews(ctx, now.Add(-15*time.Minute).Unix())

	cacheHours, maxBytes := s.cachePolicy(ctx)
	cutoff := now.Add(-time.Duration(cacheHours) * time.Hour).Unix()

	protected, err := s.db.ListRecentHistoryProtectedKeys(ctx, 0)
	if err != nil {
		if s.log != nil {
			s.log.Warn("查询观看历史时间戳失败，跳过本次临时缓存清理", "ip", "local", "err", err)
		}
		return
	}

	all, err := s.db.ListCachedOrActivePreviews(ctx)
	if err != nil {
		return
	}

	type trackedSession struct {
		sess        database.PreviewSession
		lastWatchAt int64
		dirKey      string
	}

	var retained []trackedSession
	dirBytes := make(map[string]int64)
	dirRefCount := make(map[string]int)

	for _, sess := range all {
		lastWatchAt := sessionHistoryLastWatchAt(sess, protected)
		if sess.Status == "cached" {
			tooOld := false
			if cacheHours == 0 {
				tooOld = true
			} else {
				effectiveLast := sess.LastHeartbeat
				if lastWatchAt > effectiveLast {
					effectiveLast = lastWatchAt
				}
				tooOld = effectiveLast < cutoff
			}
			if tooOld {
				if derr := s.DestroyPreview(ctx, sess.ID, 0, "", true, true); derr == nil && s.log != nil {
					s.log.Info("异步淘汰临时预览缓存", "ip", "local", "session", sess.ID, "reason", "超过保留时长", "file", sess.FileName)
				}
				continue
			}
		}
		dk := previewSessionDirKey(sess)
		dirRefCount[dk]++
		if sess.TotalBytes > dirBytes[dk] {
			dirBytes[dk] = sess.TotalBytes
		}
		retained = append(retained, trackedSession{
			sess:        sess,
			lastWatchAt: lastWatchAt,
			dirKey:      dk,
		})
	}

	var retainedBytes int64
	for _, b := range dirBytes {
		retainedBytes += b
	}

	capacityEvicted := false
	if retainedBytes > maxBytes {
		// 超出容量上限时按去重 dirKey 分组淘汰：跳过含 active 会话的目录；
		// Tier 1 无任何观看历史关联的缓存目录（按最久未心跳优先），Tier 2 有观看历史的缓存目录（按 max(心跳, 观看时间) 最久优先）。
		type evictGroup struct {
			dirKey       string
			sessions     []trackedSession
			bytes        int64
			hasActive    bool
			hasHistory   bool
			maxHeartbeat int64
			maxEffective int64
		}
		groupMap := make(map[string]*evictGroup)
		for _, item := range retained {
			g, ok := groupMap[item.dirKey]
			if !ok {
				g = &evictGroup{
					dirKey: item.dirKey,
					bytes:  dirBytes[item.dirKey],
				}
				groupMap[item.dirKey] = g
			}
			g.sessions = append(g.sessions, item)
			if item.sess.Status == "active" {
				g.hasActive = true
			}
			if item.sess.LastHeartbeat > g.maxHeartbeat {
				g.maxHeartbeat = item.sess.LastHeartbeat
			}
			eff := item.sess.LastHeartbeat
			if item.lastWatchAt > 0 {
				g.hasHistory = true
				if item.lastWatchAt > eff {
					eff = item.lastWatchAt
				}
			}
			if eff > g.maxEffective {
				g.maxEffective = eff
			}
		}

		var tier1 []*evictGroup
		var tier2 []*evictGroup
		for _, g := range groupMap {
			if g.hasActive || g.bytes <= 0 {
				continue
			}
			if !g.hasHistory {
				tier1 = append(tier1, g)
			} else {
				tier2 = append(tier2, g)
			}
		}

		sort.Slice(tier1, func(i, j int) bool {
			return tier1[i].maxHeartbeat < tier1[j].maxHeartbeat
		})
		sort.Slice(tier2, func(i, j int) bool {
			return tier2[i].maxEffective < tier2[j].maxEffective
		})

		evictGroups := append(tier1, tier2...)
		for _, g := range evictGroups {
			if retainedBytes <= maxBytes {
				break
			}
			evictedAll := true
			for _, item := range g.sessions {
				if item.sess.Status != "cached" {
					continue
				}
				if derr := s.DestroyPreview(ctx, item.sess.ID, 0, "", true, true); derr == nil {
					capacityEvicted = true
					dirRefCount[item.dirKey]--
					if s.log != nil {
						reason := "超出临时缓存容量上限"
						if g.hasHistory {
							reason = "超出临时缓存容量上限（淘汰最老历史缓存）"
						}
						s.log.Info("异步淘汰临时预览缓存", "ip", "local", "session", item.sess.ID, "reason", reason, "file", item.sess.FileName)
					}
				} else {
					evictedAll = false
				}
			}
			if evictedAll || dirRefCount[g.dirKey] <= 0 {
				retainedBytes -= g.bytes
			}
		}
	}

	s.reconcileOrphanTmpDirs(ctx, capacityEvicted)
}

func (s *Service) StartSweeper(ctx context.Context) {
	// Poll the configuration cheaply; the actual sweep only runs when due.
	// Separate workers keep cloud operations from blocking history maintenance.
	go s.runMaintenance(ctx, "preview_cleanup_interval_minutes", 2, 1440, s.SweepExpired)
	go s.runMaintenance(ctx, "history_cleanup_interval_minutes", 1440, 10080, s.sweepWatchHistory)
}

func (s *Service) runMaintenance(ctx context.Context, key string, fallback, maximum int, run func(context.Context)) {
	var last time.Time
	for ctx.Err() == nil {
		delay := 15 * time.Second
		raw, err := s.db.GetSetting(ctx, key)
		if err == nil {
			minutes, parseErr := strconv.Atoi(strings.TrimSpace(raw))
			if parseErr != nil || minutes < 1 || minutes > maximum { minutes = fallback }
			interval := time.Duration(minutes) * time.Minute
			if last.IsZero() || time.Since(last) >= interval {
				run(ctx)
				last = time.Now()
			}
			// 距离执行还很久时降低配置轮询频率，临近截止时间直接等待到期。
			poll := time.Minute + time.Duration(time.Now().UnixNano()%3000)*time.Millisecond
			delay = min(poll, time.Until(last.Add(interval)))
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (s *Service) sweepWatchHistory(ctx context.Context) {
	all, err := s.db.GetAllSettings(ctx)
	if err != nil { return }
	read := func(key string, fallback, maximum int) int {
		n, err := strconv.Atoi(strings.TrimSpace(all[key]))
		if err != nil || n < 0 || n > maximum { return fallback }
		return n
	}
	maxEntries := read("history_max_entries", 500, 100000)
	days := read("history_retention_days", 0, 3650)
	var cutoff int64
	if days > 0 { cutoff = time.Now().Add(-time.Duration(days)*24*time.Hour).Unix() }
	deleted, err := s.db.PruneWatchHistory(ctx, maxEntries, cutoff)
	if s.log != nil {
		if err != nil { s.log.Warn("观看历史自动清理失败", "err", err) 
		} else if deleted > 0 { s.log.Info("观看历史自动清理", "deleted", deleted) }
	}
}

type CollectRequest struct {
	MediaType      string   `json:"media_type"`
	Title          string   `json:"title"`
	Source         string   `json:"source"`
	SourceID       string   `json:"source_id"`
	TMDBID         int      `json:"tmdb_id"`
	EnableTracking bool     `json:"enable_tracking"`
	IncludeRegex   string   `json:"include_regex"`
	ReplacePattern string   `json:"replace_pattern"`
	ExtraFileIDs   []string `json:"extra_file_ids,omitempty"`
	ShareSubPath   string   `json:"share_sub_path,omitempty"`
}

type CollectResult struct {
	MediaItem    *database.MediaItem      `json:"media_item"`
	Subscription *database.TVSubscription `json:"subscription,omitempty"`
}

func instantMetaFromHint(titleHint string, fileNames []string, mediaType string) *scraper.ScrapedMetadata {
	title, year := scraper.ExtractTitleAndYear(titleHint, fileNames)
	if strings.TrimSpace(title) == "" {
		title = strings.TrimSpace(titleHint)
	}
	if strings.TrimSpace(title) == "" {
		title = "未命名影视"
	}
	m := &scraper.ScrapedMetadata{
		MediaType: mediaType,
		Title:     title,
	}
	if year != nil {
		m.Year = strconv.Itoa(*year)
	}
	return m
}

func (s *Service) asyncScrapeMediaItem(item database.MediaItem, titleHint string, fileNames []string, manualTMDBID int) {
	bg, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	defer s.scraper.HoldPosters()()
	meta, err := s.scraper.Scrape(bg, titleHint, fileNames, item.MediaType, manualTMDBID)
	if err != nil || meta == nil || meta.SourceID == "" {
		return
	}
	meta.Apply(&item)
	if ok, uerr := s.db.UpdateMediaMetadata(bg, &item); uerr == nil && ok {
		_ = s.db.SyncMediaPosterAndTitleToHistory(bg, item.UserID, item.ID, item.Title, item.PosterPath, true)
	}
}

func (s *Service) collectMetadata(ctx context.Context, userID int64, source, id string, tmdbID int, title string, files []string, mt string) (*scraper.ScrapedMetadata, error) {
	if source == "" && id == "" {
		return instantMetaFromHint(title, files, mt), nil
	}
	if source == "" || id == "" || tmdbID != 0 {
		return nil, domain.Errorf(domain.CodeValidation, "刮削来源与标识不匹配")
	}
	meta, err := s.scraper.ResolveSelection(ctx, userID, source, id, mt)
	if err != nil {
		return nil, domain.Errorf(domain.CodeValidation, "%s", err.Error())
	}
	return meta, nil
}

func (s *Service) CollectPreview(ctx context.Context, sessionID string, userID int64, visitorID string, req CollectRequest) (*CollectResult, error) {
	if userID <= 0 {
		return nil, domain.Errorf(domain.CodeAuthExpired, "请先登录后再收藏入库")
	}
	sess, err := s.db.GetPreviewSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if sess == nil {
		return nil, domain.Errorf(domain.CodeNotFound, "预览会话不存在")
	}
	if sess.Status != "active" {
		return nil, domain.Errorf(domain.CodeValidation, "该预览会话已处理或已销毁")
	}
	if sess.UserID > 0 && sess.UserID != userID {
		return nil, domain.Errorf(domain.CodePermissionDenied, "无权收藏他人预览会话")
	}
	if sess.UserID == 0 && sess.VisitorID != "" && visitorID != "" && sess.VisitorID != visitorID {
		return nil, domain.Errorf(domain.CodePermissionDenied, "无权收藏其他访客的预览会话")
	}

	if sess.QuarkTmpDirFID == "" {
		if owned, err := s.db.FindOwnedLibraryByFID(ctx, userID, sess.PrimaryFID); err != nil {
			return nil, err
		} else if owned != nil && sameProvider(owned.ShareURL, sess.ShareURL) {
			return &CollectResult{MediaItem: owned}, nil
		}
		return nil, domain.Errorf(domain.CodeValidation, "当前为无转存直播放模式，请从分享目录入库")
	}

	titleHint := strings.TrimSpace(req.Title)
	if titleHint == "" {
		titleHint = sess.FileName
	}
	var fileNames []string
	var videoNames []string
	for _, f := range sess.Files {
		fileNames = append(fileNames, f.FileName)
		if f.IsVideo {
			videoNames = append(videoNames, f.FileName)
		}
	}

	mediaType := req.MediaType
	if mediaType != "tv" && mediaType != "movie" {
		if (mediaType == "" || mediaType == "auto") && (sess.MediaType == "tv" || sess.MediaType == "movie") {
			mediaType = sess.MediaType
		} else {
			mediaType = inferMediaType(req.MediaType, titleHint, videoNames, len(videoNames))
		}
	}

	if req.Source != "" {
		defer s.scraper.HoldPosters()()
	}
	meta, err := s.collectMetadata(ctx, userID, req.Source, req.SourceID, req.TMDBID, titleHint, fileNames, mediaType)
	if err != nil {
		return nil, err
	}

	subType := "Movies"
	if mediaType == "tv" {
		subType = "TV"
	}
	drive, libRootFn, _, derr := s.driveForURL(sess.ShareURL)
	if derr != nil {
		return nil, derr
	}
	// 保留原夸克混淆/防和谐目录名，无混淆子目录时统一使用无语义安全目录名（不暴露明文剧名）
	folderName := SafeQuarkFolderName(req.ShareSubPath, sess.ShareURL, sess.FileName)
	targetPath := fmt.Sprintf("%s/%s/%s", libRootFn(ctx), subType, folderName)
	targetDirFID, err := drive.EnsureDirPath(ctx, targetPath)
	if err != nil {
		return nil, err
	}

	if existingSelf, _ := s.db.GetUserMediaItemByQuarkDir(ctx, userID, targetDirFID); existingSelf != nil && existingSelf.EpisodeCount > 0 {
		_ = s.db.UpdatePreviewStatus(ctx, sessionID, "promoted")
		if dirFID := strings.TrimSpace(sess.QuarkTmpDirFID); dirFID != "" {
			if used, uerr := s.db.HasOtherActiveOrCachedPreviewByDirFID(ctx, dirFID, sessionID); uerr == nil && !used {
				s.deleteCloudDirAsync(pan115.IsShareURL(sess.ShareURL), []string{dirFID}, "重复收藏复用后清理临时预览")
			}
		}
		return &CollectResult{MediaItem: existingSelf}, nil
	}

	// 若夸克目标目录已有其他用户转存过的完整视频文件，则直接复用（网盘只存一份），跳过重复移动/转存。
	reusedExistingCloud := false
	if existingFiles, _ := s.collectSavedFilesFrom(ctx, drive, targetDirFID, "", 0); len(existingFiles) > 0 {
		for _, ef := range existingFiles {
			if ef.IsVideo {
				reusedExistingCloud = true
				break
			}
		}
	}

	if !reusedExistingCloud {
		topItems, err := drive.ListFiles(ctx, sess.QuarkTmpDirFID)
		if err != nil {
			return nil, err
		}
		var moveIDs []string
		for _, it := range topItems {
			moveIDs = append(moveIDs, it.ID)
		}
		if len(moveIDs) > 0 {
			if err := drive.MoveFiles(ctx, moveIDs, targetDirFID, sess.QuarkTmpDirFID); err != nil {
				return nil, err
			}
		}

		if strings.TrimSpace(sess.ShareURL) != "" {
			if _, pwdID, stoken, items, ierr := drive.InspectShareFiles(ctx, sess.ShareURL, sess.SharePwd); ierr == nil {
				existingNames := map[string]bool{}
				for _, f := range sess.Files {
					existingNames[f.FileName] = true
				}
				existingFIDs := map[string]bool{}
				for shareFID := range sess.ShareFIDMap {
					existingFIDs[shareFID] = true
				}
				want := map[string]bool{}
				for _, id := range req.ExtraFileIDs {
					want[id] = true
				}
				var extras []quark.ShareFileItem
				for _, it := range items {
					if want[it.FID] && !existingNames[it.FileName] {
						extras = append(extras, it)
						existingNames[it.FileName] = true
						existingFIDs[it.FID] = true
					}
				}

				baseDirSet := map[string]bool{}
				var baseDirs []string
				addBaseDir := func(d string) {
					if !baseDirSet[d] {
						baseDirSet[d] = true
						baseDirs = append(baseDirs, d)
					}
				}
				for _, it := range items {
					if existingFIDs[it.FID] || (it.IsVideo && existingNames[it.FileName]) {
						addBaseDir(parentDirOfRel(it.RelPath))
					}
				}
				if subPath := strings.Trim(strings.TrimSpace(req.ShareSubPath), "/"); subPath != "" && subPath != "." {
					addBaseDir(subPath)
				}
				if len(baseDirs) == 0 {
					addBaseDir("")
				}
				for _, sub := range collectSiblingSubtitles(items, baseDirs, existingFIDs, existingNames, 12) {
					extras = append(extras, sub)
					existingNames[sub.FileName] = true
					existingFIDs[sub.FID] = true
				}
				if len(extras) > 0 {
					_, _ = drive.SaveShareFilesBySubDir(ctx, pwdID, stoken, targetDirFID, req.ShareSubPath, extras, nil, items)
				}
			}
		}
	}

	_ = s.db.UpdatePreviewStatus(ctx, sessionID, "promoted")
	if dirFID := strings.TrimSpace(sess.QuarkTmpDirFID); dirFID != "" {
		if used, uerr := s.db.HasOtherActiveOrCachedPreviewByDirFID(ctx, dirFID, sessionID); uerr == nil && !used {
			s.deleteCloudDirAsync(pan115.IsShareURL(sess.ShareURL), []string{dirFID}, "收藏后清理临时预览")
		}
	}

	item := &database.MediaItem{
		UserID:           userID,
		MetadataSource:   meta.Source,
		MetadataSourceID: meta.SourceID,
		TMDBID:           meta.TMDBID,
		MediaType:        mediaType,
		Title:            meta.Title,
		OriginalTitle:    meta.OriginalTitle,
		Year:             meta.Year,
		Overview:         meta.Overview,
		PosterPath:       meta.PosterPath,
		BackdropPath:     meta.BackdropPath,
		Rating:           meta.Rating,
		Genres:           meta.Genres,
		QuarkDirFID:      targetDirFID,
		ShareURL:         sess.ShareURL,
		SharePwd:         sess.SharePwd,
		ShareSubPath:     strings.TrimSpace(req.ShareSubPath),
	}
	itemID, err := s.db.InsertMediaItem(ctx, item)
	if err != nil {
		return nil, err
	}
	if req.Source == "" {
		go s.asyncScrapeMediaItem(*item, titleHint, fileNames, req.TMDBID)
	}

	savedAfterMove, _ := s.collectSavedFilesFrom(ctx, drive, targetDirFID, "", 0)
	relByFID := make(map[string]string, len(sess.Files))
	relByName := make(map[string]string, len(sess.Files))
	if len(savedAfterMove) == 0 {
		savedAfterMove = make([]database.SavedPreviewFile, len(sess.Files))
		copy(savedAfterMove, sess.Files)
		for i := range savedAfterMove {
			if savedAfterMove[i].ParentDirFID == "" || savedAfterMove[i].ParentDirFID == sess.QuarkTmpDirFID {
				savedAfterMove[i].ParentDirFID = targetDirFID
			}
		}
	} else {
		for _, sf := range sess.Files {
			if sf.RelPath != "" {
				if sf.FID != "" {
					relByFID[sf.FID] = sf.RelPath
				}
				if _, ok := relByName[sf.FileName]; !ok {
					relByName[sf.FileName] = sf.RelPath
				}
			}
		}
	}
	idx := 1
	var epsToSave []database.MediaEpisode
	for _, f := range savedAfterMove {
		if !f.IsVideo {
			continue
		}
		parentDirFID := targetDirFID
		cloudFolder := quark.DirOfRelPath(f.RelPath)
		parseRel := f.RelPath
		if cloudFolder == "" {
			if rel := relByFID[f.FID]; rel != "" {
				parseRel = rel
			} else if rel := relByName[f.FileName]; rel != "" {
				parseRel = rel
			}
		}
		var season, epNum int
		var epTitle string
		if mediaType == "movie" {
			season, epNum = 1, 1
			epTitle = strings.TrimSpace(strings.TrimSuffix(f.FileName, filepath.Ext(f.FileName)))
		} else {
			var isSpecial bool
			season, epNum, isSpecial = parseSeasonAndEpisode(parseRel, f.FileName)
			if isSpecial {
				epNum = 0
				epTitle = strings.TrimSpace(strings.TrimSuffix(f.FileName, filepath.Ext(f.FileName)))
			} else {
				if epNum == 0 {
					epNum = idx
				}
				idx++
				epTitle = fmt.Sprintf("第%d集", epNum)
			}
		}
		epsToSave = append(epsToSave, database.MediaEpisode{
			MediaItemID:  itemID,
			SeasonNum:    season,
			EpisodeNum:   epNum,
			Title:        epTitle,
			QuarkFID:     f.FID,
			ParentDirFID: parentDirFID,
			FolderName:   cloudFolder,
			FileName:     f.FileName,
			FileSize:     f.Size,
		})
	}
	if savedEps, berr := s.db.SaveMediaEpisodesBatch(ctx, itemID, epsToSave, false, mediaType == "tv"); berr == nil {
		item.Episodes = savedEps
	} else {
		item.Episodes = epsToSave
	}
	item.EpisodeCount = len(item.Episodes)
	s.autoBindDefaultSubtitles(ctx, userID, itemID, mediaType, item.Episodes, savedAfterMove)

	var sub *database.TVSubscription
	if mediaType == "tv" && req.EnableTracking && !pan115.IsShareURL(sess.ShareURL) {
		sub = &database.TVSubscription{
			UserID:           userID,
			MediaItemID:      itemID,
			TaskName:         meta.Title,
			ShareURL:         sess.ShareURL,
			SharePwd:         sess.SharePwd,
			ShareSubPath:     strings.TrimSpace(req.ShareSubPath),
			TargetDirFID:     targetDirFID,
			TargetPath:       targetPath,
			IncludeRegex:     strings.TrimSpace(req.IncludeRegex),
			ReplacePattern:   strings.TrimSpace(req.ReplacePattern),
			LastCheckAt:      time.Now().Unix(),
			LastEpisodeCount: item.EpisodeCount,
			LastStatus:       fmt.Sprintf("已收藏入库 %d 集，追更已开启", item.EpisodeCount),
			Enabled:          true,
		}
		_, _ = s.db.UpsertSubscription(ctx, sub)
	}
	return &CollectResult{
		MediaItem:    item,
		Subscription: sub,
	}, nil
}

type SwitchShareFileRequest struct {
	ShareFID   string `json:"share_fid"`
	FileName   string `json:"file_name"`
	ClientType string `json:"client_type"`
	UserAgent  string `json:"-"`
}

func (s *Service) SwitchShareFile(ctx context.Context, sessionID string, actorUserID int64, visitorID string, req SwitchShareFileRequest) (*PrepareResponse, error) {
	sess, err := s.db.GetPreviewSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if sess == nil || sess.Status != "active" {
		return nil, domain.Errorf(domain.CodeNotFound, "预览会话已结束，请重新打开")
	}
	if sess.UserID > 0 && sess.UserID != actorUserID {
		return nil, domain.Errorf(domain.CodePermissionDenied, "无权操作他人预览会话")
	}
	if sess.UserID == 0 && sess.VisitorID != "" && visitorID != "" && sess.VisitorID != visitorID && actorUserID == 0 {
		return nil, domain.Errorf(domain.CodePermissionDenied, "无权操作其他访客的预览会话")
	}

	unlock := s.lockShareTransfer(sess.ShareURL, sess.SharePwdID)
	defer unlock()
	sess, err = s.db.GetPreviewSession(ctx, sessionID)
	if err != nil { return nil, err }
	if sess == nil || sess.Status != "active" {
		return nil, domain.Errorf(domain.CodeNotFound, "预览会话已结束，请重新打开")
	}
	if err := ctx.Err(); err != nil { return nil, err }
	if hit, ok := sess.ShareFIDMap[req.ShareFID]; ok && hit.FID != "" && hit.IsVideo {
		playResp, err := s.play.ResolvePlayWithHint(ctx, hit.FID, req.ClientType, req.UserAgent, hit.FileName, hit.Size)
		if err == nil {
			_ = s.db.TouchPreviewHeartbeat(ctx, sessionID)
			sess.PrimaryFID = hit.FID
			_ = s.db.UpdatePreviewFiles(ctx, sessionID, sess.Files, hit.FID)
			return &PrepareResponse{Session: sess, Play: playResp, Subtitles: s.buildCloudSubtitles(ctx, sess.Files)}, nil
		}
		if sess.QuarkTmpDirFID == "" || !s.confirmedMissing(ctx, sess.ShareURL, hit.FID) { return nil, err }
	}

	drive, _, tmpRootFn, derr := s.driveForURL(sess.ShareURL)
	if derr != nil {
		return nil, derr
	}
	_, pwdID, stoken, items, err := drive.InspectShareFiles(ctx, sess.ShareURL, sess.SharePwd)
	if err != nil {
		return nil, err
	}
	var target *quark.ShareFileItem
	for i := range items {
		if items[i].FID == req.ShareFID {
			target = &items[i]
			break
		}
	}
	if target == nil {
		return nil, domain.Errorf(domain.CodeNotFound, "未在分享目录中找到该剧集文件")
	}

	if sess.QuarkTmpDirFID != "" {
		candidates, err := s.reusableCandidates(ctx, PrepareRequest{ShareURL: sess.ShareURL, UserID: sess.UserID}, pwdID)
		if err != nil { return nil, err }
		for _, candidate := range candidates {
			if candidate.Status == "promoted" || candidate.QuarkTmpDirFID != sess.QuarkTmpDirFID || !sameProvider(candidate.ShareURL, sess.ShareURL) { continue }
			hit, ok := exactPreviewHit(candidate, *target)
			if !ok { continue }
			play, err := s.play.ResolvePlayWithHint(ctx, hit.FID, req.ClientType, req.UserAgent, hit.FileName, hit.Size)
			if err != nil {
				if s.confirmedMissing(ctx, sess.ShareURL, hit.FID) { continue }
				return nil, err
			}
			sess.Files, sess.ShareFIDMap, sess.TotalBytes, sess.PrimaryFID = candidate.Files, candidate.ShareFIDMap, candidate.TotalBytes, hit.FID
			if err := s.db.UpdatePreviewFiles(ctx, sess.ID, sess.Files, hit.FID); err != nil { return nil, err }
			if err := s.db.UpdatePreviewCacheMeta(ctx, sess.ID, sess.TotalBytes, sess.ShareFIDMap, sess.QuarkTmpDirFID); err != nil { return nil, err }
			return &PrepareResponse{Session: sess, Play: play, Subtitles: s.buildCloudSubtitles(ctx, sess.Files)}, nil
		}
	} else {
		// Never save into a borrowed library directory or the cloud root.
		root, err := drive.EnsureDirPath(ctx, tmpRootFn(ctx))
		if err != nil { return nil, err }
		dir, err := drive.CreateFolder(ctx, root, sess.ID)
		if err != nil { return nil, err }
		sess.QuarkTmpDirFID = dir.ID
		sess.Files = nil
		sess.ShareFIDMap = nil
		sess.TotalBytes = 0
		if err := s.db.UpdatePreviewCacheMeta(ctx, sess.ID, 0, nil, dir.ID); err != nil { return nil, err }
		if err := s.db.UpdatePreviewFiles(ctx, sess.ID, nil, ""); err != nil { return nil, err }
	}
	topFIDs, err := drive.SaveShareFiles(ctx, pwdID, stoken, sess.QuarkTmpDirFID, []quark.ShareFileItem{*target})
	if err != nil {
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "23004") || strings.Contains(msg, "不存在") || strings.Contains(msg, "not found") {
			if rootID, rerr := drive.EnsureDirPath(ctx, tmpRootFn(ctx)); rerr == nil {
				if newDir, cerr := drive.CreateFolder(ctx, rootID, sess.ID); cerr == nil {
					sess.QuarkTmpDirFID = newDir.ID
					topFIDs, err = drive.SaveShareFiles(ctx, pwdID, stoken, sess.QuarkTmpDirFID, []quark.ShareFileItem{*target})
				}
			}
		}
		if err != nil {
			return nil, err
		}
	}

	var saved database.SavedPreviewFile
	if len(topFIDs) == 1 && !target.IsDir {
		saved = database.SavedPreviewFile{
			FID:      topFIDs[0],
			FileName: target.FileName,
			Size:     target.Size,
			IsVideo:  true,
		}
	} else {
		allNow, lerr := s.collectSavedFilesFrom(ctx, drive, sess.QuarkTmpDirFID, "", 0)
		if lerr != nil {
			return nil, lerr
		}
		found := false
		for _, f := range allNow {
			if f.FileName == target.FileName {
				saved = f
				found = true
				break
			}
		}
		if !found {
			return nil, domain.Errorf(domain.CodeNotFound, "切换剧集后未找到新文件")
		}
	}

	sess.Files = append(sess.Files, saved)
	sess.PrimaryFID = saved.FID
	if sess.ShareFIDMap == nil {
		sess.ShareFIDMap = map[string]database.SavedPreviewFile{}
	}
	sess.ShareFIDMap[req.ShareFID] = saved
	var tb int64
	for _, f := range sess.Files {
		tb += f.Size
	}
	sess.TotalBytes = tb
	_ = s.db.UpdatePreviewFiles(ctx, sess.ID, sess.Files, saved.FID)
	_ = s.db.UpdatePreviewCacheMeta(ctx, sess.ID, tb, sess.ShareFIDMap, sess.QuarkTmpDirFID)

	playResp, err := s.play.ResolvePlayWithHint(ctx, saved.FID, req.ClientType, req.UserAgent, saved.FileName, saved.Size)
	if err != nil {
		return nil, err
	}
	return &PrepareResponse{
		Session:   sess,
		Play:      playResp,
		Subtitles: s.buildCloudSubtitles(ctx, sess.Files),
	}, nil
}

func (s *Service) FetchShareSubtitle(ctx context.Context, sessionID string, actorUserID int64, visitorID, shareFID string) (*CloudSubtitle, error) {
	sess, err := s.db.GetPreviewSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if sess == nil || sess.Status != "active" {
		return nil, domain.Errorf(domain.CodeNotFound, "预览会话已失效")
	}
	if sess.UserID > 0 && sess.UserID != actorUserID {
		return nil, domain.Errorf(domain.CodePermissionDenied, "无权操作他人预览会话")
	}

	drive, _, _, derr := s.driveForURL(sess.ShareURL)
	if derr != nil {
		return nil, derr
	}
	_, pwdID, stoken, items, err := drive.InspectShareFiles(ctx, sess.ShareURL, sess.SharePwd)
	if err != nil {
		return nil, err
	}
	var target *quark.ShareFileItem
	for i := range items {
		if items[i].FID == shareFID {
			target = &items[i]
			break
		}
	}
	if target == nil {
		return nil, domain.Errorf(domain.CodeNotFound, "未找到该字幕文件")
	}
	for _, f := range sess.Files {
		if f.FileName == target.FileName {
			return &CloudSubtitle{
				FID:      f.FID,
				FileName: f.FileName,
				URL:      s.play.SignSubtitleURL(ctx, f.FID),
			}, nil
		}
	}

	topFIDs, err := drive.SaveShareFiles(ctx, pwdID, stoken, sess.QuarkTmpDirFID, []quark.ShareFileItem{*target})
	if err != nil {
		return nil, err
	}
	saved := database.SavedPreviewFile{
		FID:        "",
		FileName:   target.FileName,
		Size:       target.Size,
		IsSubtitle: true,
	}
	if len(topFIDs) > 0 {
		saved.FID = topFIDs[0]
	} else {
		allNow, lerr := s.collectSavedFilesFrom(ctx, drive, sess.QuarkTmpDirFID, "", 0)
		if lerr != nil {
			return nil, lerr
		}
		for _, f := range allNow {
			if f.FileName == target.FileName {
				saved = f
				saved.IsSubtitle = true
				break
			}
		}
		if saved.FID == "" {
			return nil, domain.Errorf(domain.CodeDriverError, "转存字幕文件失败")
		}
	}
	sess.Files = append(sess.Files, saved)
	_ = s.db.UpdatePreviewFiles(ctx, sess.ID, sess.Files, sess.PrimaryFID)

	return &CloudSubtitle{
		FID:      saved.FID,
		FileName: saved.FileName,
		URL:      s.play.SignSubtitleURL(ctx, saved.FID),
	}, nil
}

func (s *Service) ListDirSubtitles(ctx context.Context, dirFID string) []CloudSubtitle {
	cleanID := strings.TrimSpace(dirFID)
	if cleanID == "" {
		return nil
	}
	now := time.Now()
	s.dirSubMu.RLock()
	if cached, ok := s.dirSubCache[cleanID]; ok && now.Before(cached.expiresAt) {
		s.dirSubMu.RUnlock()
		return cached.subs
	}
	s.dirSubMu.RUnlock()

	subCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var lister fileLister = s.quark
	if pan115.LooksLikeFileID(cleanID) && s.pan115 != nil && s.pan115.HasCookie() {
		lister = s.pan115
	}
	files, err := s.collectSavedFilesFrom(subCtx, lister, cleanID, "", 0)
	if err != nil {
		return nil
	}
	subs := s.buildCloudSubtitles(subCtx, files)
	s.dirSubMu.Lock()
	if s.dirSubCache == nil {
		s.dirSubCache = make(map[string]cachedDirSubtitles)
	}
	s.dirSubCache[cleanID] = cachedDirSubtitles{
		subs:      subs,
		expiresAt: time.Now().Add(5 * time.Minute),
	}
	s.dirSubMu.Unlock()
	return subs
}

type CollectShareRequest struct {
	ShareURL       string   `json:"share_url"`
	SharePwd       string   `json:"share_pwd"`
	FileIDs        []string `json:"file_ids"`
	Title          string   `json:"title"`
	MediaType      string   `json:"media_type"`
	Source         string   `json:"source"`
	SourceID       string   `json:"source_id"`
	TMDBID         int      `json:"tmdb_id"`
	EnableTracking bool     `json:"enable_tracking"`
	ShareSubPath   string   `json:"share_sub_path,omitempty"`
}

func (s *Service) CollectShareFiles(ctx context.Context, userID int64, req CollectShareRequest) (*CollectResult, error) {
	if userID <= 0 {
		return nil, domain.Errorf(domain.CodeAuthExpired, "请先登录后再收藏入库")
	}
	drive, libRootFn, _, err := s.driveForURL(req.ShareURL)
	if err != nil {
		return nil, err
	}
	title, pwdID, stoken, items, err := drive.InspectShareFiles(ctx, req.ShareURL, req.SharePwd)
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, id := range req.FileIDs {
		want[id] = true
	}
	var chosen []quark.ShareFileItem
	for _, it := range items {
		if len(want) == 0 {
			if it.IsVideo || it.IsSubtitle {
				chosen = append(chosen, it)
			}
		} else if want[it.FID] {
			chosen = append(chosen, it)
		}
	}
	if len(chosen) == 0 {
		return nil, domain.Errorf(domain.CodeNotFound, "选定文件夹内未找到可收藏的视频文件")
	}

	videoCount := 0
	var fileNames []string
	for _, it := range chosen {
		if it.IsVideo {
			videoCount++
			fileNames = append(fileNames, it.FileName)
		}
	}
	titleHint := strings.TrimSpace(req.Title)
	if titleHint == "" {
		titleHint = strings.TrimSpace(title)
	}
	mediaType := inferMediaType(req.MediaType, titleHint, fileNames, videoCount)
	if req.Source != "" {
		defer s.scraper.HoldPosters()()
	}
	meta, err := s.collectMetadata(ctx, userID, req.Source, req.SourceID, req.TMDBID, titleHint, fileNames, mediaType)
	if err != nil {
		return nil, err
	}

	subType := "Movies"
	if mediaType == "tv" {
		subType = "TV"
	}
	// 保留原夸克混淆/防和谐目录名，无混淆子目录时统一使用无语义安全目录名（不暴露明文剧名）
	folderName := SafeQuarkFolderName(req.ShareSubPath, req.ShareURL, title)
	targetPath := fmt.Sprintf("%s/%s/%s", libRootFn(ctx), subType, folderName)
	targetDirFID, err := drive.EnsureDirPath(ctx, targetPath)
	if err != nil {
		return nil, err
	}

	if existingSelf, _ := s.db.GetUserMediaItemByQuarkDir(ctx, userID, targetDirFID); existingSelf != nil && existingSelf.EpisodeCount > 0 {
		return &CollectResult{MediaItem: existingSelf}, nil
	}

	reusedExistingCloud := false
	savedAfter, err := s.collectSavedFilesFrom(ctx, drive, targetDirFID, "", 0)
	if err == nil {
		for _, ef := range savedAfter {
			if ef.IsVideo {
				reusedExistingCloud = true
				break
			}
		}
	}
	if !reusedExistingCloud {
		if _, err := drive.SaveShareFilesBySubDir(ctx, pwdID, stoken, targetDirFID, req.ShareSubPath, chosen, nil, items); err != nil {
			return nil, err
		}
		savedAfter, err = s.collectSavedFilesFrom(ctx, drive, targetDirFID, "", 0)
		if err != nil {
			return nil, err
		}
	}
	shareRelBySizeKey := make(map[string]string, len(chosen))
	shareRelByName := make(map[string]string, len(chosen))
	for _, it := range chosen {
		if it.RelPath != "" {
			sk := fmt.Sprintf("%s|%d", it.FileName, it.Size)
			if _, ok := shareRelBySizeKey[sk]; !ok {
				shareRelBySizeKey[sk] = it.RelPath
			}
			if _, ok := shareRelByName[it.FileName]; !ok {
				shareRelByName[it.FileName] = it.RelPath
			}
		}
	}

	item := &database.MediaItem{
		UserID:           userID,
		MetadataSource:   meta.Source,
		MetadataSourceID: meta.SourceID,
		TMDBID:           meta.TMDBID,
		MediaType:        mediaType,
		Title:            meta.Title,
		OriginalTitle:    meta.OriginalTitle,
		Year:             meta.Year,
		Overview:         meta.Overview,
		PosterPath:       meta.PosterPath,
		BackdropPath:     meta.BackdropPath,
		Rating:           meta.Rating,
		Genres:           meta.Genres,
		QuarkDirFID:      targetDirFID,
		ShareURL:         req.ShareURL,
		SharePwd:         req.SharePwd,
		ShareSubPath:     strings.TrimSpace(req.ShareSubPath),
	}
	itemID, err := s.db.InsertMediaItem(ctx, item)
	if err != nil {
		return nil, err
	}
	if req.Source == "" {
		go s.asyncScrapeMediaItem(*item, titleHint, fileNames, req.TMDBID)
	}

	idx := 1
	var epsToSave []database.MediaEpisode
	for _, f := range savedAfter {
		if !f.IsVideo {
			continue
		}
		parentDirFID := targetDirFID
		cloudFolder := quark.DirOfRelPath(f.RelPath)
		parseRel := f.RelPath
		if cloudFolder == "" {
			sk := fmt.Sprintf("%s|%d", f.FileName, f.Size)
			if rel := shareRelBySizeKey[sk]; rel != "" {
				parseRel = rel
			} else if rel := shareRelByName[f.FileName]; rel != "" {
				parseRel = rel
			}
		}
		var season, epNum int
		var epTitle string
		if mediaType == "movie" {
			season, epNum = 1, 1
			epTitle = strings.TrimSpace(strings.TrimSuffix(f.FileName, filepath.Ext(f.FileName)))
		} else {
			var isSpecial bool
			season, epNum, isSpecial = parseSeasonAndEpisode(parseRel, f.FileName)
			if isSpecial {
				epNum = 0
				epTitle = strings.TrimSpace(strings.TrimSuffix(f.FileName, filepath.Ext(f.FileName)))
			} else {
				if epNum == 0 {
					epNum = idx
				}
				idx++
				epTitle = fmt.Sprintf("第%d集", epNum)
			}
		}
		epsToSave = append(epsToSave, database.MediaEpisode{
			MediaItemID:  itemID,
			SeasonNum:    season,
			EpisodeNum:   epNum,
			Title:        epTitle,
			QuarkFID:     f.FID,
			ParentDirFID: parentDirFID,
			FolderName:   cloudFolder,
			FileName:     f.FileName,
			FileSize:     f.Size,
		})
	}
	if savedEps, berr := s.db.SaveMediaEpisodesBatch(ctx, itemID, epsToSave, false, mediaType == "tv"); berr == nil {
		item.Episodes = savedEps
	} else {
		item.Episodes = epsToSave
	}
	item.EpisodeCount = len(item.Episodes)
	s.autoBindDefaultSubtitles(ctx, userID, itemID, mediaType, item.Episodes, savedAfter)

	var sub *database.TVSubscription
	if mediaType == "tv" && req.EnableTracking && !pan115.IsShareURL(req.ShareURL) {
		sub = &database.TVSubscription{
			UserID:           userID,
			MediaItemID:      itemID,
			TaskName:         meta.Title,
			ShareURL:         req.ShareURL,
			SharePwd:         req.SharePwd,
			ShareSubPath:     strings.TrimSpace(req.ShareSubPath),
			TargetDirFID:     targetDirFID,
			TargetPath:       targetPath,
			LastEpisodeCount: item.EpisodeCount,
			LastStatus:       "已通过子文件夹收藏自动创建",
			Enabled:          true,
		}
		_, _ = s.db.UpsertSubscription(ctx, sub)
	}
	return &CollectResult{
		MediaItem:    item,
		Subscription: sub,
	}, nil
}

func isAlphaNumASCII(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
}

func containsLangToken(low, tok string) bool {
	start := 0
	for {
		idx := strings.Index(low[start:], tok)
		if idx < 0 {
			return false
		}
		pos := start + idx
		leftOK := pos == 0 || !isAlphaNumASCII(low[pos-1])
		rightPos := pos + len(tok)
		rightOK := rightPos >= len(low) || !isAlphaNumASCII(low[rightPos])
		if leftOK && rightOK {
			return true
		}
		start = pos + len(tok)
	}
}

// scoreSubtitleFile 按「简英/双语 > 简中 > 繁中 > .ass/.ssa > .srt」计算默认外挂字幕优先级。
func scoreSubtitleFile(name string) int {
	low := strings.ToLower(name)
	score := 0
	switch {
	case strings.Contains(low, "简英") || strings.Contains(low, "中英") || strings.Contains(low, "双语") ||
		strings.Contains(low, "chs&eng") || strings.Contains(low, "chs.eng") || strings.Contains(low, "chs_eng") ||
		strings.Contains(low, "sc&en") || strings.Contains(low, "sc.en") || strings.Contains(low, "sc_en") ||
		strings.Contains(low, "gb&en") || strings.Contains(low, "bilingual"):
		score += 1000
	case strings.Contains(low, "简中") || strings.Contains(low, "简体") || strings.Contains(low, "chs") ||
		strings.Contains(low, "zh-cn") || strings.Contains(low, "zh_cn") || strings.Contains(low, "zh-hans") ||
		strings.Contains(low, "hans") || containsLangToken(low, "sc") || containsLangToken(low, "gb"):
		score += 700
	case strings.Contains(low, "繁中") || strings.Contains(low, "繁体") || strings.Contains(low, "cht") ||
		strings.Contains(low, "zh-tw") || strings.Contains(low, "zh_tw") || strings.Contains(low, "zh-hk") ||
		strings.Contains(low, "zh_hk") || strings.Contains(low, "zh-hant") || strings.Contains(low, "hant") ||
		strings.Contains(low, "big5") || containsLangToken(low, "tc"):
		score += 400
	}
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(name))) {
	case ".ass", ".ssa":
		score += 50
	case ".srt":
		score += 20
	case ".vtt":
		score += 10
	}
	return score
}

func matchEpisodeSubtitle(ep database.MediaEpisode, sub database.SavedPreviewFile) (matched bool, stemMatched bool) {
	epStem := strings.ToLower(strings.TrimSuffix(ep.FileName, filepath.Ext(ep.FileName)))
	subStem := strings.ToLower(strings.TrimSuffix(sub.FileName, filepath.Ext(sub.FileName)))
	if epStem != "" && subStem != "" {
		if subStem == epStem ||
			strings.HasPrefix(subStem, epStem+".") ||
			strings.HasPrefix(subStem, epStem+"_") ||
			strings.HasPrefix(subStem, epStem+"-") ||
			strings.HasPrefix(subStem, epStem+" ") ||
			strings.HasPrefix(subStem, epStem+"[") {
			return true, true
		}
	}
	subSeason, subEp := scraper.ParseEpisodeNumbers(sub.FileName)
	if ep.EpisodeNum > 0 && subEp == ep.EpisodeNum && (subSeason == 0 || ep.SeasonNum == 0 || subSeason == ep.SeasonNum) {
		return true, false
	}
	return false, false
}

func (s *Service) autoBindDefaultSubtitles(ctx context.Context, userID, itemID int64, mediaType string, episodes []database.MediaEpisode, savedFiles []database.SavedPreviewFile) {
	if s.db == nil || userID <= 0 || itemID <= 0 || len(episodes) == 0 {
		return
	}
	var subs []database.SavedPreviewFile
	for _, f := range savedFiles {
		if f.IsSubtitle || quark.IsSubtitleFilename(f.FileName) {
			subs = append(subs, f)
		}
	}
	if len(subs) == 0 {
		return
	}

	mediaKey := fmt.Sprintf("lib:%d", itemID)
	if mediaType == "movie" || len(episodes) == 1 {
		best := subs[0]
		bestScore := -1
		for _, sub := range subs {
			sc := scoreSubtitleFile(sub.FileName)
			if _, stemOK := matchEpisodeSubtitle(episodes[0], sub); stemOK {
				sc += 5
			}
			if sc > bestScore {
				bestScore = sc
				best = sub
			}
		}
		_ = s.db.UpsertSubtitleBinding(ctx, &database.SubtitleBinding{
			UserID:       userID,
			MediaKey:     mediaKey,
			VideoFID:     episodes[0].QuarkFID,
			SubtitleFID:  best.FID,
			SubtitleName: best.FileName,
			Source:       "quark",
		})
		_ = s.db.UpsertSubtitleBinding(ctx, &database.SubtitleBinding{
			UserID:       userID,
			MediaKey:     mediaKey,
			VideoFID:     "",
			SubtitleFID:  best.FID,
			SubtitleName: best.FileName,
			Source:       "quark",
		})
		return
	}

	for _, ep := range episodes {
		var best *database.SavedPreviewFile
		bestScore := -1
		for i := range subs {
			matched, stemOK := matchEpisodeSubtitle(ep, subs[i])
			if !matched {
				continue
			}
			sc := scoreSubtitleFile(subs[i].FileName)
			if stemOK {
				sc += 5
			}
			if sc > bestScore {
				bestScore = sc
				best = &subs[i]
			}
		}
		if best != nil {
			_ = s.db.UpsertSubtitleBinding(ctx, &database.SubtitleBinding{
				UserID:       userID,
				MediaKey:     mediaKey,
				VideoFID:     ep.QuarkFID,
				SubtitleFID:  best.FID,
				SubtitleName: best.FileName,
				Source:       "quark",
			})
		}
	}
}
