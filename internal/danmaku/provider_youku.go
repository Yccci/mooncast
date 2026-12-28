package danmaku

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type youkuProvider struct {
	hc *http.Client

	tkMu      sync.Mutex
	mH5Tk     string
	mH5TkEnc  string
	tkExpires time.Time
}

func newYoukuProvider(hc *http.Client) *youkuProvider {
	return &youkuProvider{hc: hc}
}

func (p *youkuProvider) Name() string        { return "youku" }
func (p *youkuProvider) DisplayName() string { return "优酷" }

var (
	reYoukuID     = regexp.MustCompile(`id_([a-zA-Z0-9=]+)`)
	reYoukuVidQry = regexp.MustCompile(`[?&]vid=([a-zA-Z0-9=]+)`)
)

func (p *youkuProvider) Search(ctx context.Context, keyword string) ([]AnimeCandidate, error) {
	u := "https://search.youku.com/api/search?keyword=" + url.QueryEscape(keyword) + "&site=1&categories=0&ftype=0&ob=0&pg=1"
	st, _, body, err := httpGetBytes(ctx, p.hc, u, map[string]string{
		"Accept":  "application/json",
		"Referer": "https://www.youku.com/",
	}, 4<<20)
	if err != nil || st != http.StatusOK {
		return nil, err
	}

	var res struct {
		PageComponentList []struct {
			CommonData *struct {
				ShowID        string `json:"showId"`
				IsYouku       *int   `json:"isYouku"`
				HasYouku      *int   `json:"hasYouku"`
				LeftButtonDTO *struct {
					DisplayName string `json:"displayName"`
					Action      *struct {
						Value any `json:"value"`
					} `json:"action"`
				} `json:"leftButtonDTO"`
				TitleDTO struct {
					DisplayName string `json:"displayName"`
				} `json:"titleDTO"`
				Feature      string `json:"feature"`
				ReleaseYear  string `json:"releaseYear"`
				EpisodeTotal int    `json:"episodeTotal"`
			} `json:"commonData"`
		} `json:"pageComponentList"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, err
	}

	var out []AnimeCandidate
	seen := make(map[string]struct{})
	for _, comp := range res.PageComponentList {
		cd := comp.CommonData
		if cd == nil || strings.TrimSpace(cd.ShowID) == "" {
			continue
		}
		// 过滤优酷站外导流空壳卡（isYouku==0）、未上映资料卡（isYouku==-1）与无优酷正片资源卡（hasYouku==0 / 无播放动作）
		if cd.IsYouku != nil && *cd.IsYouku <= 0 {
			continue
		}
		if cd.HasYouku != nil && *cd.HasYouku == 0 {
			continue
		}
		if cd.LeftButtonDTO != nil {
			if strings.TrimSpace(cd.LeftButtonDTO.DisplayName) == "查看详情" {
				continue
			}
			if cd.LeftButtonDTO.Action != nil {
				v := cd.LeftButtonDTO.Action.Value
				if v == nil || strings.TrimSpace(fmt.Sprint(v)) == "" {
					continue
				}
			}
		}
		if _, dup := seen[cd.ShowID]; dup {
			continue
		}
		seen[cd.ShowID] = struct{}{}
		title := strings.TrimSpace(reHTMLTag.ReplaceAllString(cd.TitleDTO.DisplayName, ""))
		if title == "" {
			continue
		}
		year, _ := strconv.Atoi(strings.TrimSpace(cd.ReleaseYear))
		mtype := ""
		if strings.Contains(cd.Feature, "电影") {
			mtype = "movie"
		} else if strings.Contains(cd.Feature, "动漫") {
			mtype = "anime"
		} else if strings.Contains(cd.Feature, "电视剧") || strings.Contains(cd.Feature, "剧集") || cd.EpisodeTotal > 1 {
			mtype = "tv"
		}
		out = append(out, AnimeCandidate{
			Provider:     "youku",
			ProviderName: "优酷",
			ExternalID:   strings.TrimSpace(cd.ShowID),
			Title:        title,
			MediaType:    mtype,
			Year:         year,
			Season:       extractSeasonNumber(title),
			EpisodeCount: cd.EpisodeTotal,
			Channel:      cd.Feature,
		})
	}
	return out, nil
}

func (p *youkuProvider) ListEpisodes(ctx context.Context, cand AnimeCandidate) ([]EpisodeCandidate, error) {
	if catID, enID, site, ok := ParseKan360ExternalID(cand.ExternalID); ok {
		if len(cand.Episodes) > 0 {
			return cand.Episodes, nil
		}
		return ListKan360Episodes(ctx, p.hc, catID, enID, site)
	}
	if len(cand.Episodes) > 0 {
		return cand.Episodes, nil
	}
	showID := strings.TrimSpace(cand.ExternalID)
	if showID == "" {
		return nil, nil
	}
	var out []EpisodeCandidate
	for page := 1; page <= 5; page++ {
		if ctx.Err() != nil {
			break
		}
		u := fmt.Sprintf("https://openapi.youku.com/v2/shows/videos.json?client_id=53e6cc67237fc59a&package=com.huawei.hwvplayer.youku&ext=show&show_id=%s&page=%d&count=100",
			url.QueryEscape(showID), page)
		st, _, body, err := httpGetBytes(ctx, p.hc, u, map[string]string{"Accept": "application/json"}, 4<<20)
		if err != nil || st != http.StatusOK {
			if page == 1 {
				return nil, err
			}
			break
		}
		var res struct {
			Videos []struct {
				ID       string          `json:"id"`
				Title    string          `json:"title"`
				Seq      json.RawMessage `json:"seq"`
				Duration json.RawMessage `json:"duration"`
				Category string          `json:"category"`
				RcTitle  string          `json:"rc_title"`
			} `json:"videos"`
		}
		if err := json.Unmarshal(body, &res); err != nil {
			if page == 1 {
				return nil, err
			}
			break
		}
		for idx, v := range res.Videos {
			if v.ID == "" {
				continue
			}
			epNum := parseFlexibleInt(v.Seq)
			if epNum <= 0 {
				epNum = extractEpisodeNumber(v.Title)
			}
			if epNum <= 0 {
				epNum = (page-1)*100 + idx + 1
			}
			dur := parseFlexibleInt(v.Duration)
			playURL := fmt.Sprintf("https://v.youku.com/v_show/id_%s.html", v.ID)
			out = append(out, EpisodeCandidate{
				EpisodeNum:  epNum,
				Title:       strings.TrimSpace(v.Title),
				EpisodeID:   v.ID,
				PlayURL:     playURL,
				DurationSec: dur,
			})
		}
		if len(res.Videos) < 100 {
			break
		}
	}
	return out, nil
}

func extractYoukuVid(raw string) string {
	s := strings.TrimSpace(raw)
	if m := reYoukuID.FindStringSubmatch(s); len(m) >= 2 {
		return m[1]
	}
	if m := reYoukuVidQry.FindStringSubmatch(s); len(m) >= 2 {
		return m[1]
	}
	if strings.HasPrefix(s, "X") && !strings.Contains(s, "/") {
		return s
	}
	return ""
}

func (p *youkuProvider) getMtopToken(ctx context.Context) (string, string, error) {
	p.tkMu.Lock()
	if p.mH5Tk != "" && p.mH5TkEnc != "" && time.Now().Before(p.tkExpires) {
		a, b := p.mH5Tk, p.mH5TkEnc
		p.tkMu.Unlock()
		return a, b, nil
	}
	p.tkMu.Unlock()

	tkURL := "https://acs.youku.com/h5/mtop.com.youku.aplatform.weakget/1.0/?jsv=2.5.1&appKey=24679788"
	_, hdr, _, err := httpGetBytes(ctx, p.hc, tkURL, map[string]string{
		"User-Agent": "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/79.0.3945.88 Safari/537.36",
	}, 256<<10)
	if err != nil {
		return "", "", err
	}
	var tk, tkEnc string
	for _, sc := range hdr.Values("Set-Cookie") {
		if m := regexp.MustCompile(`_m_h5_tk=([^;]+)`).FindStringSubmatch(sc); len(m) >= 2 {
			tk = m[1]
		}
		if m := regexp.MustCompile(`_m_h5_tk_enc=([^;]+)`).FindStringSubmatch(sc); len(m) >= 2 {
			tkEnc = m[1]
		}
	}
	if tk == "" || tkEnc == "" {
		return "", "", fmt.Errorf("youku: failed to acquire _m_h5_tk")
	}
	p.tkMu.Lock()
	p.mH5Tk = tk
	p.mH5TkEnc = tkEnc
	p.tkExpires = time.Now().Add(20 * time.Minute)
	p.tkMu.Unlock()
	return tk, tkEnc, nil
}

func (p *youkuProvider) FetchComments(ctx context.Context, ep EpisodeCandidate) ([]Comment, error) {
	vid := extractYoukuVid(ep.EpisodeID)
	if vid == "" {
		vid = extractYoukuVid(ep.PlayURL)
	}
	if vid == "" {
		return nil, fmt.Errorf("youku: missing vid for %q", ep.EpisodeID)
	}

	dur := ep.DurationSec
	if dur <= 0 {
		u := fmt.Sprintf("https://openapi.youku.com/v2/videos/show.json?client_id=53e6cc67237fc59a&video_id=%s&package=com.huawei.hwvplayer.youku&ext=show", url.QueryEscape(vid))
		if st, _, body, err := httpGetBytes(ctx, p.hc, u, map[string]string{"Accept": "application/json"}, 1<<20); err == nil && st == http.StatusOK {
			var info struct {
				Duration json.RawMessage `json:"duration"`
			}
			if json.Unmarshal(body, &info) == nil {
				if f, ferr := strconv.ParseFloat(strings.Trim(string(info.Duration), "\""), 64); ferr == nil && f > 0 {
					dur = int(f)
				}
			}
		}
	}
	if dur <= 0 {
		dur = 2700
	}

	tk, tkEnc, err := p.getMtopToken(ctx)
	if err != nil {
		return nil, err
	}
	tkPrefix := tk
	if len(tkPrefix) > 32 {
		tkPrefix = tkPrefix[:32]
	}

	maxMat := dur/60 + 1
	mats := make([]int, 0, maxMat)
	for i := 0; i < maxMat; i++ {
		mats = append(mats, i)
	}
	mats = downsampleSegments(mats, 35)

	jobs := make(chan int, len(mats))
	for _, m := range mats {
		jobs <- m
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
			for mat := range jobs {
				if ctx.Err() != nil {
					return
				}
				nowMs := time.Now().UnixMilli()
				msgObj := map[string]any{
					"ctime":  nowMs,
					"ctype":  10004,
					"cver":   "v1.0",
					"guid":   "mooncast00000001",
					"mat":    mat,
					"mcount": 1,
					"pid":    0,
					"sver":   "3.1.0",
					"type":   1,
					"vid":    vid,
				}
				msgRaw, _ := json.Marshal(msgObj)
				msgB64 := base64.StdEncoding.EncodeToString(msgRaw)
				msgSignSum := md5.Sum([]byte(msgB64 + "MkmC9SoIw6xCkSKHhJ7b5D2r51kBiREr"))
				msgObj["msg"] = msgB64
				msgObj["sign"] = strings.ToLower(hex.EncodeToString(msgSignSum[:]))
				dataRaw, _ := json.Marshal(msgObj)

				tStr := strconv.FormatInt(time.Now().UnixMilli(), 10)
				topSignSum := md5.Sum([]byte(strings.Join([]string{tkPrefix, tStr, "24679788", string(dataRaw)}, "&")))
				q := url.Values{
					"jsv":      {"2.5.6"},
					"appKey":   {"24679788"},
					"t":        {tStr},
					"sign":     {strings.ToLower(hex.EncodeToString(topSignSum[:]))},
					"api":      {"mopen.youku.danmu.list"},
					"v":        {"1.0"},
					"type":     {"originaljson"},
					"dataType": {"jsonp"},
					"timeout":  {"20000"},
					"jsonpIncPrefix": {"utility"},
				}
				form := url.Values{"data": {string(dataRaw)}}.Encode()
				req, rerr := http.NewRequestWithContext(ctx, http.MethodPost,
					"https://acs.youku.com/h5/mopen.youku.danmu.list/1.0/?"+q.Encode(),
					strings.NewReader(form))
				if rerr != nil {
					continue
				}
				req.Header.Set("Cookie", fmt.Sprintf("_m_h5_tk=%s;_m_h5_tk_enc=%s;", tk, tkEnc))
				req.Header.Set("Referer", "https://v.youku.com")
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/79.0.3945.88 Safari/537.36")

				resp, derr := p.hc.Do(req)
				if derr != nil {
					continue
				}
				body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					continue
				}

				var outer struct {
					Data struct {
						Result string `json:"result"`
					} `json:"data"`
				}
				if json.Unmarshal(body, &outer) != nil || outer.Data.Result == "" {
					continue
				}
				var inner struct {
					Code json.RawMessage `json:"code"`
					Data struct {
						Result []struct {
							Playat    json.RawMessage `json:"playat"`
							Content   string          `json:"content"`
							Propertis string          `json:"propertis"`
						} `json:"result"`
					} `json:"data"`
				}
				if json.Unmarshal([]byte(outer.Data.Result), &inner) != nil || strings.Trim(strings.TrimSpace(string(inner.Code)), "\"") == "-1" {
					continue
				}
				local := make([]Comment, 0, len(inner.Data.Result))
				for _, it := range inner.Data.Result {
					txt := strings.TrimSpace(it.Content)
					if txt == "" {
						continue
					}
					ms := parseFlexibleInt(it.Playat)
					mode := ModeScroll
					color := DefaultColorRGB
					if it.Propertis != "" {
						var prop struct {
							Color json.RawMessage `json:"color"`
							Pos   int             `json:"pos"`
						}
						if json.Unmarshal([]byte(it.Propertis), &prop) == nil {
							if c := parseFlexibleInt(prop.Color); c > 0 && c <= 0xFFFFFF {
								color = c
							}
							if prop.Pos == 1 {
								mode = ModeTop
							} else if prop.Pos == 2 {
								mode = ModeBottom
							}
						}
					}
					local = append(local, Comment{
						TimeSec: float64(ms) / 1000.0,
						Mode:    mode,
						Color:   color,
						Text:    txt,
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
