package danmaku

import (
	"context"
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

type bilibiliProvider struct {
	hc             *http.Client
	buvidMu        sync.Mutex
	buvid3         string
	buvidRefreshed time.Time
}

func newBilibiliProvider(hc *http.Client) *bilibiliProvider {
	return &bilibiliProvider{hc: hc}
}

func (p *bilibiliProvider) Name() string        { return "bilibili" }
func (p *bilibiliProvider) DisplayName() string { return "哔哩哔哩" }

var (
	reBiliEpID = regexp.MustCompile(`/ep(\d+)`)
	reBiliSsID = regexp.MustCompile(`/ss(\d+)`)
)

func (p *bilibiliProvider) ensureBuvid(ctx context.Context) string {
	return p.fetchBuvid(ctx, false)
}

func (p *bilibiliProvider) refreshBuvid(ctx context.Context) string {
	return p.fetchBuvid(ctx, true)
}

func (p *bilibiliProvider) fetchBuvid(ctx context.Context, force bool) string {
	p.buvidMu.Lock()
	if !force && p.buvid3 != "" {
		b := p.buvid3
		p.buvidMu.Unlock()
		return b
	}
	if force && p.buvid3 != "" && time.Since(p.buvidRefreshed) < 25*time.Second {
		b := p.buvid3
		p.buvidMu.Unlock()
		return b
	}
	p.buvidMu.Unlock()

	st, _, body, err := httpGetBytes(ctx, p.hc, "https://api.bilibili.com/x/frontend/finger/spi", map[string]string{
		"Referer": "https://www.bilibili.com/",
		"Accept":  "application/json",
	}, 256<<10)
	if err == nil && st == http.StatusOK {
		var res struct {
			Data struct {
				B3 string `json:"b_3"`
			} `json:"data"`
		}
		if json.Unmarshal(body, &res) == nil && strings.TrimSpace(res.Data.B3) != "" {
			p.buvidMu.Lock()
			p.buvid3 = strings.TrimSpace(res.Data.B3)
			p.buvidRefreshed = time.Now()
			b := p.buvid3
			p.buvidMu.Unlock()
			return b
		}
	}
	p.buvidMu.Lock()
	b := p.buvid3
	p.buvidMu.Unlock()
	if b != "" {
		return b
	}
	return "infoc"
}

func (p *bilibiliProvider) headersWithCtx(ctx context.Context) map[string]string {
	return map[string]string{
		"Accept":  "application/json, text/plain, */*",
		"Referer": "https://www.bilibili.com/",
		"Cookie":  "buvid3=" + p.ensureBuvid(ctx),
	}
}

func (p *bilibiliProvider) headers() map[string]string {
	p.buvidMu.Lock()
	b := p.buvid3
	p.buvidMu.Unlock()
	if b == "" {
		b = "infoc"
	}
	return map[string]string{
		"Accept":          "application/json, text/plain, */*",
		"Accept-Language": "zh-CN,zh;q=0.9",
		"Referer":         "https://www.bilibili.com/",
		"Cookie":          "buvid3=" + b,
	}
}

func (p *bilibiliProvider) Search(ctx context.Context, keyword string) ([]AnimeCandidate, error) {
	// 并发搜 B 站番剧 (media_bangumi) 与影视/电影/电视剧 (media_ft)；热路径直接发请求，仅遇到 -412 时刷新 buvid3 重试一次
	searchTypes := []string{"media_bangumi", "media_ft"}
	var (
		mu  sync.Mutex
		out []AnimeCandidate
		wg  sync.WaitGroup
	)
	wg.Add(len(searchTypes))
	for _, stype := range searchTypes {
		go func(st string) {
			defer wg.Done()
			u := "https://api.bilibili.com/x/web-interface/search/type?search_type=" + st + "&keyword=" + url.QueryEscape(keyword)
			code, _, body, err := httpGetBytes(ctx, p.hc, u, p.headers(), 4<<20)
			if err != nil {
				return
			}
			var res struct {
				Code int `json:"code"`
				Data struct {
					Result []struct {
						Title          string `json:"title"`
						SeasonID       int64  `json:"season_id"`
						SeasonTypeName string `json:"season_type_name"`
						Pubtime        int64  `json:"pubtime"`
						EpSize         int    `json:"ep_size"`
					} `json:"result"`
				} `json:"data"`
			}
			if code == 412 || (code == http.StatusOK && json.Unmarshal(body, &res) == nil && res.Code == -412) {
				p.refreshBuvid(ctx)
				code, _, body, err = httpGetBytes(ctx, p.hc, u, p.headers(), 4<<20)
				if err != nil || code != http.StatusOK {
					return
				}
				if json.Unmarshal(body, &res) != nil || res.Code != 0 {
					return
				}
			} else if code != http.StatusOK || json.Unmarshal(body, &res) != nil || res.Code != 0 {
				return
			}
			var local []AnimeCandidate
			for _, it := range res.Data.Result {
				title := strings.TrimSpace(reHTMLTag.ReplaceAllString(it.Title, ""))
				if title == "" || it.SeasonID <= 0 {
					continue
				}
				mtype := "anime"
				if st == "media_ft" {
					switch strings.TrimSpace(it.SeasonTypeName) {
					case "电影":
						mtype = "movie"
					case "电视剧":
						mtype = "tv"
					case "综艺":
						mtype = "variety"
					default:
						if it.EpSize <= 1 {
							mtype = "movie"
						} else {
							mtype = "tv"
						}
					}
				}
				year := 0
				if it.Pubtime > 0 {
					year = unixYear(it.Pubtime)
				}
				local = append(local, AnimeCandidate{
					Provider:     "bilibili",
					ProviderName: "哔哩哔哩",
					ExternalID:   fmt.Sprintf("ss:%d", it.SeasonID),
					Title:        title,
					MediaType:    mtype,
					Year:         year,
					Season:       extractSeasonNumber(title),
					EpisodeCount: it.EpSize,
					Channel:      it.SeasonTypeName,
				})
			}
			if len(local) > 0 {
				mu.Lock()
				out = append(out, local...)
				mu.Unlock()
			}
		}(stype)
	}
	wg.Wait()
	return out, nil
}

func unixYear(sec int64) int {
	// 简单精确算 UTC+8 年份，避免额外引入或错位
	const secPerDay = 86400
	days := (sec + 8*3600) / secPerDay
	y := 1970
	for {
		d := int64(365)
		if (y%4 == 0 && y%100 != 0) || y%400 == 0 {
			d = 366
		}
		if days < d {
			return y
		}
		days -= d
		y++
	}
}

func (p *bilibiliProvider) ListEpisodes(ctx context.Context, cand AnimeCandidate) ([]EpisodeCandidate, error) {
	if catID, enID, site, ok := ParseKan360ExternalID(cand.ExternalID); ok {
		if len(cand.Episodes) > 0 {
			return cand.Episodes, nil
		}
		return ListKan360Episodes(ctx, p.hc, catID, enID, site)
	}
	queryParam := ""
	if strings.HasPrefix(cand.ExternalID, "ss:") {
		queryParam = "season_id=" + strings.TrimPrefix(cand.ExternalID, "ss:")
	} else if m := reBiliSsID.FindStringSubmatch(cand.PlayURL); len(m) >= 2 {
		queryParam = "season_id=" + m[1]
	} else if m := reBiliEpID.FindStringSubmatch(cand.PlayURL); len(m) >= 2 {
		queryParam = "ep_id=" + m[1]
	} else {
		queryParam = "season_id=" + cand.ExternalID
	}

	u := "https://api.bilibili.com/pgc/view/web/season?" + queryParam
	st, _, body, err := httpGetBytes(ctx, p.hc, u, p.headers(), 4<<20)
	if err != nil || st != http.StatusOK {
		return nil, err
	}
	var res struct {
		Code   int `json:"code"`
		Result struct {
			Episodes []struct {
				ID        int64  `json:"id"`
				CID       int64  `json:"cid"`
				Title     string `json:"title"`
				LongTitle string `json:"long_title"`
				Badge     string `json:"badge"`
				Duration  int    `json:"duration"` // 毫秒
				Link      string `json:"link"`
			} `json:"episodes"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &res); err != nil || res.Code != 0 {
		return nil, err
	}
	hasRegularEp := false
	for _, ep := range res.Result.Episodes {
		if ep.Duration >= 180000 {
			hasRegularEp = true
			break
		}
	}
	var out []EpisodeCandidate
	for idx, ep := range res.Result.Episodes {
		if ep.CID <= 0 {
			continue
		}
		if strings.Contains(ep.Badge, "预告") {
			continue
		}
		if hasRegularEp && ep.Duration > 0 && ep.Duration < 120000 {
			continue
		}
		epNum, _ := strconv.Atoi(strings.TrimSpace(ep.Title))
		if epNum <= 0 {
			epNum = extractEpisodeNumber(ep.Title + " " + ep.LongTitle)
		}
		if epNum <= 0 {
			epNum = idx + 1
		}
		title := strings.TrimSpace(ep.LongTitle)
		if title == "" {
			title = fmt.Sprintf("第%d集", epNum)
		}
		durSec := ep.Duration / 1000
		out = append(out, EpisodeCandidate{
			EpisodeNum:  epNum,
			Title:       title,
			EpisodeID:   fmt.Sprintf("cid:%d:%d", ep.CID, durSec),
			PlayURL:     ep.Link,
			DurationSec: durSec,
		})
	}
	return out, nil
}

func (p *bilibiliProvider) resolveCID(ctx context.Context, ep EpisodeCandidate) (int64, int) {
	if strings.HasPrefix(ep.EpisodeID, "cid:") {
		parts := strings.Split(ep.EpisodeID, ":")
		cid, _ := strconv.ParseInt(parts[1], 10, 64)
		dur := ep.DurationSec
		if len(parts) >= 3 && dur <= 0 {
			dur, _ = strconv.Atoi(parts[2])
		}
		return cid, dur
	}
	// 如果来自 360 聚合链接（如 https://www.bilibili.com/bangumi/play/ep12345）
	raw := ep.EpisodeID
	if raw == "" {
		raw = ep.PlayURL
	}
	if m := reBiliEpID.FindStringSubmatch(raw); len(m) >= 2 {
		epID, _ := strconv.ParseInt(m[1], 10, 64)
		u := "https://api.bilibili.com/pgc/view/web/season?ep_id=" + m[1]
		if st, _, body, err := httpGetBytes(ctx, p.hc, u, p.headers(), 4<<20); err == nil && st == http.StatusOK {
			var res struct {
				Result struct {
					Episodes []struct {
						ID       int64 `json:"id"`
						CID      int64 `json:"cid"`
						Duration int   `json:"duration"`
					} `json:"episodes"`
				} `json:"result"`
			}
			if json.Unmarshal(body, &res) == nil {
				for _, e := range res.Result.Episodes {
					if e.ID == epID && e.CID > 0 {
						return e.CID, e.Duration / 1000
					}
				}
				if len(res.Result.Episodes) > 0 {
					return res.Result.Episodes[0].CID, res.Result.Episodes[0].Duration / 1000
				}
			}
		}
	}
	return 0, 0
}

func (p *bilibiliProvider) FetchComments(ctx context.Context, ep EpisodeCandidate) ([]Comment, error) {
	cid, dur := p.resolveCID(ctx, ep)
	if cid <= 0 {
		return nil, fmt.Errorf("bilibili: missing cid for %q", ep.EpisodeID)
	}
	if dur <= 0 {
		dur = 1800
	}
	// B站 seg.so 每片 6 分钟（360 秒）
	segCount := int(math.Ceil(float64(dur) / 360.0))
	if segCount < 1 {
		segCount = 1
	}
	if segCount > 35 {
		segCount = 35
	}

	jobs := make(chan int, segCount)
	for i := 1; i <= segCount; i++ {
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
			for idx := range jobs {
				if ctx.Err() != nil {
					return
				}
				u := fmt.Sprintf("https://api.bilibili.com/x/v2/dm/web/seg.so?type=1&oid=%d&segment_index=%d", cid, idx)
				st, _, body, err := httpGetBytes(ctx, p.hc, u, p.headers(), 4<<20)
				if err != nil || st != http.StatusOK || len(body) == 0 {
					continue
				}
				parsed := parseBiliSegProtobuf(body)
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

// ---- 零依赖轻量 Protobuf wire 解析器（同时供 B站 seg.so 与爱奇艺新版分片共用） ----

type protoField struct {
	num    uint64
	varint uint64
	bytes  []byte
}

func readVarint(b []byte, off int) (uint64, int, bool) {
	var val uint64
	var shift uint
	for off < len(b) && shift < 64 {
		c := b[off]
		off++
		val |= uint64(c&0x7f) << shift
		if c&0x80 == 0 {
			return val, off, true
		}
		shift += 7
	}
	return 0, off, false
}

func parseProtoFields(b []byte) []protoField {
	var fields []protoField
	off := 0
	for off < len(b) {
		tag, next, ok := readVarint(b, off)
		if !ok || tag == 0 {
			break
		}
		off = next
		num := tag >> 3
		wire := tag & 7
		switch wire {
		case 0: // varint
			v, n2, ok2 := readVarint(b, off)
			if !ok2 {
				return fields
			}
			off = n2
			fields = append(fields, protoField{num: num, varint: v})
		case 1: // 64-bit
			if off+8 > len(b) {
				return fields
			}
			off += 8
		case 2: // length-delimited
			ln, n2, ok2 := readVarint(b, off)
			if !ok2 || int(ln) < 0 || n2+int(ln) > len(b) {
				return fields
			}
			fields = append(fields, protoField{num: num, bytes: b[n2 : n2+int(ln)]})
			off = n2 + int(ln)
		case 5: // 32-bit
			if off+4 > len(b) {
				return fields
			}
			off += 4
		default:
			return fields
		}
	}
	return fields
}

func protoString(fields []protoField, num uint64) string {
	for _, f := range fields {
		if f.num == num && len(f.bytes) > 0 {
			return string(f.bytes)
		}
	}
	return ""
}

// parseBiliSegProtobuf 解析 B 站 DmSegMobileReply: field 1 = repeated DanmakuElem
// DanmakuElem: field 2 = progress(ms), field 3 = mode, field 5 = color(uint32), field 7 = content(string), field 11 = weight
func parseBiliSegProtobuf(data []byte) []Comment {
	var out []Comment
	for _, f := range parseProtoFields(data) {
		if f.num != 1 || len(f.bytes) == 0 {
			continue
		}
		var (
			progressMs uint64
			mode       int = ModeScroll
			color      int = DefaultColorRGB
			content    string
			weight     int
		)
		for _, ef := range parseProtoFields(f.bytes) {
			switch ef.num {
			case 2:
				progressMs = ef.varint
			case 3:
				m := int(ef.varint)
				if m == ModeBottom || m == ModeTop {
					mode = m
				} else {
					mode = ModeScroll
				}
			case 5:
				if ef.varint > 0 && ef.varint <= 0xFFFFFF {
					color = int(ef.varint)
				}
			case 7:
				content = string(ef.bytes)
			case 11:
				weight = int(ef.varint)
			}
		}
		content = strings.TrimSpace(content)
		if content == "" {
			continue
		}
		out = append(out, Comment{
			TimeSec: float64(progressMs) / 1000.0,
			Mode:    mode,
			Color:   color,
			Text:    content,
			Like:    weight,
		})
	}
	return out
}
