package danmaku

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestKan360VarietyYear(t *testing.T) {
	hc := &http.Client{Transport: animeTransport(func(req *http.Request) (*http.Response, error) {
		q := req.URL.Query()
		if q.Get("site") != "qq" || q.Get("cat") != "3" {
			t.Fatal(req.URL)
		}
		body := `{"data":{"tag":{"2026":["11","10"]},"defaultepisode":[{"name":"预告：第7期上","url":"https://v.qq.com/preview"}]}}`
		if q.Get("year") == "2026" {
			body = `{"data":{"defaultepisode":[
{"period":"2026-10-10期","name":"第6期上：前一期","url":"https://v.qq.com/6"},
{"period":"2026-10-10期","name":"第7期上：泰国限定皮肤上线","url":"https://v.qq.com/7","duration":"5536"},
{"period":"2026-10-10期","name":"第7期下：追击","url":"https://v.qq.com/8"},
{"period":"2026-11-21期","name":"第7期上纯享","url":"https://v.qq.com/clip"},
{"name":"第7期上：重复","url":"https://v.qq.com/7"}]}}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	eps, err := ListKan360Episodes(context.Background(), hc, "3", "show", "qq")
	if err != nil || len(eps) != 5 {
		t.Fatalf("%v %+v", err, eps)
	}
	pq := ParseMatchQuery(MatchRequest{Title: "现在就出发 第四季", FileName: "2026.11.21.第7期上：泰国限定皮肤上线.mkv", MediaType: "variety"})
	ep, ok := PickTargetEpisode(eps, pq)
	if !ok || ep.PlayURL != "https://v.qq.com/7" || ep.DurationSec != 5536 {
		t.Fatalf("%+v", ep)
	}
}

func TestKan360VarietyKeepsReliableDate(t *testing.T) {
	eps := kan360Issues([]kan360Issue{{Name: "第7期上", Period: "2026-11-20期", URL: "https://v.qq.com/7"}})
	pq := ParseMatchQuery(MatchRequest{Title: "综艺", FileName: "2026.11.21.第7期上.mkv", MediaType: "variety"})
	if _, ok := PickTargetEpisode(eps, pq); ok {
		t.Fatal("accepted conflicting date")
	}
}
