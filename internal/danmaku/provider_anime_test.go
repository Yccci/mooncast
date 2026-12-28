package danmaku

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type animeTransport func(*http.Request) (*http.Response, error)

func (f animeTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestAnimeSourceChain(t *testing.T) {
	for _, tc := range []struct {
		name, search, detail, comments string
		mode, color                    int
	}{
		{
			"animeko",
			`{"data":[{"id":11,"name_cn":"测试番剧","date":"2024-01-01","eps":2}]}`,
			`{"episodes":[{"episodeId":10,"sort":1,"type":"SP"},{"episodeId":22,"sort":2,"type":"MAIN"},{"episodeId":21,"sort":1,"type":"MAIN"}]}`,
			`{"danmakuList":[{},{"danmakuInfo":{"playTime":1500,"location":"TOP","color":-1,"text":"测试"}}]}`,
			ModeTop, DefaultColorRGB,
		},
		{
			"bahamut",
			`{"anime":[{"video_sn":"11","title":"测试番剧"}]}`,
			`{"data":{"anime":{"episodes":{"0":[{"videoSn":"22","episode":"2"},{"videoSn":21,"episode":1},{"videoSn":23,"episode":"SP"}]}}}}`,
			`{"data":{"danmu":[{"time":15,"position":"2","color":"#ff1122","text":"测试"}]}}`,
			ModeBottom, 0xff1122,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			hc := &http.Client{Transport: animeTransport(func(req *http.Request) (*http.Response, error) {
				var body string
				switch req.Method + " " + req.URL.Path {
				case "POST /v0/search/subjects":
					payload, err := io.ReadAll(req.Body)
					if err != nil || !strings.Contains(string(payload), "测试番剧") {
						t.Fatal("缺少搜索词")
					}
					body = tc.search
				case "GET /mobile_app/anime/v1/search.php":
					if req.URL.Query().Get("kw") != "测试番剧" {
						t.Fatal("搜索词编码错误")
					}
					body = tc.search
				case "GET /v2/subjects/11":
					body = tc.detail
				case "GET /anime/v1/video.php":
					if req.URL.Query().Get("videoSn") != "11" {
						t.Fatal("错误的作品 ID")
					}
					body = tc.detail
				case "GET /v1/danmaku/22":
					body = tc.comments
				case "GET /anime/v1/danmu.php":
					if req.URL.Query().Get("videoSn") != "22" {
						t.Fatal("错误的分集 ID")
					}
					body = tc.comments
				default:
					t.Fatalf("unexpected request %s", req.URL)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			p := animeSource{hc: hc, name: tc.name}
			list, err := p.Search(ctx, "测试番剧")
			if err != nil || len(list) != 1 || list[0].Title != "测试番剧" || list[0].Provider != tc.name {
				t.Fatalf("search: %+v %v", list, err)
			}
			eps, err := p.ListEpisodes(ctx, list[0])
			if err != nil || len(eps) != 2 || eps[0].EpisodeNum != 1 || eps[1].EpisodeID != "22" {
				t.Fatalf("episodes: %+v %v", eps, err)
			}
			items, err := p.FetchComments(ctx, eps[1])
			want := Comment{TimeSec: 1.5, Mode: tc.mode, Color: tc.color, Text: "测试"}
			if err != nil || len(items) != 1 || items[0] != want {
				t.Fatalf("comments: %+v %v", items, err)
			}
			if _, err := p.ListEpisodes(ctx, AnimeCandidate{ExternalID: "../bad"}); err == nil {
				t.Fatal("accepted invalid ID")
			}
		})
	}
}
