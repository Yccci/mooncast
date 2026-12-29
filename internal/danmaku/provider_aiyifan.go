package danmaku

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// 爱壹帆 App 接口适配（逆向自 1.7.8 客户端 com.ppde.ppcd 的 OkHttp 签名拦截器）：
//  1. GET  api/home/config?_t=<ts>（x-pub 为空，用内置私钥签名）取 pConfig.publicKey/privateKey；
//  2. 之后所有接口带 x-timestamp / x-pub / x-sign=MD5(query+x-timestamp+privateKey)，
//     其中 query 是 URL 中 "?" 之后的原始字符串，POST 无参数时以 "_t=<ts>" 参与签名。
//
// 该域名对直连返回 Cloudflare 403，必须经弹幕代理（danmu_proxy_url）访问；s.hc 的代理函数动态跟随该设置。
const (
	aiyifanBaseURL          = "https://api.tripdata.app/"
	aiyifanAppPrivateKey    = "57688*1-331@"
	aiyifanConfigTTL        = 30 * time.Minute
	aiyifanDefaultVideoType = 1
	aiyifanMaxResponseBytes = 8 << 20
)

type aiyifanProvider struct {
	hc      *http.Client
	baseURL string

	mu         sync.Mutex
	publicKey  string
	privateKey string
	keyFetched time.Time

	sf singleflight.Group
}

func newAiyifanProvider(hc *http.Client) *aiyifanProvider {
	return &aiyifanProvider{hc: hc, baseURL: aiyifanBaseURL}
}

func (p *aiyifanProvider) Name() string        { return "aiyifan" }
func (p *aiyifanProvider) DisplayName() string { return ProviderLabel("aiyifan") }

func md5Hex(text string) string {
	sum := md5.Sum([]byte(text))
	return hex.EncodeToString(sum[:])
}

func setAiyifanCommonHeaders(req *http.Request) {
	req.Header.Set("User-Agent", "okhttp-okgo/jeasonlzy")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.8")
	req.Header.Set("Lat", "0.0")
	req.Header.Set("Lng", "0.0")
	req.Header.Set("BundleId", "com.cqcsy.ifvod")
	req.Header.Set("AppVersion", "1.7.8")
	req.Header.Set("System", "Android")
	req.Header.Set("SystemVersion", "17")
	req.Header.Set("DeviceInfo", "Xiaomi 23127PN0CC")
	req.Header.Set("DeviceId", "2da4a414036a4332782795a031dcab6b4")
	req.Header.Set("Version", "V3")
	req.Header.Set("Lang", "0")
}

func (p *aiyifanProvider) readBody(resp *http.Response) ([]byte, error) {
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, aiyifanMaxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > aiyifanMaxResponseBytes {
		return nil, fmt.Errorf("aiyifan 响应过大")
	}
	return body, nil
}

func (p *aiyifanProvider) signingKeys(ctx context.Context, force bool) (string, string, error) {
	p.mu.Lock()
	if !force && p.publicKey != "" && p.privateKey != "" && time.Since(p.keyFetched) < aiyifanConfigTTL {
		pub, priv := p.publicKey, p.privateKey
		p.mu.Unlock()
		return pub, priv, nil
	}
	p.mu.Unlock()
	v, err, _ := p.sf.Do("config", func() (any, error) {
		work, cancel := context.WithTimeout(context.WithoutCancel(ctx), 6*time.Second)
		defer cancel()
		pub, priv, err := p.fetchConfig(work)
		if err != nil {
			return nil, err
		}
		p.mu.Lock()
		p.publicKey, p.privateKey, p.keyFetched = pub, priv, time.Now()
		p.mu.Unlock()
		return [2]string{pub, priv}, nil
	})
	if err != nil {
		return "", "", err
	}
	keys := v.([2]string)
	return keys[0], keys[1], nil
}

func (p *aiyifanProvider) fetchConfig(ctx context.Context) (string, string, error) {
	ts := time.Now().Unix()
	tsStr := strconv.FormatInt(ts, 10)
	query := "_t=" + tsStr
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"api/home/config?"+query, nil)
	if err != nil {
		return "", "", err
	}
	setAiyifanCommonHeaders(req)
	req.Header.Set("x-timestamp", tsStr)
	req.Header.Set("x-pub", "")
	req.Header.Set("x-sign", md5Hex(query+tsStr+aiyifanAppPrivateKey))
	resp, err := p.hc.Do(req)
	if err != nil {
		return "", "", err
	}
	body, err := p.readBody(resp)
	if err != nil {
		return "", "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("aiyifan 配置接口 HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Data struct {
			List struct {
				PConfig struct {
					PublicKey  string          `json:"publicKey"`
					PrivateKey json.RawMessage `json:"privateKey"`
				} `json:"pConfig"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", "", err
	}
	pub := strings.TrimSpace(payload.Data.List.PConfig.PublicKey)
	privRaw := bytes.TrimSpace(payload.Data.List.PConfig.PrivateKey)
	if pub == "" || len(privRaw) == 0 {
		return "", "", fmt.Errorf("aiyifan 配置缺少签名密钥")
	}
	var priv string
	if json.Unmarshal(privRaw, &priv) != nil {
		var list []string
		if json.Unmarshal(privRaw, &list) != nil || len(list) == 0 {
			return "", "", fmt.Errorf("aiyifan 配置私钥格式无效")
		}
		priv = list[0]
	}
	priv = strings.TrimSpace(priv)
	if priv == "" {
		return "", "", fmt.Errorf("aiyifan 配置私钥为空")
	}
	return pub, priv, nil
}

// signedCall 发起一次带签名的 App 接口请求，返回 data 字段原始 JSON。
func (p *aiyifanProvider) signedCall(ctx context.Context, method, api string, params [][2]string, body any, forceKeys bool) (json.RawMessage, error) {
	pub, priv, err := p.signingKeys(ctx, forceKeys)
	if err != nil {
		return nil, err
	}
	tsStr := strconv.FormatInt(time.Now().Unix(), 10)
	var query string
	var reader io.Reader
	if method == http.MethodPost {
		query = "_t=" + tsStr
		if body != nil {
			raw, err := json.Marshal(body)
			if err != nil {
				return nil, err
			}
			reader = bytes.NewReader(raw)
		}
	} else {
		if len(params) == 0 {
			query = "_t=" + tsStr
		} else {
			parts := make([]string, 0, len(params))
			for _, kv := range params {
				parts = append(parts, kv[0]+"="+kv[1])
			}
			query = strings.Join(parts, "&")
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, p.baseURL+api+"?"+query, reader)
	if err != nil {
		return nil, err
	}
	if method == http.MethodPost && body != nil {
		req.Header.Set("Content-Type", "application/json;charset=utf-8")
	}
	setAiyifanCommonHeaders(req)
	req.Header.Set("x-timestamp", tsStr)
	req.Header.Set("x-pub", pub)
	req.Header.Set("x-sign", md5Hex(query+tsStr+priv))
	resp, err := p.hc.Do(req)
	if err != nil {
		return nil, err
	}
	raw, err := p.readBody(resp)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("aiyifan HTTP %d", resp.StatusCode)
	}
	var env struct {
		Ret  json.RawMessage `json:"ret"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, err
	}
	if ret := parseFlexibleInt(env.Ret); ret != http.StatusOK {
		return nil, fmt.Errorf("aiyifan ret=%d msg=%s", ret, clipText(env.Msg, 40))
	}
	return env.Data, nil
}

// call 在签名失效（如 pConfig 轮换）时刷新签名配置并重试一次。
func (p *aiyifanProvider) call(ctx context.Context, method, api string, params [][2]string, body any) (json.RawMessage, error) {
	data, err := p.signedCall(ctx, method, api, params, body, false)
	if err == nil {
		return data, nil
	}
	if ctx.Err() != nil {
		return nil, err
	}
	if _, _, kerr := p.signingKeys(ctx, true); kerr != nil {
		return nil, err
	}
	return p.signedCall(ctx, method, api, params, body, false)
}

// aiyifanMediaType 将 App 返回的分类（mediaType / mediaId 内嵌分类号）映射为标准媒体类型。
func aiyifanMediaType(mediaType, mediaID string) string {
	switch strings.TrimSpace(mediaType) {
	case "电影":
		return "movie"
	case "电视剧", "短剧":
		return "tv"
	case "综艺":
		return "variety"
	case "动漫", "动画":
		return "anime"
	}
	// mediaId 形如 "7812_0,1,4,146"，下划线后第三段为分类号：3 电影 / 4 电视剧 / 5 综艺 / 8 短剧。
	if _, tail, ok := strings.Cut(mediaID, "_"); ok {
		parts := strings.Split(tail, ",")
		if len(parts) >= 3 {
			switch strings.TrimSpace(parts[2]) {
			case "3":
				return "movie"
			case "4", "8":
				return "tv"
			case "5":
				return "variety"
			}
		}
	}
	return ""
}

func (p *aiyifanProvider) Search(ctx context.Context, keyword string) ([]AnimeCandidate, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, nil
	}
	data, err := p.call(ctx, http.MethodPost, "api/List/GetTitleGetData", nil, map[string]string{"SearchCriteria": keyword})
	if err != nil {
		return nil, err
	}
	var payload struct {
		List []struct {
			Title     string `json:"title"`
			MediaKey  string `json:"mediaKey"`
			MediaID   string `json:"mediaId"`
			MediaType string `json:"mediaType"`
		} `json:"list"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, err
	}
	out := make([]AnimeCandidate, 0, len(payload.List))
	for _, row := range payload.List {
		title := strings.TrimSpace(row.Title)
		mediaKey := firstNonEmpty(row.MediaKey, row.MediaID)
		if title == "" || mediaKey == "" {
			continue
		}
		mediaType := aiyifanMediaType(row.MediaType, row.MediaID)
		// 搜索接口的 episodes 只是前几集预览，不能当作剧集总集数；电影固定为 1 集。
		episodeCount := 0
		if mediaType == "movie" {
			episodeCount = 1
		}
		out = append(out, AnimeCandidate{
			Provider:     "aiyifan",
			ProviderName: p.DisplayName(),
			ExternalID:   mediaKey,
			Title:        title,
			MediaType:    mediaType,
			Season:       extractSeasonNumber(title),
			EpisodeCount: episodeCount,
			Channel:      strings.TrimSpace(row.MediaType),
		})
	}
	return out, nil
}

func (p *aiyifanProvider) ListEpisodes(ctx context.Context, cand AnimeCandidate) ([]EpisodeCandidate, error) {
	mediaKey := strings.TrimSpace(cand.ExternalID)
	if mediaKey == "" {
		return nil, fmt.Errorf("缺少作品标识")
	}
	data, err := p.call(ctx, http.MethodPost, "api/Video/VideoChooseGather", nil, map[string]string{"mediaKey": mediaKey})
	if err != nil {
		return nil, err
	}
	var payload struct {
		List []struct {
			EpisodeKey   string          `json:"episodeKey"`
			EpisodeTitle string          `json:"episodeTitle"`
			Title        string          `json:"title"`
			UniqueID     json.RawMessage `json:"uniqueID"`
			EpisodeID    json.RawMessage `json:"episodeId"`
			VideoType    json.RawMessage `json:"videoType"`
		} `json:"list"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, err
	}
	out := make([]EpisodeCandidate, 0, len(payload.List))
	for _, row := range payload.List {
		epKey := strings.TrimSpace(row.EpisodeKey)
		if epKey == "" {
			continue
		}
		// 弹幕接口的 videoId 取 uniqueID；个别老剧 uniqueID 为 0 时回退 episodeId。
		videoID := parseFlexibleInt(row.UniqueID)
		if videoID <= 0 {
			videoID = parseFlexibleInt(row.EpisodeID)
		}
		if videoID <= 0 {
			continue
		}
		videoType := parseFlexibleInt(row.VideoType)
		if videoType <= 0 {
			videoType = aiyifanDefaultVideoType
		}
		num := len(out) + 1
		title := strings.TrimSpace(row.EpisodeTitle)
		if title == "" {
			title = strings.TrimSpace(row.Title)
		}
		if title == "" {
			title = fmt.Sprintf("第%d集", num)
		}
		out = append(out, EpisodeCandidate{
			EpisodeNum: num,
			Title:      title,
			// EpisodeID 编码弹幕接口所需的三个参数：mediaKey|videoId|videoType。
			EpisodeID: fmt.Sprintf("%s|%d|%d", mediaKey, videoID, videoType),
		})
	}
	return out, nil
}

func parseAiyifanEpisodeID(id string) (mediaKey, videoID, videoType string, ok bool) {
	raw := strings.Split(strings.TrimSpace(id), "|")
	if len(raw) != 3 {
		return "", "", "", false
	}
	mediaKey, videoID, videoType = strings.TrimSpace(raw[0]), strings.TrimSpace(raw[1]), strings.TrimSpace(raw[2])
	if mediaKey == "" || videoID == "" || videoType == "" {
		return "", "", "", false
	}
	return mediaKey, videoID, videoType, true
}

func (p *aiyifanProvider) FetchComments(ctx context.Context, ep EpisodeCandidate) ([]Comment, error) {
	mediaKey, videoID, videoType, ok := parseAiyifanEpisodeID(ep.EpisodeID)
	if !ok {
		return nil, fmt.Errorf("无效的分集标识")
	}
	data, err := p.call(ctx, http.MethodGet, "api/Video/GetBarrages", [][2]string{
		{"mediaKey", mediaKey},
		{"videoId", videoID},
		{"videoType", videoType},
	}, nil)
	if err != nil {
		return nil, err
	}
	var payload struct {
		List []struct {
			Contxt   string  `json:"contxt"`
			Content  string  `json:"content"`
			Second   float64 `json:"second"`
			Position int     `json:"position"`
			Color    string  `json:"color"`
			Good     int     `json:"good"`
		} `json:"list"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, err
	}
	out := make([]Comment, 0, len(payload.List))
	for _, row := range payload.List {
		text := strings.TrimSpace(firstNonEmpty(row.Contxt, row.Content))
		if text == "" || row.Second < 0 {
			continue
		}
		mode := ModeScroll
		if row.Position == 1 {
			mode = ModeTop
		}
		color, ok := parseHexColor(row.Color)
		if !ok {
			color = DefaultColorRGB
		}
		out = append(out, Comment{
			TimeSec: row.Second,
			Mode:    mode,
			Color:   color,
			Text:    text,
			Like:    row.Good,
		})
	}
	return out, nil
}
