package server

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"mooncast/internal/danmaku"
	"mooncast/internal/database"
)

// parseDanmuSourceModes 解析持久化的弹幕源直连/代理策略 JSON（损坏时回退空映射，即全部走代理）。
func parseDanmuSourceModes(raw string) map[string]string {
	out := map[string]string{}
	if strings.TrimSpace(raw) == "" {
		return out
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return map[string]string{}
	}
	return out
}

// danmakuSourceModesForResponse 返回全部弹幕源的完整直连/代理映射，供设置页渲染开关。
func danmakuSourceModesForResponse(svc *danmaku.Service, stored map[string]string) map[string]string {
	if svc != nil {
		return svc.SourceModes()
	}
	out := make(map[string]string, len(danmaku.SourceCatalog()))
	for _, info := range danmaku.SourceCatalog() {
		mode := danmaku.NormalizeSourceMode(stored[info.ID])
		out[info.ID] = mode
	}
	return out
}

// testDanmakuSources 一键测试各弹幕源当前直连/代理策略下的实时连通性。
func (h *Handler) testDanmakuSources(w http.ResponseWriter, r *http.Request) {
	svc := h.danmakuService()
	if svc == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "弹幕服务未初始化")
		return
	}
	var body struct {
		Sources []string `json:"sources"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	start := time.Now()
	results := svc.TestSources(r.Context(), body.Sources)
	writeJSON(w, http.StatusOK, map[string]any{
		"results":    results,
		"elapsed_ms": time.Since(start).Milliseconds(),
	})
}

func (h *Handler) danmakuService() *danmaku.Service {
	if h.danmaku != nil {
		return h.danmaku
	}
	return nil
}

// refreshDanmakuTMDBConfig 在 TMDB 设置变更后同步标题桥使用的 TMDB 配置。
func (h *Handler) refreshDanmakuTMDBConfig(ctx context.Context) {
	if h.danmaku == nil || h.db == nil {
		return
	}
	all, err := h.db.GetAllSettings(ctx)
	if err != nil {
		return
	}
	h.danmaku.SetTMDBConfig(danmaku.TMDBConfigFromSettings(all))
}

// writeCompactJSON 对大体积弹幕响应按需启用 gzip，节省 70%+ 带宽，四端原生 HTTP 客户端透明解压。
func writeCompactJSON(w http.ResponseWriter, r *http.Request, status int, data any) {
	payload, err := json.Marshal(map[string]any{
		"code": 0,
		"data": data,
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", "序列化弹幕响应失败")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if len(payload) > 2048 && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Add("Vary", "Accept-Encoding")
		w.WriteHeader(status)
		gz := gzip.NewWriter(w)
		_, _ = gz.Write(payload)
		_ = gz.Close()
		return
	}
	w.WriteHeader(status)
	_, _ = w.Write(payload)
}

func (h *Handler) getDanmakuPrefs(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	if claims == nil || claims.UserID <= 0 {
		writeJSON(w, http.StatusOK, database.DefaultDanmakuPrefs())
		return
	}
	prefs, err := h.db.GetUserDanmakuPrefs(r.Context(), claims.UserID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", "读取弹幕偏好失败")
		return
	}
	writeJSON(w, http.StatusOK, prefs)
}

func (h *Handler) updateDanmakuPrefs(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	if claims == nil || claims.UserID <= 0 {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "请先登录后保存弹幕偏好")
		return
	}
	// 先读取现有配置以支持部分字段更新（例如仅切换 enabled）
	cur, err := h.db.GetUserDanmakuPrefs(r.Context(), claims.UserID)
	if err != nil {
		cur = database.DefaultDanmakuPrefs()
	}
	var req struct {
		Enabled   *bool    `json:"enabled"`
		FontScale *float64 `json:"font_scale"`
		Speed     *float64 `json:"speed"`
		Opacity   *float64 `json:"opacity"`
		Area      *float64 `json:"area"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return
	}
	if req.Enabled != nil {
		cur.Enabled = *req.Enabled
	}
	if req.FontScale != nil {
		cur.FontScale = *req.FontScale
	}
	if req.Speed != nil {
		cur.Speed = *req.Speed
	}
	if req.Opacity != nil {
		cur.Opacity = *req.Opacity
	}
	if req.Area != nil {
		cur.Area = *req.Area
	}
	saved, err := h.db.UpsertUserDanmakuPrefs(r.Context(), claims.UserID, cur)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", "保存弹幕偏好失败")
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (h *Handler) matchDanmaku(w http.ResponseWriter, r *http.Request) {
	if !h.danmakuEnabled(r) {
		writeJSONError(w, http.StatusServiceUnavailable, "disabled", "弹幕已关闭")
		return
	}
	svc := h.danmakuService()
	if svc == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "弹幕服务未初始化")
		return
	}
	q := r.URL.Query()
	year, _ := strconv.Atoi(strings.TrimSpace(q.Get("year")))
	season, _ := strconv.Atoi(strings.TrimSpace(q.Get("season")))
	episode, _ := strconv.Atoi(strings.TrimSpace(q.Get("episode")))
	durationSec, _ := strconv.ParseFloat(strings.TrimSpace(q.Get("duration_sec")), 64)
	mediaKey := strings.TrimSpace(q.Get("media_key"))
	force := q.Get("force") == "1" || strings.EqualFold(q.Get("force"), "true")

	req := danmaku.MatchRequest{
		Title:       strings.TrimSpace(q.Get("title")),
		FileName:    strings.TrimSpace(q.Get("file_name")),
		MediaType:   strings.TrimSpace(q.Get("media_type")),
		Year:        year,
		Season:      season,
		Episode:     episode,
		DurationSec: durationSec,
		MediaKey:    mediaKey,
		Force:       force,
	}

	// 若登录用户对该作品有手动绑定，优先沿用同源与集数偏移（切下一集无感锁定）
	claims := GetClaims(r.Context())
	if claims != nil && claims.UserID > 0 && mediaKey != "" {
		if bind, err := h.db.GetDanmakuBinding(r.Context(), claims.UserID, mediaKey); err == nil && bind != nil {
			req.BindProvider = bind.Provider
			req.BindExternalID = bind.ExternalID
			req.BindTitle = bind.Title
			req.BindYear = bind.Year
			req.BindOffsetSec = bind.OffsetSec
			req.BindEpisodeOffset = bind.EpisodeOffset
		}
	}

	h.enrichDanmaku(r, &req)
	resp, err := svc.Match(r.Context(), req)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "danmaku_failed", "匹配弹幕失败："+err.Error())
		return
	}
	if req.BindProvider != "" {
		resp.Meta.Bound = true
		resp.Meta.EpisodeOffset = req.BindEpisodeOffset
	}
	writeCompactJSON(w, r, http.StatusOK, resp)
}

func (h *Handler) searchDanmaku(w http.ResponseWriter, r *http.Request) {
	if !h.danmakuEnabled(r) {
		writeJSONError(w, http.StatusServiceUnavailable, "disabled", "弹幕已关闭")
		return
	}
	svc := h.danmakuService()
	if svc == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "弹幕服务未初始化")
		return
	}
	kw := strings.TrimSpace(r.URL.Query().Get("kw"))
	if kw == "" {
		writeJSONError(w, http.StatusBadRequest, "validation", "搜索关键词不能为空")
		return
	}
	mediaType := strings.TrimSpace(r.URL.Query().Get("media_type"))
	items := svc.SearchManual(r.Context(), kw, mediaType)
	if items == nil {
		items = []danmaku.AnimeCandidate{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items,
	})
}

func (h *Handler) listDanmakuEpisodes(w http.ResponseWriter, r *http.Request) {
	if !h.danmakuEnabled(r) {
		writeJSONError(w, http.StatusServiceUnavailable, "disabled", "弹幕已关闭")
		return
	}
	svc := h.danmakuService()
	if svc == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "弹幕服务未初始化")
		return
	}
	provider := strings.TrimSpace(r.URL.Query().Get("provider"))
	extID := strings.TrimSpace(r.URL.Query().Get("external_id"))
	if provider == "" || extID == "" {
		writeJSONError(w, http.StatusBadRequest, "validation", "provider 与 external_id 不能为空")
		return
	}
	eps, err := svc.ListManualEpisodes(r.Context(), provider, extID)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "danmaku_episodes_failed", err.Error())
		return
	}
	if eps == nil {
		eps = []danmaku.EpisodeCandidate{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": eps,
	})
}

func (h *Handler) bindDanmaku(w http.ResponseWriter, r *http.Request) {
	if !h.danmakuEnabled(r) {
		writeJSONError(w, http.StatusServiceUnavailable, "disabled", "弹幕已关闭")
		return
	}
	svc := h.danmakuService()
	if svc == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "弹幕服务未初始化")
		return
	}
	claims := GetClaims(r.Context())
	if claims == nil || claims.UserID <= 0 {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "请先登录后改绑弹幕源")
		return
	}
	var body struct {
		MediaKey        string  `json:"media_key"`
		Provider        string  `json:"provider"`
		ExternalID      string  `json:"external_id"`
		Title           string  `json:"title"`
		FileName        string  `json:"file_name"`
		MediaType       string  `json:"media_type"`
		Year            int     `json:"year"`
		Season          int     `json:"season"`
		Episode         int     `json:"episode"`
		EpisodeOverride int     `json:"episode_override"`
		EpisodeOffset   *int    `json:"episode_offset"`
		DurationSec     float64 `json:"duration_sec"`
		OffsetSec       float64 `json:"offset_sec"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return
	}
	body.Provider = strings.TrimSpace(body.Provider)
	body.ExternalID = strings.TrimSpace(body.ExternalID)
	body.MediaKey = strings.TrimSpace(body.MediaKey)
	if body.Provider == "" || body.ExternalID == "" {
		writeJSONError(w, http.StatusBadRequest, "validation", "provider 与 external_id 不能为空")
		return
	}
	if body.OffsetSec < -600 {
		body.OffsetSec = -600
	} else if body.OffsetSec > 600 {
		body.OffsetSec = 600
	}

	computedEpOffset := 0
	if body.EpisodeOverride > 0 {
		basePQ := danmaku.ParseMatchQuery(danmaku.MatchRequest{
			Title:     strings.TrimSpace(body.Title),
			FileName:  strings.TrimSpace(body.FileName),
			MediaType: strings.TrimSpace(body.MediaType),
			Season:    body.Season,
			Episode:   body.Episode,
		})
		if basePQ.Episode > 0 {
			computedEpOffset = body.EpisodeOverride - basePQ.Episode
		}
	} else if body.EpisodeOffset != nil {
		computedEpOffset = *body.EpisodeOffset
	}
	if computedEpOffset < -500 {
		computedEpOffset = -500
	} else if computedEpOffset > 500 {
		computedEpOffset = 500
	}

	// 先拉取校验所选源是否真实有效，再写入绑定表；防止空壳/坏源写死进数据库劫持自动匹配
	resp, err := svc.Match(r.Context(), danmaku.MatchRequest{
		Title:             strings.TrimSpace(body.Title),
		FileName:          strings.TrimSpace(body.FileName),
		MediaType:         strings.TrimSpace(body.MediaType),
		Year:              body.Year,
		Season:            body.Season,
		Episode:           body.Episode,
		EpisodeOverride:   body.EpisodeOverride,
		DurationSec:       body.DurationSec,
		MediaKey:          body.MediaKey,
		BindProvider:      body.Provider,
		BindExternalID:    body.ExternalID,
		BindTitle:         strings.TrimSpace(body.Title),
		BindYear:          body.Year,
		BindOffsetSec:     body.OffsetSec,
		BindEpisodeOffset: computedEpOffset,
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "danmaku_bind_failed", "拉取所选弹幕失败："+err.Error())
		return
	}

	if resp.Matched || resp.EmptyKind != "failed" {
		if body.MediaKey != "" {
			_ = h.db.UpsertDanmakuBinding(r.Context(), &database.DanmakuBinding{
				UserID:        claims.UserID,
				MediaKey:      body.MediaKey,
				Provider:      body.Provider,
				ExternalID:    body.ExternalID,
				Title:         strings.TrimSpace(body.Title),
				Year:          body.Year,
				OffsetSec:     body.OffsetSec,
				EpisodeOffset: computedEpOffset,
			})
			resp.Meta.Bound = true
		}
		resp.Meta.EpisodeOffset = computedEpOffset
	} else {
		resp.Meta.Bound = false
	}
	writeCompactJSON(w, r, http.StatusOK, resp)
}

func (h *Handler) unbindDanmaku(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	if claims == nil || claims.UserID <= 0 {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "请先登录")
		return
	}
	mediaKey := strings.TrimSpace(r.URL.Query().Get("media_key"))
	if mediaKey == "" {
		writeJSONError(w, http.StatusBadRequest, "validation", "media_key 不能为空")
		return
	}
	if err := h.db.DeleteDanmakuBinding(r.Context(), claims.UserID, mediaKey); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", "解除弹幕绑定失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"unbound": true})
}
