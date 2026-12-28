package danmaku

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type mangoProvider struct {
	hc       *http.Client
	deviceID string
}

func newMangoProvider(hc *http.Client) *mangoProvider {
	sum := md5.Sum([]byte("mooncast-mango-did"))
	return &mangoProvider{
		hc:       hc,
		deviceID: hex.EncodeToString(sum[:]),
	}
}

func (p *mangoProvider) Name() string        { return "mango" }
func (p *mangoProvider) DisplayName() string { return "芒果TV" }

var reMangoURL = regexp.MustCompile(`/b/(\d+)/(\d+)`)

func (p *mangoProvider) Search(ctx context.Context, keyword string) ([]AnimeCandidate, error) {
	ts := strconv.FormatInt(time.Now().UnixMilli(), 10)
	seqSum := md5.Sum([]byte(p.deviceID + "." + ts))
	seqID := hex.EncodeToString(seqSum[:])

	u := fmt.Sprintf(
		"https://mobileso.bz.mgtv.com/aphone/search/rebirth/v2?q=%s&_support=10100001&device=23127PN0CC&osVersion=16&appVersion=9.3.3&did=%s&mac=%s&seqId=%s&ticket=&userId=0&osType=android&type=10&abroad=0",
		url.QueryEscape(keyword), p.deviceID, p.deviceID, seqID,
	)
	st, _, body, err := httpGetBytes(ctx, p.hc, u, map[string]string{
		"User-Agent": "Dalvik/2.1.0 (Linux; U; Android 16; 23127PN0CC Build/AP1A.240505.003)",
		"Accept":     "application/json",
	}, 4<<20)
	if err != nil || st != http.StatusOK {
		return nil, err
	}

	var res struct {
		Data struct {
			Contents []struct {
				Type string          `json:"type"`
				Data json.RawMessage `json:"data"`
			} `json:"contents"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, err
	}

	var out []AnimeCandidate
	for _, c := range res.Data.Contents {
		if c.Type != "mediaRebirthV2" {
			continue
		}
		var items []struct {
			Title   string `json:"title"`
			ClipID  string `json:"clipId"`
			Type    string `json:"typeName"`
			Year    string `json:"year"`
			PlayURL string `json:"url"`
		}
		if json.Unmarshal(c.Data, &items) != nil {
			continue
		}
		for _, it := range items {
			title := strings.TrimSpace(reHTMLTag.ReplaceAllString(it.Title, ""))
			if title == "" || strings.TrimSpace(it.ClipID) == "" {
				continue
			}
			y, _ := strconv.Atoi(strings.TrimSpace(it.Year))
			out = append(out, AnimeCandidate{
				Provider:     "mango",
				ProviderName: "芒果TV",
				ExternalID:   strings.TrimSpace(it.ClipID),
				PlayURL:      strings.TrimSpace(it.PlayURL),
				Title:        title,
				MediaType:    normalizeMediaType(it.Type),
				Year:         y,
				Season:       extractSeasonNumber(title),
				Channel:      it.Type,
			})
		}
	}
	return out, nil
}

func (p *mangoProvider) ListEpisodes(ctx context.Context, cand AnimeCandidate) ([]EpisodeCandidate, error) {
	if catID, enID, site, ok := ParseKan360ExternalID(cand.ExternalID); ok {
		if len(cand.Episodes) > 0 {
			return cand.Episodes, nil
		}
		return ListKan360Episodes(ctx, p.hc, catID, enID, site)
	}
	if len(cand.Episodes) > 0 {
		return cand.Episodes, nil
	}
	cid := strings.TrimSpace(cand.ExternalID)
	if cid == "" {
		return nil, nil
	}
	var out []EpisodeCandidate
	for page := 1; page <= 5; page++ {
		if ctx.Err() != nil {
			break
		}
		u := fmt.Sprintf("https://pcweb.api.mgtv.com/episode/list?collection_id=%s&page=%d&size=100&_support=10000000", url.QueryEscape(cid), page)
		st, _, body, err := httpGetBytes(ctx, p.hc, u, map[string]string{"Accept": "application/json"}, 4<<20)
		if err != nil || st != http.StatusOK {
			if page == 1 {
				return nil, err
			}
			break
		}
		var res struct {
			Data struct {
				List []struct {
					VideoID  string `json:"video_id"`
					T1       string `json:"t1"`
					T2       string `json:"t2"`
					Time     string `json:"time"`
					IsIntact string `json:"isIntact"`
					URL      string `json:"url"`
				} `json:"list"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &res); err != nil {
			if page == 1 {
				return nil, err
			}
			break
		}
		for idx, it := range res.Data.List {
			if it.VideoID == "" {
				continue
			}
			if it.IsIntact != "" && it.IsIntact != "1" {
				continue
			}
			epNum, _ := strconv.Atoi(strings.TrimSpace(it.T1))
			if epNum <= 0 {
				epNum = extractEpisodeNumber(it.T1 + " " + it.T2)
			}
			if epNum <= 0 {
				epNum = (page-1)*100 + idx + 1
			}
			playURL := fmt.Sprintf("https://www.mgtv.com/b/%s/%s.html", cid, it.VideoID)
			out = append(out, EpisodeCandidate{
				EpisodeNum:  epNum,
				Title:       strings.TrimSpace(it.T2),
				EpisodeID:   playURL,
				PlayURL:     playURL,
				DurationSec: parseColonTimeSec(it.Time),
			})
		}
		if len(res.Data.List) < 100 {
			break
		}
	}
	return out, nil
}

func parseColonTimeSec(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	parts := strings.Split(s, ":")
	total := 0
	for _, p := range parts {
		n, _ := strconv.Atoi(strings.TrimSpace(p))
		total = total*60 + n
	}
	return total
}

func (p *mangoProvider) FetchComments(ctx context.Context, ep EpisodeCandidate) ([]Comment, error) {
	raw := ep.EpisodeID
	if !reMangoURL.MatchString(raw) {
		raw = ep.PlayURL
	}
	m := reMangoURL.FindStringSubmatch(raw)
	if len(m) < 3 {
		return nil, fmt.Errorf("mango: cannot extract cid/vid from %q", raw)
	}
	cid, vid := m[1], m[2]

	dur := ep.DurationSec
	if dur <= 0 {
		u := fmt.Sprintf("https://pcweb.api.mgtv.com/video/info?cid=%s&vid=%s", cid, vid)
		if st, _, body, err := httpGetBytes(ctx, p.hc, u, map[string]string{"Accept": "application/json"}, 2<<20); err == nil && st == http.StatusOK {
			var info struct {
				Data struct {
					Info struct {
						Time string `json:"time"`
					} `json:"info"`
				} `json:"data"`
			}
			if json.Unmarshal(body, &info) == nil {
				dur = parseColonTimeSec(info.Data.Info.Time)
			}
		}
	}
	if dur <= 0 {
		dur = 2700
	}

	ctlURL := fmt.Sprintf("https://galaxy.bz.mgtv.com/getctlbarrage?version=8.1.39&abroad=0&uuid=&os=10.15.7&platform=0&mac=&vid=%s&pid=&cid=%s&ticket=", vid, cid)
	var segURLs []string
	if st, _, body, err := httpGetBytes(ctx, p.hc, ctlURL, map[string]string{"Accept": "application/json"}, 1<<20); err == nil && st == http.StatusOK {
		var ctl struct {
			Data struct {
				CDNList    string `json:"cdn_list"`
				CDNVersion string `json:"cdn_version"`
			} `json:"data"`
		}
		if json.Unmarshal(body, &ctl) == nil && ctl.Data.CDNList != "" && ctl.Data.CDNVersion != "" {
			host := strings.Split(ctl.Data.CDNList, ",")[0]
			totalSegs := int(math.Ceil(float64(dur) / 60.0))
			if totalSegs < 1 {
				totalSegs = 1
			}
			for i := 0; i < totalSegs; i++ {
				segURLs = append(segURLs, fmt.Sprintf("https://%s/%s/%d.json", host, ctl.Data.CDNVersion, i))
			}
		}
	}
	if len(segURLs) == 0 {
		for sec := 0; sec < dur; sec += 60 {
			segURLs = append(segURLs, fmt.Sprintf("https://galaxy.bz.mgtv.com/rdbarrage?vid=%s&cid=%s&time=%d", vid, cid, sec*1000))
		}
	}
	segURLs = downsampleSegments(segURLs, 45)

	jobs := make(chan string, len(segURLs))
	for _, u := range segURLs {
		jobs <- u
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
			for su := range jobs {
				if ctx.Err() != nil {
					return
				}
				st, _, body, err := httpGetBytes(ctx, p.hc, su, map[string]string{"Accept": "application/json"}, 2<<20)
				if err != nil || st != http.StatusOK {
					continue
				}
				var segResp struct {
					Data struct {
						Items []struct {
							Time       int64  `json:"time"`
							Content    string `json:"content"`
							V2Position int    `json:"v2_position"`
							V2UpCount  int    `json:"v2_up_count"`
							V2Color    *struct {
								ColorLeft *struct {
									R int `json:"r"`
									G int `json:"g"`
									B int `json:"b"`
								} `json:"color_left"`
							} `json:"v2_color"`
						} `json:"items"`
					} `json:"data"`
				}
				if json.Unmarshal(body, &segResp) != nil {
					continue
				}
				local := make([]Comment, 0, len(segResp.Data.Items))
				for _, it := range segResp.Data.Items {
					txt := strings.TrimSpace(it.Content)
					if txt == "" {
						continue
					}
					mode := ModeScroll
					if it.V2Position == 1 {
						mode = ModeTop
					} else if it.V2Position == 2 {
						mode = ModeBottom
					}
					color := DefaultColorRGB
					if it.V2Color != nil && it.V2Color.ColorLeft != nil {
						cl := it.V2Color.ColorLeft
						v := ((cl.R & 0xFF) << 16) | ((cl.G & 0xFF) << 8) | (cl.B & 0xFF)
						if v > 0 {
							color = v
						}
					}
					local = append(local, Comment{
						TimeSec: float64(it.Time) / 1000.0,
						Mode:    mode,
						Color:   color,
						Text:    txt,
						Like:    it.V2UpCount,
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
