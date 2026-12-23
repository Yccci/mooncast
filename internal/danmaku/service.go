package danmaku

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"mooncast/internal/database"
)

const (
	settingEnabled = "danmu_enabled"
	settingBase    = "danmu_api_base"
	settingToken   = "danmu_api_token"

	maxComments    = 8000
	defaultTimeout = 12 * time.Second
	commentJSONFmt = "json"
	maxBodyBytes   = 32 << 20
)

// Comment is one overlay item after dandanplay `p` parsing.
type Comment struct {
	Time  float64 `json:"time"`
	Mode  int     `json:"mode"`
	Color int     `json:"color"`
	Text  string  `json:"text"`
}

// LoadRequest is what every player posts to MoonCast.
type LoadRequest struct {
	Title    string `json:"title"`
	FileName string `json:"file_name"`
}

// LoadResult is the unified JSON payload for Web / Android / desktop overlays.
type LoadResult struct {
	Enabled      bool      `json:"enabled"`
	Configured   bool      `json:"configured"`
	Matched      bool      `json:"matched"`
	AnimeTitle   string    `json:"anime_title,omitempty"`
	EpisodeTitle string    `json:"episode_title,omitempty"`
	EpisodeID    int64     `json:"episode_id,omitempty"`
	Count        int       `json:"count"`
	Comments     []Comment `json:"comments"`
	Message      string    `json:"message,omitempty"`
}

// Status is a token-free snapshot for players and the admin form.
type Status struct {
	Enabled      bool   `json:"enabled"`
	Configured   bool   `json:"configured"`
	APIBase      string `json:"api_base,omitempty"`
	HasToken     bool   `json:"has_token"`
	TokenPreview string `json:"token_preview,omitempty"`
}

type Service struct {
	db     *database.DB
	log    *slog.Logger
	client *http.Client
}

func NewService(db *database.DB, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{
		db:  db,
		log: log,
		client: &http.Client{
			Timeout: defaultTimeout,
		},
	}
}

func (s *Service) Status(ctx context.Context) Status {
	all, err := s.db.GetAllSettings(ctx)
	if err != nil {
		return Status{}
	}
	base := strings.TrimRight(strings.TrimSpace(all[settingBase]), "/")
	token := strings.TrimSpace(all[settingToken])
	enabled := all[settingEnabled] != "0" && base != ""
	st := Status{
		Enabled:    enabled,
		Configured: base != "",
		HasToken:   token != "",
	}
	return st
}

// AdminStatus includes the stored base URL and a masked token for the web settings form.
func (s *Service) AdminStatus(ctx context.Context) Status {
	all, err := s.db.GetAllSettings(ctx)
	if err != nil {
		return Status{}
	}
	base := strings.TrimRight(strings.TrimSpace(all[settingBase]), "/")
	token := strings.TrimSpace(all[settingToken])
	st := s.Status(ctx)
	st.APIBase = base
	st.TokenPreview = maskSecret(token)
	return st
}

func (s *Service) Load(ctx context.Context, req LoadRequest) LoadResult {
	empty := LoadResult{Comments: []Comment{}}
	all, err := s.db.GetAllSettings(ctx)
	if err != nil {
		empty.Message = "读取弹幕配置失败"
		return empty
	}
	base := strings.TrimRight(strings.TrimSpace(all[settingBase]), "/")
	token := strings.TrimSpace(all[settingToken])
	if all[settingEnabled] == "0" {
		empty.Configured = base != ""
		empty.Message = "弹幕已关闭"
		return empty
	}
	if base == "" {
		empty.Message = "未配置弹幕 API 地址"
		return empty
	}
	empty.Enabled = true
	empty.Configured = true

	fileName := strings.TrimSpace(req.FileName)
	title := strings.TrimSpace(req.Title)
	if fileName == "" {
		fileName = title
	}
	if fileName == "" && title == "" {
		empty.Message = "缺少影片或文件名，无法匹配弹幕"
		return empty
	}

	prefix, err := apiPrefix(base, token)
	if err != nil {
		empty.Message = err.Error()
		return empty
	}

	query := buildMatchFileName(title, fileName)
	searchName := searchAnimeName(title, fileName)
	_, episode := episodeFromNames(fileName, title)

	match, err := s.matchEpisode(ctx, prefix, query)
	if match.EpisodeID == 0 && searchName != "" {
		if hit, sErr := s.searchEpisodes(ctx, prefix, searchName, episode); sErr == nil && hit.EpisodeID != 0 {
			match, err = hit, nil
		} else if err == nil {
			err = sErr
		}
	}
	if err != nil {
		s.log.Warn("弹幕匹配失败", "file", fileName, "query", query, "err", err)
		empty.Message = "弹幕匹配失败"
		return empty
	}
	if match.EpisodeID == 0 {
		empty.Message = "未匹配到弹幕"
		return empty
	}

	comments, err := s.fetchCommentsJSON(ctx, prefix, match.EpisodeID)
	if err != nil {
		s.log.Warn("拉取弹幕 JSON 失败", "episode_id", match.EpisodeID, "err", err)
		empty.Matched = true
		empty.AnimeTitle = match.AnimeTitle
		empty.EpisodeTitle = match.EpisodeTitle
		empty.EpisodeID = match.EpisodeID
		empty.Message = "弹幕内容拉取失败"
		return empty
	}
	if len(comments) > maxComments {
		comments = comments[:maxComments]
	}
	return LoadResult{
		Enabled:      true,
		Configured:   true,
		Matched:      true,
		AnimeTitle:   match.AnimeTitle,
		EpisodeTitle: match.EpisodeTitle,
		EpisodeID:    match.EpisodeID,
		Count:        len(comments),
		Comments:     comments,
	}
}

type matchHit struct {
	EpisodeID    int64
	AnimeTitle   string
	EpisodeTitle string
}

func (s *Service) matchEpisode(ctx context.Context, prefix, fileName string) (matchHit, error) {
	body, _ := json.Marshal(map[string]any{
		"fileName":   fileName,
		"fileHash":   "00000000000000000000000000000000",
		"fileSize":   0,
		"matchMode":  "fileNameOnly",
		"match_mode": "fileNameOnly",
	})
	var raw map[string]any
	if err := s.doJSON(ctx, http.MethodPost, prefix+"/api/v2/match", body, &raw); err != nil {
		return matchHit{}, err
	}
	return parseMatch(raw), nil
}

func (s *Service) searchEpisodes(ctx context.Context, prefix, anime string, episode int) (matchHit, error) {
	var raw map[string]any
	if err := s.doJSON(ctx, http.MethodGet, searchEpisodesURL(prefix, anime, episode), nil, &raw); err != nil {
		return matchHit{}, err
	}
	return parseMatch(raw), nil
}

func (s *Service) fetchCommentsJSON(ctx context.Context, prefix string, episodeID int64) ([]Comment, error) {
	u := fmt.Sprintf("%s/api/v2/comment/%d?format=%s", prefix, episodeID, commentJSONFmt)
	var raw map[string]any
	if err := s.doJSON(ctx, http.MethodGet, u, nil, &raw); err != nil {
		return nil, err
	}
	return parseComments(raw), nil
}

func (s *Service) doJSON(ctx context.Context, method, rawURL string, body []byte, dest *map[string]any) error {
	var rdr io.Reader
	if len(body) > 0 {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, rdr)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	limited := io.LimitReader(resp.Body, maxBodyBytes)
	payload, err := io.ReadAll(limited)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if dest == nil {
		return nil
	}
	if err := json.Unmarshal(payload, dest); err != nil {
		return fmt.Errorf("弹幕接口未返回 JSON")
	}
	return nil
}

func apiPrefix(base, token string) (string, error) {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		return "", fmt.Errorf("弹幕 API 地址为空")
	}
	u, err := url.Parse(base)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("弹幕 API 地址无效")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("弹幕 API 仅支持 http/https")
	}
	token = strings.Trim(strings.TrimSpace(token), "/")
	if token == "" {
		return strings.TrimRight(u.String(), "/"), nil
	}
	return strings.TrimRight(u.String(), "/") + "/" + url.PathEscape(token), nil
}

func parseMatch(raw map[string]any) matchHit {
	if id, title, ep := matchFromList(raw["matches"]); id != 0 {
		return matchHit{EpisodeID: id, AnimeTitle: title, EpisodeTitle: ep}
	}
	if id, title, ep := matchFromList(raw["animes"]); id != 0 {
		return matchHit{EpisodeID: id, AnimeTitle: title, EpisodeTitle: ep}
	}
	if m, ok := raw["match"].(map[string]any); ok {
		return matchHit{
			EpisodeID:    jsonInt(m["episodeId"], m["episode_id"]),
			AnimeTitle:   jsonString(m["animeTitle"], m["anime_title"]),
			EpisodeTitle: jsonString(m["episodeTitle"], m["episode_title"]),
		}
	}
	id := jsonInt(raw["episodeId"], raw["episode_id"])
	if id == 0 {
		return matchHit{}
	}
	return matchHit{
		EpisodeID:    id,
		AnimeTitle:   jsonString(raw["animeTitle"], raw["anime_title"]),
		EpisodeTitle: jsonString(raw["episodeTitle"], raw["episode_title"]),
	}
}

func matchFromList(v any) (id int64, anime, episode string) {
	switch list := v.(type) {
	case []any:
		for _, item := range list {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			id = jsonInt(m["episodeId"], m["episode_id"])
			if id == 0 {
				if animes, ok := m["episodes"].([]any); ok {
					for _, ep := range animes {
						em, ok := ep.(map[string]any)
						if !ok {
							continue
						}
						id = jsonInt(em["episodeId"], em["episode_id"])
						if id != 0 {
							return id, jsonString(m["animeTitle"], m["anime_title"]), jsonString(em["episodeTitle"], em["episode_title"])
						}
					}
				}
				continue
			}
			return id, jsonString(m["animeTitle"], m["anime_title"]), jsonString(m["episodeTitle"], m["episode_title"])
		}
	}
	return 0, "", ""
}

func parseComments(raw map[string]any) []Comment {
	arr, _ := raw["comments"].([]any)
	if arr == nil {
		return []Comment{}
	}
	out := make([]Comment, 0, len(arr))
	for _, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		text := strings.TrimSpace(jsonString(m["m"], m["text"], m["comment"]))
		if text == "" {
			continue
		}
		p := jsonString(m["p"])
		c := Comment{Mode: 1, Color: 0xffffff, Text: text}
		if p != "" {
			c.Time, c.Mode, c.Color = parseP(p)
		} else {
			c.Time = jsonFloat(m["time"], m["stime"])
			if mode := jsonInt(m["mode"]); mode != 0 {
				c.Mode = int(mode)
			}
			if color := jsonInt(m["color"]); color != 0 {
				c.Color = int(color)
			}
		}
		out = append(out, c)
	}
	return out
}

func parseP(p string) (timeSec float64, mode, color int) {
	mode, color = 1, 0xffffff
	parts := strings.Split(p, ",")
	if len(parts) > 0 {
		timeSec, _ = strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	}
	if len(parts) > 1 {
		if n, err := strconv.Atoi(strings.TrimSpace(parts[1])); err == nil && n != 0 {
			mode = n
		}
	}
	if len(parts) > 2 {
		raw := strings.TrimSpace(parts[2])
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
			color = int(n & 0xffffff)
		} else if strings.HasPrefix(raw, "#") {
			if n, err := strconv.ParseInt(strings.TrimPrefix(raw, "#"), 16, 64); err == nil {
				color = int(n & 0xffffff)
			}
		}
	}
	return timeSec, mode, color
}

func jsonString(vals ...any) string {
	for _, v := range vals {
		switch t := v.(type) {
		case string:
			if strings.TrimSpace(t) != "" {
				return strings.TrimSpace(t)
			}
		}
	}
	return ""
}

func jsonInt(vals ...any) int64 {
	for _, v := range vals {
		switch t := v.(type) {
		case float64:
			if t != 0 {
				return int64(t)
			}
		case json.Number:
			if n, err := t.Int64(); err == nil && n != 0 {
				return n
			}
		case string:
			if n, err := strconv.ParseInt(strings.TrimSpace(t), 10, 64); err == nil && n != 0 {
				return n
			}
		case int:
			if t != 0 {
				return int64(t)
			}
		case int64:
			if t != 0 {
				return t
			}
		}
	}
	return 0
}

func jsonFloat(vals ...any) float64 {
	for _, v := range vals {
		switch t := v.(type) {
		case float64:
			return t
		case json.Number:
			if n, err := t.Float64(); err == nil {
				return n
			}
		case string:
			if n, err := strconv.ParseFloat(strings.TrimSpace(t), 64); err == nil {
				return n
			}
		}
	}
	return 0
}

func maskSecret(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if len(v) <= 4 {
		return "已配置"
	}
	return v[:2] + strings.Repeat("*", min(8, len(v)-4)) + v[len(v)-2:]
}
