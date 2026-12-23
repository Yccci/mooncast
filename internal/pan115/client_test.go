package pan115

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNormalizeCookie(t *testing.T) {
	ck, err := NormalizeCookie("uid=u1; cid=c1; seid=s1; kid=k1; extra=1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ck, "UID=u1") || !strings.Contains(ck, "CID=c1") || !strings.Contains(ck, "SEID=s1") || !strings.Contains(ck, "KID=k1") {
		t.Fatalf("normalized cookie = %q", ck)
	}
	if _, err := NormalizeCookie("UID=only"); err == nil {
		t.Fatal("expected error for incomplete cookie")
	}
}

func TestParseShareURL(t *testing.T) {
	code, pwd, err := ParseShareURL("https://115.com/s/swabc123?password=ab12")
	if err != nil {
		t.Fatal(err)
	}
	if code != "swabc123" || pwd != "ab12" {
		t.Fatalf("code=%q pwd=%q", code, pwd)
	}
	if !IsShareURL("https://115cdn.com/s/swxyz") {
		t.Fatal("115cdn should match")
	}
	if !IsShareURL("https://anxia.com/s/swxyz") {
		t.Fatal("anxia should match")
	}
	if !IsShareURL("https://www.115.com/s/swxyz") {
		t.Fatal("www.115.com should match")
	}
	if !IsShareURL("https://www.115cdn.com/s/swxyz?password=ab12") {
		t.Fatal("www.115cdn.com should match")
	}
	if IsShareURL("https://pan.quark.cn/s/abc") {
		t.Fatal("quark url should not match")
	}
}

func TestLooksLikeFileID(t *testing.T) {
	if !LooksLikeFileID("2682901234567") {
		t.Fatal("numeric 115 id")
	}
	if LooksLikeFileID("a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4") {
		t.Fatal("quark-like fid")
	}
	if LooksLikeFileID("0") || LooksLikeFileID("12") {
		t.Fatal("too short")
	}
}

func TestInspectShareFiles(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/webapi/share/snap", func(w http.ResponseWriter, r *http.Request) {
		cid := r.URL.Query().Get("cid")
		if cid != "0" && cid != "" {
			_ = json.NewEncoder(w).Encode(map[string]any{"state": true, "data": map[string]any{"count": 0, "list": []any{}}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"state": true,
			"data": map[string]any{
				"count":     1,
				"shareinfo": map[string]any{"share_title": "测试影片"},
				"list": []map[string]any{
					{"fid": "10001", "cid": "0", "n": "ep01.mkv", "s": 1024, "fc": 1, "ico": "mkv", "pc": "pick1"},
				},
			},
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	c, err := NewClient(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.SetHTTPClient(srv.Client())
	c.http.Transport = rewriteHost(srv)
	if err := c.SetCookie(context.Background(), "UID=u; CID=c; SEID=s; KID=k"); err != nil {
		t.Fatal(err)
	}

	title, code, _, items, err := c.InspectShareFiles(context.Background(), "https://115.com/s/swtest?password=ab12", "")
	if err != nil {
		t.Fatal(err)
	}
	if title != "测试影片" || code != "swtest" {
		t.Fatalf("title=%q code=%q", title, code)
	}
	if len(items) != 1 || !items[0].IsVideo || items[0].FID != "10001" {
		t.Fatalf("items=%+v", items)
	}
}

func TestCheckSharePublic(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"state": true,
			"data":  map[string]any{"count": 1, "list": []map[string]any{{"s": 2048}}},
		})
	}))
	t.Cleanup(srv.Close)
	cli := srv.Client()
	cli.Transport = rewriteHost(srv)
	ok, reason, size := CheckSharePublic(context.Background(), cli, "https://115.com/s/swok?password=xx01", "")
	if !ok {
		t.Fatalf("not ok: %s", reason)
	}
	if size != 2048 {
		t.Fatalf("size=%d", size)
	}
}

func rewriteHost(srv *httptest.Server) http.RoundTripper {
	base := srv.Client().Transport
	if base == nil {
		base = http.DefaultTransport
	}
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		u := *req.URL
		su := strings.TrimRight(srv.URL, "/")
		req2 := req.Clone(req.Context())
		req2.URL, _ = req.URL.Parse(su + u.Path)
		if u.RawQuery != "" {
			req2.URL.RawQuery = u.RawQuery
		}
		req2.Host = req2.URL.Host
		return base.RoundTrip(req2)
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestQRStartAndPollConfirmed(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/1.0/web/1.0/token", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"state": 1,
			"data":  map[string]any{"uid": "qr-uid", "time": 1, "sign": "sig", "qrcode": "hello-115"},
		})
	})
	mux.HandleFunc("/get/status/", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"state": 1, "data": map[string]any{"status": 2}})
	})
	mux.HandleFunc("/app/1.0/web/1.0/login/qrcode", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"state": 1,
			"data": map[string]any{
				"cookie": map[string]string{"UID": "u1", "CID": "c1", "SEID": "s1", "KID": "k1"},
			},
		})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.RawQuery, "ct=ajax") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"state": true,
				"data":  map[string]any{"user_id": 99, "user_name": "测115", "vip": 1},
			})
			return
		}
		if strings.Contains(r.URL.Path, "index_info") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"state": true,
				"data": map[string]any{
					"space_info": map[string]any{
						"all_total": map[string]any{"size": 100},
						"all_use":   map[string]any{"size": 10},
					},
				},
			})
			return
		}
		io.WriteString(w, `{"state":true}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	c, _ := NewClient(nil, nil)
	c.SetHTTPClient(&http.Client{Transport: rewriteHost(srv)})
	start, err := c.StartCookieQRLogin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if start.Token == "" || !strings.HasPrefix(start.QRImage, "data:image/png") {
		t.Fatalf("bad start: %+v", start)
	}
	poll, err := c.PollCookieQRLogin(context.Background(), start.Token)
	if err != nil {
		t.Fatal(err)
	}
	if poll.Status != "confirmed" || poll.Profile == nil || poll.Profile.Nickname != "测115" {
		t.Fatalf("poll=%+v profile=%+v", poll, poll.Profile)
	}
}
