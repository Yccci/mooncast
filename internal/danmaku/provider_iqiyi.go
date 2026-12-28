package danmaku

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/andybalholm/brotli"
)

type iqiyiProvider struct {
	hc *http.Client
}

func newIqiyiProvider(hc *http.Client) *iqiyiProvider {
	return &iqiyiProvider{hc: hc}
}

func (p *iqiyiProvider) Name() string        { return "iqiyi" }
func (p *iqiyiProvider) DisplayName() string { return "爱奇艺" }

var (
	reIqiyiVID       = regexp.MustCompile(`v_([a-zA-Z0-9]+)`)
	reIqiyiNum       = regexp.MustCompile(`^\d{6,}$`)
	reIqiyiPlayTvid  = regexp.MustCompile(`tvid=(\d+)`)
	reXMLContent     = regexp.MustCompile(`<content>(.*?)</content>`)
	reXMLShowTime    = regexp.MustCompile(`<showTime>(.*?)</showTime>`)
	reXMLColor       = regexp.MustCompile(`<color>(.*?)</color>`)
	reXMLLike        = regexp.MustCompile(`<likeCount>(.*?)</likeCount>`)
)

func (p *iqiyiProvider) Search(ctx context.Context, keyword string) ([]AnimeCandidate, error) {
	u := "https://mesh.if.iqiyi.com/portal/lw/search/homePageV3?key=" + url.QueryEscape(keyword) + "&pageNum=1&pageSize=12"
	st, _, body, err := httpGetBytes(ctx, p.hc, u, map[string]string{
		"Accept":  "application/json",
		"Referer": "https://www.iqiyi.com/",
	}, 4<<20)
	if err != nil || st != http.StatusOK {
		return nil, err
	}

	var res struct {
		Data struct {
			Templates []struct {
				AlbumInfo *struct {
					Title   string `json:"title"`
					QipuID  int64  `json:"qipuId"`
					SiteID  string `json:"siteId"`
					Channel string `json:"channel"`
					PageURL string `json:"pageUrl"`
					Year    *struct {
						Value string `json:"value"`
					} `json:"year"`
					Videos []struct {
						QipuID  int64  `json:"qipuId"`
						Number  int    `json:"number"`
						Title   string `json:"title"`
						PageURL string `json:"pageUrl"`
					} `json:"videos"`
				} `json:"albumInfo"`
			} `json:"templates"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, err
	}

	var out []AnimeCandidate
	for _, tmpl := range res.Data.Templates {
		ai := tmpl.AlbumInfo
		if ai == nil || strings.TrimSpace(ai.Title) == "" || ai.QipuID <= 0 {
			continue
		}
		// 严格过滤爱奇艺站外跳转空壳卡（siteId != "iqiyi" 或 /common/redirect.html）与沉浸短视频（immersiveShort）
		if sid := strings.TrimSpace(ai.SiteID); sid != "" && !strings.EqualFold(sid, "iqiyi") {
			continue
		}
		pageURLLower := strings.ToLower(strings.TrimSpace(ai.PageURL))
		if strings.Contains(pageURLLower, "redirect.html") || strings.Contains(pageURLLower, "immersiveshort") {
			continue
		}
		// 严格过滤爱奇艺片花/短视频频道（实网探针发现第 2-4 条全是 channel="片花,10"）
		chLower := strings.ToLower(ai.Channel)
		if strings.Contains(chLower, "片花") || strings.Contains(chLower, "资讯") || strings.Contains(chLower, "娱乐") {
			continue
		}
		chName := strings.Split(ai.Channel, ",")[0]
		mtype := normalizeMediaType(chName)
		year := 0
		if ai.Year != nil {
			year, _ = strconv.Atoi(strings.TrimSpace(ai.Year.Value))
		}
		var eps []EpisodeCandidate
		for _, v := range ai.Videos {
			epID := strings.TrimSpace(v.PageURL)
			if v.QipuID > 0 {
				epID = strconv.FormatInt(v.QipuID, 10)
			}
			if epID == "" {
				continue
			}
			eps = append(eps, EpisodeCandidate{
				EpisodeNum: v.Number,
				Title:      strings.TrimSpace(v.Title),
				EpisodeID:  epID,
				PlayURL:    strings.TrimSpace(v.PageURL),
			})
		}
		if len(eps) == 0 && mtype == "movie" && strings.TrimSpace(ai.PageURL) != "" {
			eps = []EpisodeCandidate{
				{EpisodeNum: 1, Title: ai.Title, EpisodeID: strings.TrimSpace(ai.PageURL), PlayURL: strings.TrimSpace(ai.PageURL)},
			}
		}
		out = append(out, AnimeCandidate{
			Provider:     "iqiyi",
			ProviderName: "爱奇艺",
			ExternalID:   strconv.FormatInt(ai.QipuID, 10),
			PlayURL:      strings.TrimSpace(ai.PageURL),
			Title:        strings.TrimSpace(ai.Title),
			MediaType:    mtype,
			Year:         year,
			Season:       extractSeasonNumber(ai.Title),
			EpisodeCount: len(eps),
			Channel:      chName,
			Episodes:     eps,
		})
	}
	return out, nil
}

func createIqiyiSign(params map[string]string) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		if k != "sign" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys)+1)
	for _, k := range keys {
		parts = append(parts, k+"="+params[k])
	}
	parts = append(parts, "secret_key=howcuteitis")
	sum := md5.Sum([]byte(strings.Join(parts, "&")))
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

func (p *iqiyiProvider) fetchBaseInfoEpisodes(ctx context.Context, entityID string) ([]EpisodeCandidate, error) {
	params := map[string]string{
		"entity_id":   entityID,
		"device_id":   "qd5fwuaj4hunxxdgzwkcqmefeb3ww5hx",
		"auth_cookie": "",
		"user_id":     "0",
		"vip_type":    "-1",
		"vip_status":  "0",
		"conduit_id":  "",
		"pcv":         "13.082.22866",
		"app_version": "13.082.22866",
		"ext":         "",
		"app_mode":    "standard",
		"scale":       "100",
		"timestamp":   strconv.FormatInt(time.Now().UnixMilli(), 10),
		"src":         "pca_tvg",
		"os":          "",
		"ad_ext":      `{"r":"2.2.0-ares6-pure"}`,
	}
	params["sign"] = createIqiyiSign(params)
	q := url.Values{}
	for k, v := range params {
		q.Set(k, v)
	}
	u := "https://www.iqiyi.com/prelw/tvg/v2/lw/base_info?" + q.Encode()
	st, _, body, err := httpGetBytes(ctx, p.hc, u, map[string]string{
		"Accept":  "application/json",
		"Referer": "https://www.iqiyi.com/",
	}, 6<<20)
	if err != nil || st != http.StatusOK {
		return nil, err
	}

	var res struct {
		StatusCode int `json:"status_code"`
		Data       struct {
			Template struct {
				Tabs []struct {
					Blocks []struct {
						BkType string          `json:"bk_type"`
						Tag    string          `json:"tag"`
						Data   json.RawMessage `json:"data"`
					} `json:"blocks"`
				} `json:"tabs"`
			} `json:"template"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &res); err != nil || res.StatusCode != 0 || len(res.Data.Template.Tabs) == 0 {
		return nil, err
	}

	type epItem struct {
		ContentType      int             `json:"content_type"`
		PlayURL          string          `json:"play_url"`
		PageURL          string          `json:"page_url"`
		Title            string          `json:"title"`
		ShortDisplayName string          `json:"short_display_name"`
		AlbumOrder       json.RawMessage `json:"album_order"`
		Duration         string          `json:"duration"`
	}

	var out []EpisodeCandidate
	seen := make(map[string]struct{})
	appendEp := func(e epItem) {
		if e.ContentType != 0 && e.ContentType != 1 {
			return
		}
		m := reIqiyiPlayTvid.FindStringSubmatch(e.PlayURL)
		if len(m) < 2 {
			return
		}
		tvid := m[1]
		if _, dup := seen[tvid]; dup {
			return
		}
		seen[tvid] = struct{}{}
		title := strings.TrimSpace(e.ShortDisplayName)
		if title == "" {
			title = strings.TrimSpace(e.Title)
		}
		order := parseFlexibleInt(e.AlbumOrder)
		if order <= 0 {
			order = extractEpisodeNumber(title)
		}
		out = append(out, EpisodeCandidate{
			EpisodeNum:  order,
			Title:          title,
			alternateTitle: strings.TrimSpace(e.Title),
			EpisodeID:      tvid,
			PlayURL:     strings.TrimSpace(e.PageURL),
			DurationSec: parseColonTimeSec(e.Duration),
		})
	}

	for _, blk := range res.Data.Template.Tabs[0].Blocks {
		if blk.BkType == "video_list" && strings.Contains(blk.Tag, "episodes") {
			var wrap struct {
				Data []struct {
					Videos []struct {
						Data []epItem `json:"data"`
					} `json:"videos"`
				} `json:"data"`
			}
			if json.Unmarshal(blk.Data, &wrap) == nil {
				for _, grp := range wrap.Data {
					for _, vg := range grp.Videos {
						for _, ep := range vg.Data {
							appendEp(ep)
						}
					}
				}
			}
		} else if blk.BkType == "album_episodes" {
			var wrap struct {
				Data struct {
					Videos []epItem `json:"videos"`
				} `json:"data"`
			}
			if json.Unmarshal(blk.Data, &wrap) == nil {
				for _, ep := range wrap.Data.Videos {
					appendEp(ep)
				}
			}
		}
	}
	return out, nil
}

func (p *iqiyiProvider) ListEpisodes(ctx context.Context, cand AnimeCandidate) ([]EpisodeCandidate, error) {
	if catID, enID, site, ok := ParseKan360ExternalID(cand.ExternalID); ok {
		if len(cand.Episodes) > 0 {
			return cand.Episodes, nil
		}
		return ListKan360Episodes(ctx, p.hc, catID, enID, site)
	}
	if cand.MediaType == "movie" && len(cand.Episodes) > 0 {
		return cand.Episodes, nil
	}
	aid := strings.TrimSpace(cand.ExternalID)
	if reIqiyiNum.MatchString(aid) {
		if eps, err := p.fetchBaseInfoEpisodes(ctx, aid); err == nil && len(eps) > 0 {
			return eps, nil
		}
	}
	return cand.Episodes, nil
}

func (p *iqiyiProvider) decodeTvid(ctx context.Context, raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if reIqiyiNum.MatchString(s) {
		return s, nil
	}
	m := reIqiyiVID.FindStringSubmatch(s)
	if len(m) < 2 {
		return "", fmt.Errorf("iqiyi: cannot extract v_id from %q", raw)
	}
	vid := m[1]
	u := fmt.Sprintf("https://pcw-api.iq.com/api/decode/%s?platformId=3&modeCode=intl&langCode=sg", url.PathEscape(vid))
	st, _, body, err := httpGetBytes(ctx, p.hc, u, map[string]string{"Accept": "application/json"}, 1<<20)
	if err != nil || st != http.StatusOK {
		return "", fmt.Errorf("iqiyi decode status=%d err=%v", st, err)
	}
	var res struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return "", err
	}
	tvid := strings.Trim(strings.TrimSpace(string(res.Data)), "\"")
	if !reIqiyiNum.MatchString(tvid) {
		return "", fmt.Errorf("iqiyi decoded invalid tvid %q", tvid)
	}
	return tvid, nil
}

func (p *iqiyiProvider) FetchComments(ctx context.Context, ep EpisodeCandidate) ([]Comment, error) {
	tvid, err := p.decodeTvid(ctx, ep.EpisodeID)
	if err != nil && ep.PlayURL != "" {
		tvid, err = p.decodeTvid(ctx, ep.PlayURL)
	}
	if err != nil || tvid == "" {
		return nil, err
	}

	duration := ep.DurationSec
	if duration <= 0 {
		infoURL := "https://pcw-api.iqiyi.com/video/video/baseinfo/" + tvid
		if st, _, body, ierr := httpGetBytes(ctx, p.hc, infoURL, map[string]string{"Accept": "application/json"}, 2<<20); ierr == nil && st == http.StatusOK {
			var info struct {
				Data struct {
					DurationSec int `json:"durationSec"`
				} `json:"data"`
			}
			if json.Unmarshal(body, &info) == nil && info.Data.DurationSec > 0 {
				duration = info.Data.DurationSec
			}
		}
	}
	if duration <= 0 {
		duration = 2700 // 缺省按 45 分钟探测
	}

	const segDur = 300
	totalPages := int(math.Ceil(float64(duration) / float64(segDur)))
	if totalPages < 1 {
		totalPages = 1
	}
	if totalPages > 45 {
		totalPages = 45
	}

	padded := tvid
	for len(padded) < 4 {
		padded = "0" + padded
	}
	bulletPath := padded[len(padded)-4:len(padded)-2] + "/" + padded[len(padded)-2:]

	jobs := make(chan int, totalPages)
	for i := 1; i <= totalPages; i++ {
		jobs <- i
	}
	close(jobs)

	const workers = 4
	var (
		mu  sync.Mutex
		all []Comment
		wg  sync.WaitGroup
	)
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			for pageNo := range jobs {
				if ctx.Err() != nil {
					return
				}
				signSrc := fmt.Sprintf("%s_%d_%dcbzuw1259a", tvid, segDur, pageNo)
				sum := md5.Sum([]byte(signSrc))
				hexSum := hex.EncodeToString(sum[:])
				sign := hexSum[len(hexSum)-8:]
				segURL := fmt.Sprintf("https://cmts.iqiyi.com/bullet/%s/%s_%d_%d_%s.br",
					bulletPath, tvid, segDur, pageNo, sign)
				st, _, comp, err := httpGetBytes(ctx, p.hc, segURL, map[string]string{
					"Accept-Encoding": "identity",
				}, 4<<20)
				if err != nil || st != http.StatusOK || len(comp) == 0 {
					continue
				}
				raw, derr := io.ReadAll(io.LimitReader(brotli.NewReader(bytes.NewReader(comp)), 8<<20))
				if derr != nil || len(raw) == 0 {
					continue
				}
				var parsed []Comment
				if raw[0] == '<' {
					parsed = parseIqiyiXMLDanmu(string(raw))
				} else {
					parsed = parseIqiyiProtoDanmu(raw)
				}
				if len(parsed) > 0 {
					mu.Lock()
					all = append(all, parsed...)
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	return all, nil
}

func parseIqiyiXMLDanmu(xmlStr string) []Comment {
	contents := reXMLContent.FindAllStringSubmatch(xmlStr, -1)
	if len(contents) == 0 {
		return nil
	}
	times := reXMLShowTime.FindAllStringSubmatch(xmlStr, -1)
	colors := reXMLColor.FindAllStringSubmatch(xmlStr, -1)
	likes := reXMLLike.FindAllStringSubmatch(xmlStr, -1)

	out := make([]Comment, 0, len(contents))
	for i, cm := range contents {
		txt := strings.TrimSpace(cm[1])
		if txt == "" {
			continue
		}
		var t float64
		if i < len(times) {
			t, _ = strconv.ParseFloat(strings.TrimSpace(times[i][1]), 64)
		}
		color := DefaultColorRGB
		if i < len(colors) {
			if c, ok := parseHexColor(colors[i][1]); ok {
				color = c
			}
		}
		like := 0
		if i < len(likes) {
			like, _ = strconv.Atoi(strings.TrimSpace(likes[i][1]))
		}
		out = append(out, Comment{
			TimeSec: t,
			Mode:    ModeScroll,
			Color:   color,
			Text:    txt,
			Like:    like,
		})
	}
	return out
}

// parseIqiyiProtoDanmu 零依赖解析爱奇艺新版 Protobuf 分片（参考 danmu_api 字段定义：outer 6 -> block(1=time, 2=item(2=text, 6=time, 8=color, 14=like))）。
func parseIqiyiProtoDanmu(data []byte) []Comment {
	var out []Comment
	for _, f := range parseProtoFields(data) {
		if f.num != 6 || len(f.bytes) == 0 {
			continue
		}
		blockFields := parseProtoFields(f.bytes)
		blockTime := protoString(blockFields, 1)
		for _, bf := range blockFields {
			if bf.num != 2 || len(bf.bytes) == 0 {
				continue
			}
			item := parseProtoFields(bf.bytes)
			txt := strings.TrimSpace(protoString(item, 2))
			if txt == "" {
				continue
			}
			tsStr := protoString(item, 6)
			if tsStr == "" {
				tsStr = blockTime
			}
			t, _ := strconv.ParseFloat(tsStr, 64)
			color := DefaultColorRGB
			if c, ok := parseHexColor(protoString(item, 8)); ok {
				color = c
			}
			like, _ := strconv.Atoi(protoString(item, 14))
			out = append(out, Comment{
				TimeSec: t,
				Mode:    ModeScroll,
				Color:   color,
				Text:    txt,
				Like:    like,
			})
		}
	}
	return out
}
