package danmaku

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"

	"mooncast/internal/database"
	"mooncast/internal/httpx"
	"mooncast/internal/logger"
)

const (
	settingEnabled = "danmu_enabled"
	settingBase    = "danmu_api_base"
	settingToken   = "danmu_api_token"

	defaultTimeout = 30 * time.Second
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
	SourceID int64 `json:"source_id,omitempty"`
	ListSources bool `json:"list_sources,omitempty"`
	EpisodeOffset int `json:"episode_offset,omitempty"`
	Title    string `json:"title"`
	FileName string `json:"file_name"`
}

// LoadResult is the unified JSON payload for Web / Android / desktop overlays.
type LoadResult struct {
	Sources []matchHit `json:"sources,omitempty"`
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
	matchCache flightCache[matchHit]
	commentCache flightCache[[]Comment]
}

func NewService(db *database.DB, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{
		db:  db,
		log: log,
		// PanSou modifies http.DefaultTransport.Proxy at runtime. A separate
		// transport with no proxy keeps danmu-api reachable on the LAN and
		// Docker service network, regardless of the search proxy settings.
		client: httpx.NewClient(httpx.ClientOptions{
			Timeout: defaultTimeout,
		}),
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
	user, ip := logger.RequestActorFromContext(ctx)
	if user == "" { user = "system" }
	if ip == "" { ip = "local" }
	log := s.log.With("module", "弹幕服务", "user", user, "ip", ip)
	started := time.Now()
	all, err := s.db.GetAllSettings(ctx)
	if err != nil {
		logLoadError(log, "读取弹幕配置失败", err)
		empty.Message = "读取弹幕配置失败"
		return empty
	}
	base := strings.TrimRight(strings.TrimSpace(all[settingBase]), "/")
	token := strings.TrimSpace(all[settingToken])
	if all[settingEnabled] == "0" {
		empty.Configured = base != ""
		empty.Message = "弹幕已关闭"
		log.Debug("跳过弹幕匹配", "reason", "disabled")
		return empty
	}
	if base == "" {
		empty.Message = "未配置弹幕 API 地址"
		log.Debug("跳过弹幕匹配", "reason", "unconfigured")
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
		log.Info("跳过弹幕匹配", "reason", "missing_title")
		return empty
	}

	prefix, err := apiPrefix(base, token)
	if err != nil {
		log.Warn("弹幕 API 配置无效")
		empty.Message = err.Error()
		return empty
	}

	query := buildMatchFileName(title, fileName)
	searchName := searchAnimeName(title, fileName)
	identity := makeMatchIdentity(title, fileName)
	episode := identity.episode
	if req.EpisodeOffset != 0 {
		if episode < 1 || req.EpisodeOffset < -100 || req.EpisodeOffset > 100 || episode+req.EpisodeOffset < 1 {
			empty.Message = "无法校准当前集数"
			return empty
		}
		episode += req.EpisodeOffset
		identity.episode = episode
	}
	// Avoid raw endpoint URLs, tokens, and unbounded user-supplied log values.
	safe := func(value string) string { return safeDanmakuLogText(value, token, base, prefix) }
	log = log.With("title", safe(title), "file", safe(fileName), "episode", episode, "season", identity.season, "part", identity.part, "edition", identity.special)
	log.Info("开始匹配弹幕", "query", safe(query))

	// One overall budget, shorter match/search stages, and a longer comment download.
	ctx, cancel := context.WithTimeout(ctx, 85*time.Second)
	defer cancel()
	if req.ListSources {
		searchCtx, stop := context.WithTimeout(ctx, 12*time.Second)
		defer stop()
		hits, err := s.searchEpisodes(searchCtx, prefix, searchName, episode)
		if err != nil { empty.Message = "查询弹幕源失败"; return empty }
		if len(hits) > 40 { hits = hits[:40] }
		empty.Sources = hits
		return empty
	}
	matchKey := cacheKey("identity-v3", strconv.FormatInt(req.SourceID, 10), strconv.Itoa(req.EpisodeOffset), prefix, query, searchName, strconv.Itoa(identity.season), strconv.Itoa(episode), identity.part, identity.special, identity.date, strconv.Itoa(identity.year))
	matchStart := time.Now()
	match, matchSource, err := s.matchCache.getWithSource(ctx, matchKey, 24*time.Second, 1024, 1<<20, func(work context.Context) (matchHit, int, bool, error) {
		if req.SourceID > 0 || req.EpisodeOffset != 0 {
			hits, err := s.searchEpisodes(work, prefix, searchName, episode)
			if err != nil { return matchHit{}, 0, false, err }
			if req.SourceID > 0 {
				for _, hit := range hits {
					if hit.EpisodeID == req.SourceID {
						hit.Method = "manual"
						return hit, 128 + len(hit.AnimeTitle) + len(hit.EpisodeTitle), true, nil
					}
				}
				return matchHit{}, 0, false, nil
			}
			hit := chooseMatch(identity, hits)
			hit.Method = "calibrated"
			return hit, 128 + len(hit.AnimeTitle) + len(hit.EpisodeTitle), hit.EpisodeID != 0, nil
		}
		matchCtx, stop := context.WithTimeout(work, 12*time.Second)
		candidates, err := s.matchEpisode(matchCtx, prefix, query)
		stop()
		hit := logMatchCandidateDiagnostics(log, "filename", identity, candidates, safe)
		if hit.EpisodeID != 0 { hit.Method = "filename" }
		if hit.EpisodeID == 0 && searchName != "" {
			log.Info("文件名匹配未命中，尝试影视名称匹配", "search_name", safe(searchName), "elapsed_ms", time.Since(matchStart).Milliseconds())
			searchCtx, stop := context.WithTimeout(work, 12*time.Second)
			fallbackCandidates, searchErr := s.searchEpisodes(searchCtx, prefix, searchName, episode)
			stop()
			fallback := logMatchCandidateDiagnostics(log, "title_episode", identity, fallbackCandidates, safe)
			if searchErr == nil && fallback.EpisodeID != 0 {
				hit, err = fallback, nil
				hit.Method = "title_episode"
			} else if err == nil {
				err = searchErr
			}
		}
		return hit, 128 + len(hit.AnimeTitle) + len(hit.EpisodeTitle), hit.EpisodeID != 0, err
	})
	matchMS := time.Since(matchStart).Milliseconds()
	if err != nil {
		logLoadError(log, "弹幕匹配失败", err, "match_ms", matchMS)
		empty.Message = "弹幕匹配失败"
		return empty
	}
	if match.EpisodeID == 0 {
		log.Info("未匹配到弹幕", "match_source", matchSource, "match_ms", matchMS, "elapsed_ms", time.Since(started).Milliseconds())
		empty.Message = "未匹配到弹幕"
		return empty
	}

	log = log.With("episode_id", match.EpisodeID)
	log.Info("弹幕匹配成功", "match_method", match.Method, "match_source", matchSource,
		"anime_title", safe(match.AnimeTitle), "episode_title", safe(match.EpisodeTitle), "match_ms", matchMS)
	downloadStart := time.Now()
	comments, commentSource, err := s.commentCache.getWithSource(ctx, cacheKey(prefix, strconv.FormatInt(match.EpisodeID, 10)), 60*time.Second, 128, 64<<20,
		func(work context.Context) ([]Comment, int, bool, error) {
			log.Info("开始拉取弹幕 JSON")
			items, err := s.fetchCommentsJSON(work, prefix, match.EpisodeID)
			size := 0
			for _, item := range items {
				size += 48 + len(item.Text)
			}
			return items, size, true, err
		})
	if err != nil {
		logLoadError(log, "拉取弹幕 JSON 失败", err, "comment_ms", time.Since(downloadStart).Milliseconds(), "elapsed_ms", time.Since(started).Milliseconds())
		empty.Matched = true
		empty.AnimeTitle = match.AnimeTitle
		empty.EpisodeTitle = match.EpisodeTitle
		empty.EpisodeID = match.EpisodeID
		empty.Message = "弹幕内容拉取失败"
		return empty
	}
	message := "弹幕加载成功"
	if commentSource == "cache" { message = "命中弹幕缓存" }
	if len(comments) == 0 { message = "匹配成功，本集暂无弹幕" }
	log.Info(message, "count", len(comments), "comment_source", commentSource,
		"comment_ms", time.Since(downloadStart).Milliseconds(), "elapsed_ms", time.Since(started).Milliseconds())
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
	Method       string
}

// logMatchCandidateDiagnostics records the expected identity and each upstream
// candidate's parsed identity/rejection reason. Candidate titles are sanitized,
// and output is capped to avoid oversized or sensitive log entries.
func logMatchCandidateDiagnostics(log *slog.Logger, method string, identity matchIdentity, candidates []matchHit, safe func(string) string) matchHit {
	best, evaluations, outcome := evaluateMatchCandidates(identity, candidates)
	log.Info("弹幕候选匹配诊断",
		"method", method,
		"outcome", outcome,
		"candidate_count", len(candidates),
		"expected_title", safe(identity.name),
		"expected_season", identity.season,
		"expected_episode", identity.episode,
		"expected_part", identity.part,
		"expected_edition", identity.special,
		"expected_date", identity.date,
	)
	const maxCandidateLogs = 8
	for i, evaluation := range evaluations {
		if i >= maxCandidateLogs {
			break
		}
		log.Info("弹幕匹配候选详情",
			"method", method,
			"candidate_index", i+1,
			"episode_id", evaluation.Hit.EpisodeID,
			"anime_title", safe(evaluation.Hit.AnimeTitle),
			"episode_title", safe(evaluation.Hit.EpisodeTitle),
			"candidate_season", evaluation.Season,
			"candidate_episode", evaluation.Episode,
			"candidate_part", evaluation.Part,
			"candidate_edition", evaluation.Edition,
			"score", evaluation.Score,
			"decision", evaluation.Reason,
		)
	}
	if len(evaluations) > maxCandidateLogs {
		log.Info("弹幕候选详情日志已截断", "method", method, "logged", maxCandidateLogs, "omitted", len(evaluations)-maxCandidateLogs)
	}
	if outcome != "matched" && len(candidates) > 0 {
		log.Info("拒绝不一致或有歧义的弹幕匹配", "method", method, "reason", outcome, "candidates", len(candidates))
	}
	return best
}


func matchRequestBody(fileName string) []byte {
	body, _ := json.Marshal(map[string]any{
		"fileName":   fileName,
		"fileHash":   "00000000000000000000000000000000",
		"fileSize":   0,
		"matchMode":  "fileNameOnly",
		"match_mode": "fileNameOnly",
	})
	return body
}

func (s *Service) matchEpisode(ctx context.Context, prefix, fileName string) ([]matchHit, error) {
	var raw map[string]any
	if err := s.doJSON(ctx, http.MethodPost, prefix+"/api/v2/match", matchRequestBody(fileName), &raw); err != nil {
		return nil, err
	}
	return parseMatchCandidates(raw), nil
}

func (s *Service) searchEpisodes(ctx context.Context, prefix, anime string, episode int) ([]matchHit, error) {
	var raw map[string]any
	if err := s.doJSON(ctx, http.MethodGet, searchEpisodesURL(prefix, anime, episode), nil, &raw); err != nil {
		return nil, err
	}
	return parseMatchCandidates(raw), nil
}

func (s *Service) fetchCommentsJSON(ctx context.Context, prefix string, episodeID int64) ([]Comment, error) {
	u := fmt.Sprintf("%s/api/v2/comment/%d?format=%s", prefix, episodeID, commentJSONFmt)
	var raw map[string]any
	// Keep the normal/probe client at 30s; only comments get 60s.
	client := *s.client
	client.Timeout = 60*time.Second
	if _, err := s.doJSONWithClient(ctx, &client, http.MethodGet, u, nil, &raw); err != nil {
		return nil, err
	}
	if _, ok := raw["comments"].([]any); !ok {
		return nil, errors.New("invalid comments response")
	}
	if success, ok := raw["success"].(bool); ok && !success {
		return nil, errors.New("upstream comments request failed")
	}
	return parseComments(raw), nil
}

func (s *Service) doJSON(ctx context.Context, method, rawURL string, body []byte, dest *map[string]any) error {
	_, err := s.doJSONStatus(ctx, method, rawURL, body, dest)
	return err
}

// ConnectionTestResult intentionally excludes the upstream URL, token and raw
// error string: Go's URL errors can contain the authentication path.
type ConnectionTestResult struct {
	OK         bool   `json:"ok"`
	ElapsedMS  int64  `json:"elapsed_ms"`
	HTTPStatus int    `json:"http_status,omitempty"`
	Message    string `json:"message"`
}

// TestConnection uses the same HTTP client, authentication and match endpoint
// as playback. It does not persist settings or download any comments.
func (s *Service) TestConnection(ctx context.Context, base, token string) (result ConnectionTestResult) {
	start := time.Now()
	defer func() { result.ElapsedMS = time.Since(start).Milliseconds() }()
	if strings.TrimSpace(token) == "" {
		var err error
		token, err = s.db.GetSetting(ctx, settingToken)
		if err != nil {
			result.Message = "读取已保存的弹幕 Token 失败"
			return
		}
	}
	prefix, err := apiPrefix(base, token)
	if err != nil {
		result.Message = err.Error()
		return
	}
	var raw map[string]any
	result.HTTPStatus, err = s.doJSONStatus(ctx, http.MethodPost, prefix+"/api/v2/match", matchRequestBody("MoonCast.Connection.Test"), &raw)
	if err != nil {
		var dns *net.DNSError
		var ne net.Error
		switch {
		case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()):
			result.Message = "连接或响应超时，请检查 Docker 网络及弹幕服务"
		case errors.Is(err, context.Canceled):
			result.Message = "测试已取消"
		case errors.As(err, &dns):
			result.Message = "域名解析失败，请检查容器名称和共享 Docker 网络"
		case errors.Is(err, syscall.ECONNREFUSED):
			result.Message = "连接被拒绝，请检查服务端口及运行状态"
		case result.HTTPStatus == 401 || result.HTTPStatus == 403:
			result.Message = "认证失败，请检查 Token"
		case result.HTTPStatus == 404:
			result.Message = "接口不存在，请检查服务地址、端口及 Token"
		case result.HTTPStatus >= 300:
			result.Message = "弹幕接口请求失败"
		case result.HTTPStatus > 0:
			result.Message = "服务已响应，但读取弹幕 JSON 失败"
		default:
			result.Message = "无法直连弹幕服务，请检查网络及服务状态"
		}
		return
	}
	if success, ok := raw["success"].(bool); (ok && !success) || jsonInt(raw["errorCode"], raw["error_code"]) != 0 {
		result.Message = "弹幕接口返回业务错误，请检查服务配置或 Token"
		return
	}
	_, hasMatchFlag := raw["isMatched"].(bool)
	_, hasMatches := raw["matches"].([]any)
	if !hasMatchFlag && !hasMatches && parseMatch(raw).EpisodeID == 0 {
		result.Message = "服务已响应，但不是有效的弹幕匹配接口"
		return
	}
	result.OK = true
	result.Message = "连接成功，弹幕匹配接口正常"
	return
}

func (s *Service) doJSONStatus(ctx context.Context, method, rawURL string, body []byte, dest *map[string]any) (int, error) {
	return s.doJSONWithClient(ctx, s.client, method, rawURL, body, dest)
}

func safeDanmakuLogText(value string, secrets ...string) string {
	for _, secret := range secrets {
		if secret != "" { value = strings.ReplaceAll(value, secret, "[redacted]") }
	}
	value = strings.Join(strings.Fields(value), " ")
	if runes := []rune(value); len(runes) > 240 { value = string(runes[:240]) + "…" }
	return value
}

func logLoadError(log *slog.Logger, message string, err error, attrs ...any) {
	// URL errors can include the token path; do not log the raw URL or response.
	if errors.Is(err, context.Canceled) {
		log.Debug(message+"（请求已取消）", attrs...)
		return
	}
	var ne net.Error
	kind := "upstream_error"
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		kind = "timeout"
	}
	log.Warn(message, append(attrs, "error_kind", kind)...)
}

func (s *Service) doJSONWithClient(ctx context.Context, client *http.Client, method, rawURL string, body []byte, dest *map[string]any) (int, error) {
	var rdr io.Reader
	if len(body) > 0 {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, rdr)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/json")
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	limited := io.LimitReader(resp.Body, maxBodyBytes+1)
	payload, err := io.ReadAll(limited)
	if err != nil {
		return resp.StatusCode, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if len(payload) > maxBodyBytes {
		return resp.StatusCode, fmt.Errorf("弹幕接口响应超过 32 MiB")
	}
	if dest == nil {
		return resp.StatusCode, nil
	}
	if err := json.Unmarshal(payload, dest); err != nil {
		return resp.StatusCode, fmt.Errorf("弹幕接口未返回 JSON")
	}
	return resp.StatusCode, nil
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
	candidates := parseMatchCandidates(raw)
	if len(candidates)>0 {return candidates[0]}
	return matchHit{}
}

// Keep all episode candidates, including nested search/episodes results.
func parseMatchCandidates(raw map[string]any) []matchHit {
	var out []matchHit
	var collect func(map[string]any,string)
	collect=func(m map[string]any,parent string) {
		title:=jsonString(m["animeTitle"],m["anime_title"])
		if title=="" {title=parent}
		if id:=jsonInt(m["episodeId"],m["episode_id"]);id>0 {
			out=append(out,matchHit{EpisodeID:id,AnimeTitle:title,EpisodeTitle:jsonString(m["episodeTitle"],m["episode_title"])})
		}
		for _, key:=range []string{"matches","animes","episodes"} {
			if arr,ok:=m[key].([]any);ok {
				for _, item:=range arr {if child,ok:=item.(map[string]any);ok {collect(child,title)}}
			}
		}
		if child,ok:=m["match"].(map[string]any);ok {collect(child,title)}
	}
	collect(raw,"")
	return out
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
