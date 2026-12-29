package danmaku

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

type kan360Issue struct {
	Name, Period, Pubdate, URL string
	Duration                   json.RawMessage
}

type kan360VarietyResponse struct {
	Data struct {
		Tag      map[string]json.RawMessage
		Episodes []kan360Issue `json:"defaultepisode"`
	}
}

// 综艺默认只给近期片段，按 tag 中的年份取全年选集。限制长寿节目的请求数量。
func kan360Variety(ctx context.Context, hc *http.Client, base string, body []byte) ([]EpisodeCandidate, error) {
	var meta kan360VarietyResponse
	if err := json.Unmarshal(body, &meta); err != nil {
		return nil, err
	}
	var years []string
	for y := range meta.Data.Tag {
		if len(y) == 4 && parseEditionDate(y+"0101") != 0 {
			years = append(years, y)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(years)))
	if len(years) > 3 {
		years = years[:3]
	}
	rows := meta.Data.Episodes
	var lastErr error
	for _, y := range years {
		st, _, b, err := httpGetBytes(ctx, hc, base+"&year="+y, map[string]string{"Accept": "application/json"}, 4<<20)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			lastErr = err
			continue
		}
		if st != http.StatusOK {
			lastErr = fmt.Errorf("360 variety %s: HTTP %d", y, st)
			continue
		}
		var page kan360VarietyResponse
		if err := json.Unmarshal(b, &page); err != nil {
			lastErr = err
			continue
		}
		rows = append(rows, page.Data.Episodes...)
	}
	eps := kan360Issues(rows)
	if len(eps) == 0 {
		return nil, lastErr
	}
	return eps, nil
}

func kan360Issues(rows []kan360Issue) []EpisodeCandidate {
	// 同一日期被不同期号复用时，360 可能把整季标成首播日。
	issues := map[int]int{}
	var out []EpisodeCandidate
	seen := map[string]bool{}
	for _, r := range rows {
		link := strings.TrimSpace(r.URL)
		u, err := url.Parse(link)
		if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || seen[link] {
			continue
		}
		name := strings.TrimSpace(r.Name)
		date := parseEditionDate(r.Period)
		if date == 0 {
			date = parseEditionDate(r.Pubdate)
		}
		if name == "" && date == 0 {
			continue
		}
		seen[link] = true
		e := parseEdition(name)
		ep := EpisodeCandidate{Title: name, EpisodeNum: e.Issue, EpisodeID: link, PlayURL: link, DurationSec: parseFlexibleInt(r.Duration)}
		if date != 0 && e.Date == 0 {
			ep.alternateTitle = fmt.Sprintf("%08d期", date)
			if e.Issue > 0 {
				if old, ok := issues[date]; ok && old != e.Issue {
					issues[date] = -1
				} else {
					issues[date] = e.Issue
				}
			}
		}
		out = append(out, ep)
	}
	for i := range out {
		ep := &out[i]
		if ep.EpisodeNum > 0 && issues[parseEditionDate(ep.alternateTitle)] < 0 {
			ep.alternateTitle = ""
		}
		if ep.Title == "" {
			ep.Title = ep.alternateTitle
		}
	}
	return out
}
