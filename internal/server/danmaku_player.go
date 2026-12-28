package server

import (
	"encoding/json"
	"hash/fnv"
	"net/http"
	"strconv"
	"strings"

	"mooncast/internal/danmaku"
)

// Keep MoonCast's player wire format while using only the built-in providers.
func (h *Handler) danmakuEnabled(r *http.Request) bool {
	if h.danmaku == nil || h.db == nil {
		return false
	}
	v, err := h.db.GetSetting(r.Context(), "danmu_enabled")
	return err == nil && v != "0"
}

func (h *Handler) danmakuStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{
		"enabled": h.danmakuEnabled(r), "configured": h.danmaku != nil,
	})
}

type playerComment struct {
	Time  float64 `json:"time"`
	Mode  int     `json:"mode"`
	Color int     `json:"color"`
	Text  string  `json:"text"`
}

type playerSource struct {
	EpisodeID    int64
	AnimeTitle   string
	EpisodeTitle string
}

func sourceKey(provider, id string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(provider + "\x00" + id))
	return int64(h.Sum64() & ((1 << 52) - 1)) + 1
}

func (h *Handler) loadDanmaku(w http.ResponseWriter, r *http.Request) {
	var body struct {
		MediaKey string `json:"media_key"`
		Title string `json:"title"`
		File string `json:"file_name"`
		Offset int `json:"episode_offset"`
		List bool `json:"list_sources"`
		ID int64 `json:"source_id"`
		Duration float64 `json:"duration_sec"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body) != nil ||
		body.Offset < -100 || body.Offset > 100 || body.ID < 0 || body.Duration < 0 || body.Duration > 86400 {
		writeJSONError(w, http.StatusBadRequest, "validation", "弹幕参数无效")
		return
	}
	enabled := h.danmakuEnabled(r)
	out := map[string]any{
		"enabled": enabled, "configured": h.danmaku != nil,
		"matched": false, "count": 0, "comments": []playerComment{},
	}
	if !enabled {
		writeJSON(w, http.StatusOK, out)
		return
	}
	req := danmaku.MatchRequest{MediaKey: strings.TrimSpace(body.MediaKey), Title: strings.TrimSpace(body.Title), FileName: strings.TrimSpace(body.File), DurationSec: body.Duration}
	h.enrichDanmaku(r, &req)
	if body.ID == 0 && !body.List && req.Viewer > 0 && req.MediaKey != "" {
		if bind, err := h.db.GetDanmakuBinding(r.Context(), req.Viewer, req.MediaKey); err == nil && bind != nil {
			req.BindProvider, req.BindExternalID = bind.Provider, bind.ExternalID
			req.BindTitle, req.BindYear = bind.Title, bind.Year
			req.BindOffsetSec, req.BindEpisodeOffset = bind.OffsetSec, bind.EpisodeOffset
		}
	}
	pq := danmaku.ParseMatchQuery(req)
	if body.Offset != 0 {
		if pq.Episode < 1 || pq.Episode+body.Offset < 1 {
			out["message"] = "无法校准当前集数"
			writeJSON(w, http.StatusOK, out)
			return
		}
		req.EpisodeOverride = pq.Episode + body.Offset
	}
	if body.List || body.ID > 0 {
		sources := make([]playerSource, 0)
		for _, c := range h.danmaku.SearchManual(r.Context(), pq.CleanTitle, pq.MediaType) {
			if c.ExternalID == "" { continue }
			key := sourceKey(c.Provider, c.ExternalID)
			label := c.ProviderName
			if c.Year > 0 { label += " " + strconv.Itoa(c.Year) }
			sources = append(sources, playerSource{key, c.Title, label})
			if body.ID == key {
				req.BindProvider, req.BindExternalID = c.Provider, c.ExternalID
				req.BindTitle, req.BindYear = c.Title, c.Year
			}
		}
		if body.List || req.BindProvider == "" {
			out["sources"] = sources
			writeJSON(w, http.StatusOK, out)
			return
		}
	}
	result, err := h.danmaku.Match(r.Context(), req)
	if err != nil || result == nil || result.EmptyKind == "failed" {
		out["message"] = "弹幕匹配失败"
		writeJSON(w, http.StatusOK, out)
		return
	}
	items := make([]playerComment, 0, len(result.Items))
	for _, c := range result.Items {
		items = append(items, playerComment{c.TimeSec, c.Mode, c.Color, c.Text})
	}
	out["matched"], out["count"], out["comments"] = result.Matched, len(items), items
	out["anime_title"], out["episode_title"] = result.Meta.Title, result.Meta.EpisodeTitle
	if result.Matched {
		out["episode_id"] = sourceKey(result.Meta.Provider, result.Meta.ExternalID)
	}
	out["message"] = result.EmptyReason
	writeCompactJSON(w, r, http.StatusOK, out)
}
