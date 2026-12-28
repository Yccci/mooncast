package danmaku

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

// 接口字段参考 huangxd-/danmu_api 的 animeko.js 和 bahamut.js。
// 只在手动换源时搜索，分集与弹幕按需读取。
type animeSource struct {
	hc   *http.Client
	name string
}

func (p animeSource) Name() string        { return p.name }
func (p animeSource) DisplayName() string { return ProviderLabel(p.name) }

const animeAgent = "Yccci/mooncast/1.0 (https://github.com/Yccci/mooncast)"

func (p animeSource) request(ctx context.Context, endpoint string, payload []byte, target any) error {
	method := http.MethodGet
	if payload != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", animeAgent)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := p.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s HTTP %d", p.name, resp.StatusCode)
	}
	const maxSize = 12 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSize+1))
	if err != nil {
		return err
	}
	if len(data) > maxSize {
		return fmt.Errorf("%s 响应过大", p.name)
	}
	return json.Unmarshal(data, target)
}

func animeValidID(id string) bool {
	n, err := strconv.ParseUint(id, 10, 64)
	return err == nil && n != 0
}

func (p animeSource) candidate(id, title string) AnimeCandidate {
	return AnimeCandidate{
		Provider: p.name, ProviderName: p.DisplayName(), ExternalID: id,
		Title: strings.TrimSpace(title), MediaType: "anime",
	}
}

func (p animeSource) Search(ctx context.Context, keyword string) ([]AnimeCandidate, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, nil
	}
	if p.name == "bahamut" {
		return p.searchBahamut(ctx, keyword)
	}
	payload, err := json.Marshal(map[string]any{
		"keyword": keyword, "filter": map[string][]int{"type": {2}},
	})
	if err != nil {
		return nil, err
	}
	var result struct {
		Data []struct {
			ID     json.Number
			Name   string
			NameCN string `json:"name_cn"`
			Date   string
			Eps    int
		}
	}
	if err := p.request(ctx, "https://api.bgm.tv/v0/search/subjects?limit=20&offset=0", payload, &result); err != nil {
		return nil, err
	}
	var out []AnimeCandidate
	for _, row := range result.Data {
		c := p.candidate(row.ID.String(), firstNonEmpty(row.NameCN, row.Name))
		if !animeValidID(c.ExternalID) || c.Title == "" {
			continue
		}
		if len(row.Date) >= 4 {
			c.Year, _ = strconv.Atoi(row.Date[:4])
		}
		c.EpisodeCount = row.Eps
		out = append(out, c)
	}
	return out, nil
}

func (p animeSource) ListEpisodes(ctx context.Context, c AnimeCandidate) ([]EpisodeCandidate, error) {
	if !animeValidID(c.ExternalID) {
		return nil, fmt.Errorf("无效的作品 ID")
	}
	if p.name == "bahamut" {
		return p.bahamutEpisodes(ctx, c.ExternalID)
	}
	var result struct {
		Episodes []struct {
			EpisodeID json.Number
			Type      string
			Sort      json.Number
			Ep        json.Number
			NameCn    string
			Name      string
		}
	}
	if err := p.request(ctx, "https://api.animeko.org/v2/subjects/"+c.ExternalID, nil, &result); err != nil {
		return nil, err
	}
	var out []EpisodeCandidate
	for _, row := range result.Episodes {
		if row.Type != "MAIN" {
			continue
		}
		num := row.Sort.String()
		if num == "" || num == "0" {
			num = row.Ep.String()
		}
		out = appendAnimeEpisode(out, row.EpisodeID.String(), num, firstNonEmpty(row.NameCn, row.Name))
	}
	return sortedAnimeEpisodes(out), nil
}

func appendAnimeEpisode(out []EpisodeCandidate, id, number, title string) []EpisodeCandidate {
	n, err := strconv.ParseFloat(number, 64)
	if !animeValidID(id) || err != nil || !(n >= 1 && n <= 100000) || n != float64(int(n)) {
		return out
	}
	return append(out, EpisodeCandidate{
		EpisodeID: id, EpisodeNum: int(n), Title: strings.TrimSpace(fmt.Sprintf("第%d集 %s", int(n), title)),
	})
}

func sortedAnimeEpisodes(out []EpisodeCandidate) []EpisodeCandidate {
	sort.SliceStable(out, func(i, j int) bool { return out[i].EpisodeNum < out[j].EpisodeNum })
	return out
}

func (p animeSource) FetchComments(ctx context.Context, ep EpisodeCandidate) ([]Comment, error) {
	if !animeValidID(ep.EpisodeID) {
		return nil, fmt.Errorf("无效的分集 ID")
	}
	if p.name == "bahamut" {
		return p.bahamutComments(ctx, ep.EpisodeID)
	}
	var result struct {
		DanmakuList []struct {
			DanmakuInfo *struct {
				PlayTime float64
				Location string
				Color    int
				Text     string
			}
		}
	}
	if err := p.request(ctx, "https://api.animeko.org/v1/danmaku/"+ep.EpisodeID, nil, &result); err != nil {
		return nil, err
	}
	out := make([]Comment, 0, len(result.DanmakuList))
	for _, row := range result.DanmakuList {
		d := row.DanmakuInfo
		if d == nil || d.PlayTime < 0 || strings.TrimSpace(d.Text) == "" {
			continue
		}
		mode := ModeScroll
		switch d.Location {
		case "TOP":
			mode = ModeTop
		case "BOTTOM":
			mode = ModeBottom
		}
		color := d.Color
		if color == -1 {
			color = DefaultColorRGB
		}
		out = append(out, Comment{TimeSec: d.PlayTime / 1000, Mode: mode, Color: color, Text: d.Text})
	}
	return out, nil
}
