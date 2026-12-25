package lifecycle

import (
	"context"
	"fmt"
	"hash/fnv"
	"strings"
	"time"

	"github.com/google/uuid"
	"mooncast/internal/database"
	"mooncast/internal/domain"
	"mooncast/internal/pan115"
	"mooncast/internal/quark"
)

// Serialize overlapping requests by provider and share, with bounded memory.
func (s *Service) lockShareTransfer(shareURL, shareID string) func() {
	h := fnv.New32a()
	provider := "quark"
	if pan115.IsShareURL(shareURL) { provider = "115" }
	_, _ = h.Write([]byte(provider + ":" + shareID))
	mu := &s.transferLocks[h.Sum32()%uint32(len(s.transferLocks))]
	mu.Lock()
	return mu.Unlock
}

func sameProvider(a, b string) bool { return pan115.IsShareURL(a) == pan115.IsShareURL(b) }

func (s *Service) reusableCandidates(ctx context.Context, req PrepareRequest, pwdID string) ([]database.PreviewSession, error) {
	hours, _ := s.cachePolicy(ctx)
	now := time.Now()
	return s.db.PreviewReuseCandidates(ctx, pwdID, req.UserID, now.Add(-15*time.Minute).Unix(),
		now.Add(-time.Duration(hours)*time.Hour).Unix(), hours > 0)
}

func exactPreviewHit(sess database.PreviewSession, item quark.ShareFileItem) (database.SavedPreviewFile, bool) {
	hit, ok := sess.ShareFIDMap[item.FID]
	return hit, ok && hit.FID != "" && hit.IsVideo && item.IsVideo &&
		hit.FileName == item.FileName && (item.Size <= 0 || hit.Size == item.Size)
}

// Only confirmed absence of the cloud file permits another transfer.
func (s *Service) confirmedMissing(ctx context.Context, shareURL, fid string) bool {
	var err error
	if pan115.IsShareURL(shareURL) {
		_, err = s.pan115.GetFileInfo(ctx, fid)
	} else {
		_, err = s.quark.GetFileInfo(ctx, fid)
	}
	if ae, ok := domain.AsAppError(err); ok && ae.Code == domain.CodeNotFound { return true }
	return !pan115.IsShareURL(shareURL) && err != nil && strings.Contains(err.Error(), "23004")
}

func (s *Service) reusePreview(ctx context.Context, req PrepareRequest, pwdID string, primary quark.ShareFileItem, chosen []quark.ShareFileItem) (*PrepareResponse, error) {
	candidates, err := s.reusableCandidates(ctx, req, pwdID)
	if err != nil { return nil, err }
	for _, cached := range candidates {
		if !sameProvider(cached.ShareURL, req.ShareURL) { continue }
		hit, ok := exactPreviewHit(cached, primary)
		if !ok { continue }
		allVideos := true
		for _, item := range chosen {
			if item.IsVideo {
				if _, ok := exactPreviewHit(cached, item); !ok { allVideos = false; break }
			}
		}
		if !allVideos { continue }
		borrowed := cached.Status == "promoted"
		if borrowed {
			owned, err := s.db.FindOwnedLibraryByFID(ctx, req.UserID, hit.FID)
			if err != nil { return nil, err }
			if owned == nil || !sameProvider(owned.ShareURL, req.ShareURL) { continue }
			for _, item := range chosen {
				if item.IsVideo && item.FID != primary.FID { allVideos = false }
			}
			if !allVideos { continue }
		} else if cached.QuarkTmpDirFID == "" {
			if cached.UserID != req.UserID || (req.UserID == 0 && cached.VisitorID != req.VisitorID) { continue }
		}
		play, err := s.play.ResolvePlayWithHint(ctx, hit.FID, req.ClientType, req.UserAgent, hit.FileName, hit.Size)
		if err != nil {
			if cached.QuarkTmpDirFID == "" && !borrowed { return nil, err }
			if !s.confirmedMissing(ctx, req.ShareURL, hit.FID) {
				return nil, fmt.Errorf("已有缓存文件，获取播放地址失败，请重试: %w", err)
			}
			continue
		}
		now := time.Now().Unix()
		next := cached
		next.ID = uuid.NewString()
		next.UserID, next.VisitorID = req.UserID, req.VisitorID
		next.ShareURL, next.SharePwd, next.SharePwdID = req.ShareURL, req.SharePwd, pwdID
		next.PrimaryFID = hit.FID
		next.Status, next.LastHeartbeat, next.CreatedAt = "active", now, now
		if borrowed {
			// Borrow only files that are still in the owned library.
			// Never attach the permanent directory to a temporary session.
			next.QuarkTmpDirFID = ""
			next.TotalBytes = 0
			next.Files = []database.SavedPreviewFile{hit}
			next.ShareFIDMap = map[string]database.SavedPreviewFile{primary.FID: hit}
		}
		if err := s.db.CreatePreviewSession(ctx, &next); err != nil { return nil, err }
		return &PrepareResponse{Session: &next, Play: play, Subtitles: s.buildCloudSubtitles(ctx, next.Files)}, nil
	}
	return nil, nil
}
