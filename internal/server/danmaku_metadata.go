package server

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"mooncast/internal/danmaku"
)

func (h *Handler) enrichDanmaku(r *http.Request, req *danmaku.MatchRequest) {
	claims := GetClaims(r.Context())
	if claims == nil || claims.UserID <= 0 || h.db == nil {
		return
	}
	req.Viewer = claims.UserID
	var id int64
	for _, prefix := range []string{"lib:", "library:"} {
		if key, ok := strings.CutPrefix(req.MediaKey, prefix); ok {
			id, _ = strconv.ParseInt(key, 10, 64)
			if id <= 0 {
				return
			}
		}
	}
	m, season, episode := h.db.DanmakuMetadata(r.Context(), claims.UserID, id, req.Title, req.FileName)
	if m == nil {
		return
	}
	req.LibraryIdentity = fmt.Sprintf("%d/%d/%d/%d/%s/%s", claims.UserID, m.ID, m.MetadataRevision, m.TMDBID, m.MetadataSource, m.MetadataSourceID)
	req.OriginalTitle = m.OriginalTitle
	if m.TMDBID > 0 {
		req.TMDBID = m.TMDBID
	}
	if req.Title == "" {
		req.Title = m.Title
	}
	if req.Season == 0 {
		req.Season = season
	}
	if req.Episode == 0 {
		req.Episode = episode
	}
	if req.MediaType == "" {
		req.MediaType = m.MediaType
	}
	if req.MediaType == "tv" {
		switch {
		case strings.Contains(m.Genres, "动画"), strings.Contains(m.Genres, "动漫"), strings.Contains(m.Genres, "Animation"):
			req.MediaType = "anime"
		case strings.Contains(m.Genres, "综艺"), strings.Contains(m.Genres, "真人秀"):
			req.MediaType = "variety"
		}
	}
	// 多季剧的首播年份可能远早于当前季，不能拿它否定后续季。
	pq := danmaku.ParseMatchQuery(*req)
	if pq.Year == 0 && pq.Season < 2 && len(m.Year) >= 4 {
		req.Year, _ = strconv.Atoi(m.Year[:4])
	}
}
