package danmaku

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
)

const bahamutAPI = "https://api.gamer.com.tw"

func (p animeSource) searchBahamut(ctx context.Context, keyword string) ([]AnimeCandidate, error) {
	var result struct {
		Anime []struct {
			VideoSN json.Number `json:"video_sn"`
			Title   string
		}
	}
	if err := p.request(ctx, bahamutAPI+"/mobile_app/anime/v1/search.php?kw="+url.QueryEscape(keyword), nil, &result); err != nil {
		return nil, err
	}
	var out []AnimeCandidate
	for _, row := range result.Anime {
		c := p.candidate(row.VideoSN.String(), row.Title)
		if animeValidID(c.ExternalID) && c.Title != "" {
			out = append(out, c)
		}
	}
	return out, nil
}

func (p animeSource) bahamutEpisodes(ctx context.Context, id string) ([]EpisodeCandidate, error) {
	var result struct {
		Data struct {
			Anime struct {
				Episodes map[string][]struct {
					VideoSn json.Number
					Episode json.RawMessage
				}
			}
		}
	}
	if err := p.request(ctx, bahamutAPI+"/anime/v1/video.php?videoSn="+id, nil, &result); err != nil {
		return nil, err
	}
	groups := result.Data.Anime.Episodes
	rows := groups["0"]
	if len(groups) == 1 && rows == nil {
		for _, group := range groups {
			rows = group
		}
	}
	var out []EpisodeCandidate
	for _, row := range rows {
		out = appendAnimeEpisode(out, row.VideoSn.String(), strings.Trim(string(row.Episode), "\""), "")
	}
	return sortedAnimeEpisodes(out), nil
}

func (p animeSource) bahamutComments(ctx context.Context, id string) ([]Comment, error) {
	var result struct {
		Data struct {
			Danmu []struct {
				Time     json.Number
				Position json.Number
				Color    string
				Text     string
			}
		}
	}
	if err := p.request(ctx, bahamutAPI+"/anime/v1/danmu.php?geo=TW%2CHK&videoSn="+id, nil, &result); err != nil {
		return nil, err
	}
	out := make([]Comment, 0, len(result.Data.Danmu))
	for _, row := range result.Data.Danmu {
		t, err := row.Time.Float64()
		if err != nil || t < 0 || strings.TrimSpace(row.Text) == "" {
			continue
		}
		mode := ModeScroll
		switch row.Position.String() {
		case "1":
			mode = ModeTop
		case "2":
			mode = ModeBottom
		}
		color, err := strconv.ParseUint(strings.TrimPrefix(row.Color, "#"), 16, 24)
		if err != nil {
			color = DefaultColorRGB
		}
		out = append(out, Comment{TimeSec: t / 10, Mode: mode, Color: int(color), Text: row.Text})
	}
	return out, nil
}
