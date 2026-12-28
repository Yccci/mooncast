package danmaku

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

type tencentProvider struct {
	hc *http.Client
}

func newTencentProvider(hc *http.Client) *tencentProvider {
	return &tencentProvider{hc: hc}
}

func (p *tencentProvider) Name() string        { return "tencent" }
func (p *tencentProvider) DisplayName() string { return "腾讯视频" }

var (
	reTencentVidURL   = regexp.MustCompile(`(?i)(?:/cover/[^/]+/|/page/|vid=)([a-z0-9]{11})(?:\.html|[?&#]|$)`)
	reTencentRawVid   = regexp.MustCompile(`^[a-zA-Z0-9]{11}$`)
	reTencentCoverCID = regexp.MustCompile(`(?i)/cover/([a-z0-9]{15})(?:\.html|/)`)
)

func (p *tencentProvider) Search(ctx context.Context, keyword string) ([]AnimeCandidate, error) {
	payload, _ := json.Marshal(map[string]any{
		"version":       "24072901",
		"filterValue":   "",
		"retry":         0,
		"query":         keyword,
		"pagenum":       0,
		"pagesize":      12,
		"queryFrom":     0,
		"searchDatakey": "",
		"transInfo":     "",
		"isneedQc":      true,
		"preQid":        "",
		"adClientInfo":  "",
		"extraInfo": map[string]string{
			"isNewMarkLabel":    "1",
			"multi_terminal_pc": "1",
		},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"https://pbaccess.video.qq.com/trpc.videosearch.mobile_search.MultiTerminalSearch/MbSearch?vplatform=2",
		bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", defaultBrowserUA)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://v.qq.com")
	req.Header.Set("Referer", "https://v.qq.com/")

	resp, err := p.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil || resp.StatusCode != http.StatusOK {
		return nil, err
	}

	var res struct {
		Data struct {
			NormalList struct {
				ItemList []struct {
					Doc struct {
						ID       string `json:"id"`
						DataType int    `json:"dataType"`
					} `json:"doc"`
					VideoInfo struct {
						Title        string          `json:"title"`
						Year         json.RawMessage `json:"year"`
						TypeName     string          `json:"typeName"`
						VideoType    int             `json:"videoType"`
						PlaySites    []struct {
							ShowName        string `json:"showName"`
							EnName          string `json:"enName"`
							EpisodeInfoList []struct {
								IsOnSite bool `json:"isOnSite"`
							} `json:"episodeInfoList"`
						} `json:"playSites"`
						EpisodeSites []struct {
							ShowName        string `json:"showName"`
							EnName          string `json:"enName"`
							EpisodeInfoList []struct {
								ID        string `json:"id"`
								Title     string `json:"title"`
								URL       string `json:"url"`
								DataType  int    `json:"dataType"`
								CheckUp   int    `json:"checkUpTime"`
								MarkLabel []struct {
									PrimeText string `json:"primeText"`
								} `json:"markLabelList"`
							} `json:"episodeInfoList"`
						} `json:"episodeSites"`
					} `json:"videoInfo"`
				} `json:"itemList"`
			} `json:"normalList"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, err
	}

	var out []AnimeCandidate
	for _, it := range res.Data.NormalList.ItemList {
		title := strings.TrimSpace(reHTMLTag.ReplaceAllString(it.VideoInfo.Title, ""))
		cid := strings.TrimSpace(it.Doc.ID)
		if title == "" || cid == "" {
			continue
		}
		// 过滤 UGC 解说短视频（dataType == 1）与腾讯全网外链空壳卡（cid 以 sdp 开头，如爱奇艺独播剧占位卡）
		if it.Doc.DataType != 0 && it.Doc.DataType != 2 {
			continue
		}
		if strings.HasPrefix(strings.ToLower(cid), "sdp") {
			continue
		}
		mtype := normalizeMediaType(it.VideoInfo.TypeName)
		year := parseFlexibleInt(it.VideoInfo.Year)

		var eps []EpisodeCandidate
		hasTencentSite := false
		for _, site := range it.VideoInfo.EpisodeSites {
			isQQ := strings.EqualFold(strings.TrimSpace(site.EnName), "qq") ||
				strings.Contains(site.ShowName, "腾讯") ||
				strings.Contains(strings.ToLower(site.ShowName), "qq")
			if site.ShowName != "" && !isQQ {
				continue
			}
			if isQQ {
				hasTencentSite = true
			}
			for _, ep := range site.EpisodeInfoList {
				isTrailer := false
				for _, ml := range ep.MarkLabel {
					if strings.Contains(ml.PrimeText, "预告") || strings.Contains(ml.PrimeText, "花絮") {
						isTrailer = true
						break
					}
				}
				if isTrailer {
					continue
				}
				vid := strings.TrimSpace(ep.ID)
				if vid == "" {
					vid = extractTencentVid(ep.URL)
				}
				if vid == "" {
					continue
				}
				epNum, _ := strconv.Atoi(strings.TrimSpace(ep.Title))
				if epNum <= 0 {
					epNum = extractEpisodeNumber(ep.Title)
				}
				eps = append(eps, EpisodeCandidate{
					EpisodeNum: epNum,
					Title:      strings.TrimSpace(ep.Title),
					EpisodeID:  vid,
					PlayURL:    ep.URL,
				})
			}
			if len(eps) > 0 {
				break
			}
		}
		if !hasTencentSite {
			for _, ps := range it.VideoInfo.PlaySites {
				if strings.EqualFold(strings.TrimSpace(ps.EnName), "qq") || strings.Contains(ps.ShowName, "腾讯") {
					hasTencentSite = true
					break
				}
			}
		}
		// 没有任何腾讯站内播放源的卡片直接过滤，防止把跳转外站的百科空壳放进候选
		if len(eps) == 0 && !hasTencentSite {
			continue
		}

		cand := AnimeCandidate{
			Provider:     "tencent",
			ProviderName: "腾讯视频",
			ExternalID:   cid,
			Title:        title,
			MediaType:    mtype,
			Year:         year,
			Season:       extractSeasonNumber(title),
			EpisodeCount: len(eps),
			Channel:      it.VideoInfo.TypeName,
			Episodes:     eps,
		}
		out = append(out, cand)
	}
	return out, nil
}

func (p *tencentProvider) ListEpisodes(ctx context.Context, cand AnimeCandidate) ([]EpisodeCandidate, error) {
	if catID, enID, site, ok := ParseKan360ExternalID(cand.ExternalID); ok {
		if len(cand.Episodes) > 0 {
			return cand.Episodes, nil
		}
		return ListKan360Episodes(ctx, p.hc, catID, enID, site)
	}
	// 电影仅当单条正片时直接复用，其余多集长番一律调腾讯 PageServer 拉全量正片（避免 search 只返回前 20 集）
	if len(cand.Episodes) == 1 && cand.MediaType == "movie" {
		return cand.Episodes, nil
	}
	full, err := p.fetchCoverEpisodes(ctx, cand.ExternalID)
	if err == nil && len(full) > 0 {
		return full, nil
	}
	if len(cand.Episodes) > 0 {
		return cand.Episodes, nil
	}
	return nil, err
}

func (p *tencentProvider) fetchCoverEpisodes(ctx context.Context, cid string) ([]EpisodeCandidate, error) {
	cid = strings.TrimSpace(cid)
	if cid == "" {
		return nil, nil
	}
	const mobileUA = "Mozilla/5.0 (iPhone; CPU iPhone OS 16_6 like Mac OS X) AppleWebKit/537.36 (KHTML, like Gecko) Version/16.6 Mobile/15E148 Safari/604.1"
	apiURL := "https://pbaccess.video.qq.com/trpc.universal_backend_service.page_server_rpc.PageServer/GetPageData?video_appid=3000010&vversion_name=8.2.96&vversion_platform=2"

	type pageResp struct {
		Ret  int `json:"ret"`
		Data struct {
			ModuleListDatas []struct {
				ModuleDatas []struct {
					ModuleParams map[string]string `json:"module_params"`
					ItemDataLists struct {
						ItemDatas []struct {
							ItemParams map[string]string `json:"item_params"`
						} `json:"item_datas"`
					} `json:"item_data_lists"`
				} `json:"module_datas"`
			} `json:"module_list_datas"`
		} `json:"data"`
	}

	callPage := func(pageCtx string) (*pageResp, error) {
		payload, _ := json.Marshal(map[string]any{
			"has_cache": 1,
			"page_params": map[string]any{
				"req_from":         "web_vsite",
				"page_id":          "vsite_episode_list",
				"page_type":        "detail_operation",
				"id_type":          "1",
				"page_size":        "",
				"cid":              cid,
				"vid":              "",
				"lid":              "",
				"page_num":         "",
				"page_context":     pageCtx,
				"detail_page_type": "1",
			},
		})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", mobileUA)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://v.qq.com")
		req.Header.Set("Referer", fmt.Sprintf("https://v.qq.com/x/cover/%s.html", cid))
		req.Header.Set("Accept", "application/json")
		resp, err := p.hc.Do(req)
		if err != nil {
			return nil, err
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("tencent page status=%d", resp.StatusCode)
		}
		var pr pageResp
		if err := json.Unmarshal(body, &pr); err != nil {
			return nil, err
		}
		return &pr, nil
	}

	var out []EpisodeCandidate
	seen := make(map[string]struct{})
	extractFrom := func(pr *pageResp) {
		if pr == nil {
			return
		}
		for _, mld := range pr.Data.ModuleListDatas {
			for _, md := range mld.ModuleDatas {
				for _, item := range md.ItemDataLists.ItemDatas {
					params := item.ItemParams
					vid := strings.TrimSpace(params["vid"])
					if vid == "" || params["is_trailer"] == "1" {
						continue
					}
					if _, dup := seen[vid]; dup {
						continue
					}
					seen[vid] = struct{}{}
					title := strings.TrimSpace(params["c_title_output"])
					if title == "" {
						title = strings.TrimSpace(params["title"])
					}
					epNum, _ := strconv.Atoi(strings.TrimSpace(params["title"]))
					if epNum <= 0 {
						epNum = extractEpisodeNumber(title)
					}
					dur, _ := strconv.Atoi(strings.TrimSpace(params["duration"]))
					out = append(out, EpisodeCandidate{
						EpisodeNum:  epNum,
						Title:          title,
						alternateTitle: strings.TrimSpace(params["title"]),
						EpisodeID:      vid,
						PlayURL:     fmt.Sprintf("https://v.qq.com/x/cover/%s/%s.html", cid, vid),
						DurationSec: dur,
					})
				}
			}
		}
	}

	initCtx := fmt.Sprintf("cid=%s&detail_page_type=1&req_from=web_vsite&req_from_second_type=&req_type=0", cid)
	first, err := callPage(initCtx)
	if err != nil || first == nil || first.Ret != 0 {
		return nil, err
	}
	extractFrom(first)

	// 若存在分集 tabs（如 1-30 / 31-60 ...），拉取前 15 个 tab 覆盖最多约 450 集
	var tabs []struct {
		PageContext string `json:"page_context"`
	}
	for _, mld := range first.Data.ModuleListDatas {
		for _, md := range mld.ModuleDatas {
			if rawTabs := md.ModuleParams["tabs"]; rawTabs != "" {
				_ = json.Unmarshal([]byte(rawTabs), &tabs)
				if len(tabs) > 0 {
					break
				}
			}
		}
		if len(tabs) > 0 {
			break
		}
	}
	for i, tab := range tabs {
		if i == 0 || i >= 15 || strings.TrimSpace(tab.PageContext) == "" {
			continue
		}
		if ctx.Err() != nil {
			break
		}
		if pr, perr := callPage(tab.PageContext); perr == nil && pr != nil && pr.Ret == 0 {
			extractFrom(pr)
		}
	}
	return out, nil
}

func extractTencentVid(raw string) string {
	s := strings.TrimSpace(raw)
	if reTencentRawVid.MatchString(s) {
		return s
	}
	if m := reTencentVidURL.FindStringSubmatch(s); len(m) >= 2 {
		return m[1]
	}
	return ""
}

func (p *tencentProvider) resolveVidFromURL(ctx context.Context, raw string) string {
	if v := extractTencentVid(raw); v != "" {
		return v
	}
	// 处理 360 电影返回的 https://v.qq.com/x/cover/<cid>.html（缺 vid），用 PageServer 取第一个正片 vid
	if m := reTencentCoverCID.FindStringSubmatch(raw); len(m) >= 2 {
		if eps, err := p.fetchCoverEpisodes(ctx, m[1]); err == nil && len(eps) > 0 {
			return eps[0].EpisodeID
		}
	}
	return ""
}

func (p *tencentProvider) FetchComments(ctx context.Context, ep EpisodeCandidate) ([]Comment, error) {
	vid := p.resolveVidFromURL(ctx, ep.EpisodeID)
	if vid == "" && ep.PlayURL != "" {
		vid = p.resolveVidFromURL(ctx, ep.PlayURL)
	}
	if vid == "" {
		return nil, fmt.Errorf("tencent: missing vid for %q", ep.EpisodeID)
	}

	baseURL := "https://dm.video.qq.com/barrage/base/" + vid
	st, _, body, err := httpGetBytes(ctx, p.hc, baseURL, map[string]string{"Accept": "application/json"}, 4<<20)
	if err != nil || st != http.StatusOK {
		return nil, err
	}

	var baseResp struct {
		SegmentIndex map[string]struct {
			SegmentName string `json:"segment_name"`
		} `json:"segment_index"`
	}
	if err := json.Unmarshal(body, &baseResp); err != nil || len(baseResp.SegmentIndex) == 0 {
		return nil, nil
	}

	type segKey struct {
		ms   int64
		name string
	}
	segs := make([]segKey, 0, len(baseResp.SegmentIndex))
	for k, v := range baseResp.SegmentIndex {
		if strings.TrimSpace(v.SegmentName) == "" {
			continue
		}
		ms, _ := strconv.ParseInt(k, 10, 64)
		segs = append(segs, segKey{ms: ms, name: v.SegmentName})
	}
	sort.Slice(segs, func(i, j int) bool { return segs[i].ms < segs[j].ms })

	// 均匀抽样分片（单集最多并发拉 60 片，2 小时电影每片 30s 覆盖均匀且 <2s 完成）
	segs = downsampleSegments(segs, 60)

	const workers = 4
	jobs := make(chan segKey, len(segs))
	for _, s := range segs {
		jobs <- s
	}
	close(jobs)

	var (
		mu  sync.Mutex
		all []Comment
		wg  sync.WaitGroup
	)
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			for seg := range jobs {
				if ctx.Err() != nil {
					return
				}
				segURL := fmt.Sprintf("https://dm.video.qq.com/barrage/segment/%s/%s", vid, seg.name)
				st2, _, sb, err2 := httpGetBytes(ctx, p.hc, segURL, map[string]string{"Accept": "application/json"}, 2<<20)
				if err2 != nil || st2 != http.StatusOK {
					continue
				}
				var segResp struct {
					BarrageList []struct {
						TimeOffset   json.RawMessage `json:"time_offset"`
						Content      string          `json:"content"`
						ContentStyle string          `json:"content_style"`
						UpCount      json.RawMessage `json:"up_count"`
					} `json:"barrage_list"`
				}
				if json.Unmarshal(sb, &segResp) != nil {
					continue
				}
				local := make([]Comment, 0, len(segResp.BarrageList))
				for _, item := range segResp.BarrageList {
					txt := strings.TrimSpace(item.Content)
					if txt == "" {
						continue
					}
					offsetMs := parseFlexibleInt(item.TimeOffset)
					mode := ModeScroll
					color := DefaultColorRGB
					if item.ContentStyle != "" {
						var style struct {
							Color          string   `json:"color"`
							GradientColors []string `json:"gradient_colors"`
							Position       int      `json:"position"`
						}
						if json.Unmarshal([]byte(item.ContentStyle), &style) == nil {
							if len(style.GradientColors) > 0 {
								if c, ok := parseHexColor(style.GradientColors[0]); ok {
									color = c
								}
							} else if style.Color != "" {
								if c, ok := parseHexColor(style.Color); ok {
									color = c
								}
							}
							if style.Position == 2 {
								mode = ModeTop
							} else if style.Position == 3 {
								mode = ModeBottom
							}
						}
					}
					local = append(local, Comment{
						TimeSec: float64(offsetMs) / 1000.0,
						Mode:    mode,
						Color:   color,
						Text:    txt,
						Like:    parseFlexibleInt(item.UpCount),
					})
				}
				if len(local) > 0 {
					mu.Lock()
					all = append(all, local...)
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	return all, nil
}

func parseHexColor(s string) (int, bool) {
	clean := strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(clean) != 6 {
		return 0, false
	}
	v, err := strconv.ParseInt(clean, 16, 32)
	if err != nil || v <= 0 {
		return 0, false
	}
	return int(v), true
}

func downsampleSegments[T any](in []T, maxN int) []T {
	if len(in) <= maxN || maxN <= 0 {
		return in
	}
	out := make([]T, 0, maxN)
	step := float64(len(in)-1) / float64(maxN-1)
	for i := 0; i < maxN; i++ {
		idx := int(float64(i)*step + 0.5)
		if idx >= len(in) {
			idx = len(in) - 1
		}
		out = append(out, in[idx])
	}
	return out
}
