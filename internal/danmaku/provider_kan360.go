package danmaku

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const defaultBrowserUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

func httpGetBytes(ctx context.Context, hc *http.Client, rawURL string, headers map[string]string, maxBytes int64) (int, http.Header, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("User-Agent", defaultBrowserUA)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	if maxBytes <= 0 {
		maxBytes = 8 << 20
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	return resp.StatusCode, resp.Header, body, err
}

func map360SiteToProvider(site string) string {
	switch strings.ToLower(strings.TrimSpace(site)) {
	case "qq":
		return "tencent"
	case "qiyi":
		return "iqiyi"
	case "imgo":
		return "mango"
	case "youku":
		return "youku"
	case "bilibili", "bili":
		return "bilibili"
	default:
		return ""
	}
}

func mapProviderTo360Site(provider string) string {
	switch provider {
	case "tencent":
		return "qq"
	case "iqiyi":
		return "qiyi"
	case "mango":
		return "imgo"
	case "youku":
		return "youku"
	case "bilibili":
		return "bilibili"
	default:
		return ""
	}
}

func map360CatToMediaType(catName, catID string) string {
	switch strings.TrimSpace(catName) {
	case "电影":
		return "movie"
	case "电视剧":
		return "tv"
	case "动漫":
		return "anime"
	case "综艺":
		return "variety"
	}
	switch strings.TrimSpace(catID) {
	case "1":
		return "movie"
	case "2":
		return "tv"
	case "3":
		return "variety"
	case "4":
		return "anime"
	}
	return ""
}

type kan360SearchRow struct {
	TitleTxt  string          `json:"titleTxt"`
	Title     string          `json:"title"`
	Year      json.RawMessage `json:"year"`
	CatName   string          `json:"cat_name"`
	CatID     json.RawMessage `json:"cat_id"`
	EnID      string          `json:"en_id"`
	Playlinks json.RawMessage `json:"playlinks"`
	Playlink  json.RawMessage `json:"playlink_sites"`
}

type kan360SearchResponse struct {
	Code int             `json:"code"`
	Data json.RawMessage `json:"data"`
}

// rows 兼容 360 影视搜索接口 data.longData 的两种形态：
// 有结果时是 {"rows":[...]}，无结果或瞬时波动时会直接返回空数组 []。
func (r kan360SearchResponse) rows() []kan360SearchRow {
	raw := bytes.TrimSpace(r.Data)
	if len(raw) == 0 || raw[0] != '{' {
		return nil
	}
	var data struct {
		LongData json.RawMessage `json:"longData"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil
	}
	ld := bytes.TrimSpace(data.LongData)
	if len(ld) == 0 {
		return nil
	}
	if ld[0] == '[' {
		var rows []kan360SearchRow
		if json.Unmarshal(ld, &rows) == nil {
			return rows
		}
		return nil
	}
	if ld[0] != '{' {
		return nil
	}
	var wrapped struct {
		Rows []kan360SearchRow `json:"rows"`
	}
	if json.Unmarshal(ld, &wrapped) != nil {
		return nil
	}
	return wrapped.Rows
}

func kan360SearchCandidates(rows []kan360SearchRow) []AnimeCandidate {
	var out []AnimeCandidate
	for _, row := range rows {
		title := strings.TrimSpace(row.TitleTxt)
		if title == "" {
			title = strings.TrimSpace(reHTMLTag.ReplaceAllString(row.Title, ""))
		}
		if title == "" {
			continue
		}
		year := parseFlexibleInt(row.Year)
		catID := strings.Trim(strings.TrimSpace(string(row.CatID)), "\"")
		mtype := map360CatToMediaType(row.CatName, catID)
		enID := strings.TrimSpace(row.EnID)

		// playlinks 可能是 map[site]url（电影）或 map[site][]url 或 map[site]any（剧集）
		var plMap map[string]json.RawMessage
		_ = json.Unmarshal(row.Playlinks, &plMap)
		if len(plMap) == 0 {
			var sites []string
			_ = json.Unmarshal(row.Playlink, &sites)
			plMap = make(map[string]json.RawMessage, len(sites))
			for _, s := range sites {
				plMap[s] = nil
			}
		}

		for site, rawLink := range plMap {
			prov := map360SiteToProvider(site)
			if prov == "" {
				continue
			}
			var singleURL string
			_ = json.Unmarshal(rawLink, &singleURL)
			singleURL = strings.TrimSpace(singleURL)

			extID := fmt.Sprintf("kan360:%s:%s:%s", catID, enID, site)
			cand := AnimeCandidate{
				Provider:     prov,
				ProviderName: ProviderLabel(prov),
				ExternalID:   extID,
				PlayURL:      singleURL,
				Title:        title,
				MediaType:    mtype,
				Year:         year,
				Season:       extractSeasonNumber(title),
				Channel:      row.CatName,
			}
			if mtype == "movie" && singleURL != "" {
				cand.EpisodeCount = 1
				cand.Episodes = []EpisodeCandidate{
					{EpisodeNum: 1, Title: title, EpisodeID: singleURL, PlayURL: singleURL},
				}
			}
			out = append(out, cand)
		}
	}
	return out
}

// SearchKan360 调用 360 影视聚合接口一次性查出多平台正片候选与年份/类型元数据。
// 360 偶发以 200 + 空 longData([]) 返回瞬时抖动；这里对空结果做有限重试，
// 既避免把抖动当「真无结果」缓存，也避免空数组触发上层熔断。
func SearchKan360(ctx context.Context, hc *http.Client, keyword string) ([]AnimeCandidate, error) {
	u := "https://api.so.360kan.com/index?force_v=1&kw=" + url.QueryEscape(keyword) + "&from=&pageno=1&v_ap=1&tab=all"
	const attempts = 3
	var lastErr error
	ok := false
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			timer := time.NewTimer(time.Duration(attempt) * 200 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}
		st, _, body, err := httpGetBytes(ctx, hc, u, map[string]string{
			"Accept":  "application/json",
			"Referer": "https://www.360kan.com/",
		}, 4<<20)
		if err != nil {
			lastErr = err
			continue
		}
		if st != http.StatusOK {
			lastErr = fmt.Errorf("360 search HTTP %d", st)
			continue
		}
		var resp kan360SearchResponse
		if err := json.Unmarshal(body, &resp); err != nil {
			lastErr = err
			continue
		}
		if resp.Code != 0 {
			lastErr = fmt.Errorf("360 search code %d", resp.Code)
			continue
		}
		ok = true
		if rows := resp.rows(); len(rows) > 0 {
			if cands := kan360SearchCandidates(rows); len(cands) > 0 {
				return cands, nil
			}
		}
	}
	if !ok && lastErr != nil {
		return nil, lastErr
	}
	return nil, nil
}

// ParseKan360ExternalID 解析 "kan360:<catID>:<enID>:<site>"。
func ParseKan360ExternalID(extID string) (catID, enID, site string, ok bool) {
	if !strings.HasPrefix(extID, "kan360:") {
		return "", "", "", false
	}
	parts := strings.Split(extID, ":")
	if len(parts) != 4 {
		return "", "", "", false
	}
	return parts[1], parts[2], parts[3], true
}

// ListKan360Episodes 拉取 360 影视详情页某站点的完整正片分集链接。
// 注意：360kan /v1/detail 若传入 end > 总集数 会直接返回 data: null，因此必须先查 allupinfo 总集数再分页拉取。
func ListKan360Episodes(ctx context.Context, hc *http.Client, catID, enID, site string) ([]EpisodeCandidate, error) {
	if catID == "" || enID == "" || site == "" {
		return nil, nil
	}
	metaURL := fmt.Sprintf("https://api.web.360kan.com/v1/detail?cat=%s&id=%s&site=%s",
		url.QueryEscape(catID), url.QueryEscape(enID), url.QueryEscape(site))
	st, _, body, err := httpGetBytes(ctx, hc, metaURL, map[string]string{"Accept": "application/json"}, 4<<20)
	if err != nil || st != http.StatusOK {
		return nil, err
	}

	var metaResp struct {
		Data struct {
			Title        string                     `json:"title"`
			AllUpInfo    map[string]json.RawMessage `json:"allupinfo"`
			Playlinks    map[string]json.RawMessage `json:"playlinks"`
			AllEpiDetail map[string][]struct {
				PlaylinkNum json.RawMessage `json:"playlink_num"`
				URL         string          `json:"url"`
				Name        string          `json:"name"`
			} `json:"allepidetail"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &metaResp); err != nil {
		return nil, err
	}

	total := parseFlexibleInt(metaResp.Data.AllUpInfo[site])
	if catID == "3" {
		eps, err := kan360Variety(ctx, hc, metaURL, body)
		if len(eps) > 0 || (err != nil && total <= 0 && len(metaResp.Data.AllEpiDetail[site]) == 0 && len(metaResp.Data.Playlinks[site]) == 0) {
			return eps, err
		}
	}
	// 电影（cat=1 或 total==0）：直接从 playlinks[site] 取正片链接
	if total <= 0 {
		if rawPL, ok := metaResp.Data.Playlinks[site]; ok && len(rawPL) > 0 {
			var link string
			if json.Unmarshal(rawPL, &link) == nil && strings.TrimSpace(link) != "" {
				link = strings.TrimSpace(link)
				return []EpisodeCandidate{
					{EpisodeNum: 1, Title: firstNonEmpty(strings.TrimSpace(metaResp.Data.Title), "正片"), EpisodeID: link, PlayURL: link},
				}, nil
			}
		}
		// 如果 metaResp 本身已附带 allepidetail 直接使用
		if list := metaResp.Data.AllEpiDetail[site]; len(list) > 0 {
			out := make([]EpisodeCandidate, 0, len(list))
			for idx, it := range list {
				link := strings.TrimSpace(it.URL)
				if link == "" {
					continue
				}
				epNum := parseFlexibleInt(it.PlaylinkNum)
				if epNum <= 0 {
					epNum = idx + 1
				}
				out = append(out, EpisodeCandidate{
					EpisodeNum: epNum,
					Title:      firstNonEmpty(strings.TrimSpace(it.Name), fmt.Sprintf("第%d集", epNum)),
					EpisodeID:  link,
					PlayURL:    link,
				})
			}
			return out, nil
		}
		return nil, nil
	}

	maxTotal := total
	if maxTotal > 1200 {
		maxTotal = 1200
	}
	const batchSize = 200
	var out []EpisodeCandidate
	for start := 1; start <= maxTotal; start += batchSize {
		end := start + batchSize - 1
		if end > maxTotal {
			end = maxTotal
		}
		u := fmt.Sprintf("https://api.web.360kan.com/v1/detail?cat=%s&id=%s&start=%d&end=%d&site=%s",
			url.QueryEscape(catID), url.QueryEscape(enID), start, end, url.QueryEscape(site))
		st2, _, body2, err2 := httpGetBytes(ctx, hc, u, map[string]string{"Accept": "application/json"}, 4<<20)
		if err2 != nil || st2 != http.StatusOK {
			break
		}
		var epResp struct {
			Data struct {
				AllEpiDetail map[string][]struct {
					PlaylinkNum json.RawMessage `json:"playlink_num"`
					URL         string          `json:"url"`
					Name        string          `json:"name"`
				} `json:"allepidetail"`
			} `json:"data"`
		}
		if json.Unmarshal(body2, &epResp) != nil {
			break
		}
		list := epResp.Data.AllEpiDetail[site]
		if len(list) == 0 {
			break
		}
		for idx, it := range list {
			link := strings.TrimSpace(it.URL)
			if link == "" {
				continue
			}
			epNum := parseFlexibleInt(it.PlaylinkNum)
			if epNum <= 0 {
				epNum = start + idx
			}
			out = append(out, EpisodeCandidate{
				EpisodeNum: epNum,
				Title:      firstNonEmpty(strings.TrimSpace(it.Name), fmt.Sprintf("第%d集", epNum)),
				EpisodeID:  link,
				PlayURL:    link,
			})
		}
	}
	return out, nil
}

func parseFlexibleInt(raw json.RawMessage) int {
	if len(raw) == 0 {
		return 0
	}
	var n int
	if json.Unmarshal(raw, &n) == nil {
		return n
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		n, _ = strconv.Atoi(strings.TrimSpace(s))
		return n
	}
	return 0
}
