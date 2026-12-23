package pan115

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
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
	dirty := "https://115cdn.com/s/swlhgkr3h33?password=pa51%20%E6%8F%90%E5%8F%96%E7%A0%81:%20pa51"
	code, pwd, err = ParseShareURL(dirty)
	if err != nil {
		t.Fatal(err)
	}
	if code != "swlhgkr3h33" || pwd != "pa51" {
		t.Fatalf("dirty url code=%q pwd=%q", code, pwd)
	}
	if NormalizeReceiveCode("pa51 提取码: pa51") != "pa51" {
		t.Fatal("normalize dirty receive code")
	}
	clean, _, _, err := CanonicalShareURL(dirty)
	if err != nil || clean != "https://115cdn.com/s/swlhgkr3h33?password=pa51" {
		t.Fatalf("canonical=%q err=%v", clean, err)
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

func TestInspectShareFilesDirtyPasswordNumericCID(t *testing.T) {
	const folderID = "3019413153448206668"
	mux := http.NewServeMux()
	mux.HandleFunc("/webapi/share/snap", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("receive_code") != "pa51" {
			_ = json.NewEncoder(w).Encode(map[string]any{"state": false, "error": "访问码错误", "errno": 4100008, "data": map[string]any{}})
			return
		}
		cid := r.URL.Query().Get("cid")
		if cid == "0" || cid == "" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"state": true,
				"data": map[string]any{
					"count":     1,
					"shareinfo": map[string]any{"share_title": "凡人修仙传"},
					"list": []map[string]any{
						{"cid": folderID, "pid": "0", "n": "凡人修仙传", "s": 0, "fc": 0},
					},
				},
			})
			return
		}
		_, _ = io.WriteString(w, `{"state":true,"data":{"count":1,"list":[{"fid":"3019443868571279910","cid":3019413153448206668,"pid":null,"n":"S01E01.mp4","s":1024,"fc":1,"ico":"mp4","pc":null}]}}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	c, err := NewClient(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.SetHTTPClient(&http.Client{Transport: rewriteHost(srv)})

	dirty := "https://115cdn.com/s/swlhgkr3h33?password=pa51%20%E6%8F%90%E5%8F%96%E7%A0%81:%20pa51"
	title, code, _, items, err := c.InspectShareFiles(context.Background(), dirty, "pa51 提取码: pa51")
	if err != nil {
		t.Fatal(err)
	}
	if title != "凡人修仙传" || code != "swlhgkr3h33" {
		t.Fatalf("title=%q code=%q", title, code)
	}
	if len(items) != 1 || !items[0].IsVideo || items[0].FID != "3019443868571279910" {
		t.Fatalf("items=%+v", items)
	}
}

func TestLiveInspectSanitized(t *testing.T) {
	if os.Getenv("MOONCAST_LIVE_115") == "" {
		t.Skip("set MOONCAST_LIVE_115=1 to hit 115 share snap")
	}
	c, err := NewClient(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	dirty := "https://115cdn.com/s/swlhgkr3h33?password=pa51%20%E6%8F%90%E5%8F%96%E7%A0%81:%20pa51"
	title, code, _, items, err := c.InspectShareFiles(context.Background(), dirty, "pa51 提取码: pa51")
	if err != nil {
		t.Fatal(err)
	}
	if code != "swlhgkr3h33" || len(items) == 0 || !items[0].IsVideo {
		t.Fatalf("title=%q code=%q n=%d items=%+v", title, code, len(items), items)
	}
	t.Logf("dirty-url title=%s files=%d first=%s", title, len(items), items[0].FileName)

	title2, _, _, items2, err := c.InspectShareFiles(context.Background(), "https://115cdn.com/s/swhqwhw36c8?password=bc57", "")
	if err != nil {
		t.Fatal(err)
	}
	videos := 0
	for _, it := range items2 {
		if it.IsVideo {
			videos++
		}
	}
	if videos < 2 {
		t.Fatalf("fanren videos=%d title=%s", videos, title2)
	}
	t.Logf("fanren title=%s videos=%d", title2, videos)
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

func TestCreateFolderNumericCIDAndEmptyList(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/files/add", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"state":true,"errno":"0","cid":3019413153448206668,"cname":"sess"}`)
	})
	mux.HandleFunc("/files", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"state":true,"count":0,"data":""}`)
	})
	c := testClient(t, mux)
	folder, err := c.CreateFolder(context.Background(), "0", "sess")
	if err != nil {
		t.Fatal(err)
	}
	if folder.ID != "3019413153448206668" {
		t.Fatalf("cid=%q", folder.ID)
	}
	items, err := c.ListFiles(context.Background(), folder.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("items=%v", items)
	}
}

func TestGetFileInfoNumericID(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/files/get_info", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"state":true,"data":[{"file_id":3019443868571279910,"file_name":"ep01.mkv","file_size":1024,"pick_code":"pc01","file_category":"1"}]}`)
	})
	c := testClient(t, mux)
	info, err := c.GetFileInfo(context.Background(), "3019443868571279910")
	if err != nil {
		t.Fatal(err)
	}
	if info.ID != "3019443868571279910" || info.Name != "ep01.mkv" || info.Size != 1024 {
		t.Fatalf("info=%+v", info)
	}
}

func TestResolveDownloadWebAPIAndSizeLimitFallback(t *testing.T) {
	var chromeHits int
	mux := http.NewServeMux()
	mux.HandleFunc("/files/get_info", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"state":true,"data":[{"file_id":"10001","file_name":"ep01.mkv","file_size":9999999999,"pick_code":"pc01"}]}`)
	})
	mux.HandleFunc("/files/download", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"state":false,"errno":50028,"error":"文件大小超出限制，请用电脑端下载"}`)
	})
	mux.HandleFunc("/app/chrome/downurl", func(w http.ResponseWriter, r *http.Request) {
		chromeHits++
		_, _ = io.WriteString(w, `{"state":true,"data":"not-valid-cipher"}`)
	})
	c := testClient(t, mux)
	_, err := c.ResolveDownload(context.Background(), "10001", "")
	if err == nil {
		t.Fatal("expected chrome decrypt failure")
	}
	if chromeHits != 1 {
		t.Fatalf("chrome hits=%d", chromeHits)
	}
}

func TestResolveDownloadDirectFileURL(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/files/get_info", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"state":true,"data":[{"file_id":"10001","file_name":"s.mp4","file_size":12,"pick_code":"pc01"}]}`)
	})
	mux.HandleFunc("/files/download", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"state":true,"file_url":"https://cdn.115.com/a.mp4","file_name":"s.mp4","file_size":12}`)
	})
	c := testClient(t, mux)
	dl, err := c.ResolveDownload(context.Background(), "10001", "")
	if err != nil {
		t.Fatal(err)
	}
	if dl.URL != "https://cdn.115.com/a.mp4" || dl.FileName != "s.mp4" {
		t.Fatalf("dl=%+v", dl)
	}
}

func TestSaveShareFilesCDNReceive(t *testing.T) {
	var got url.Values
	mux := http.NewServeMux()
	mux.HandleFunc("/webapi/share/receive", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		got = r.PostForm
		_, _ = io.WriteString(w, `{"state":true,"errno":0}`)
	})
	mux.HandleFunc("/files", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"state":true,"count":1,"data":[{"fid":"20001","cid":"9","n":"ep01.mkv","s":10,"fc":1,"pc":"x"}]}`)
	})
	c := testClient(t, mux)
	ids, err := c.SaveShareFiles(context.Background(), "swcode", "pa51", "9", []ShareFileItem{{FID: "10001", FileName: "ep01.mkv"}})
	if err != nil {
		t.Fatal(err)
	}
	if got.Get("share_code") != "swcode" || got.Get("receive_code") != "pa51" || got.Get("file_id") != "10001" || got.Get("cid") != "9" || got.Get("is_check") != "0" {
		t.Fatalf("form=%v", got)
	}
	if len(ids) != 1 || ids[0] != "20001" {
		t.Fatalf("ids=%v", ids)
	}
}

func TestSaveShareFilesDuplicateReceive(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/webapi/share/receive", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"state":false,"errno":4100024,"error":"文件已接收，无需重复接收"}`)
	})
	mux.HandleFunc("/files", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"state":true,"count":1,"data":[{"fid":"20002","n":"a.mkv","fc":1}]}`)
	})
	c := testClient(t, mux)
	ids, err := c.SaveShareFiles(context.Background(), "swcode", "pa51", "9", []ShareFileItem{{FID: "1"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != "20002" {
		t.Fatalf("ids=%v", ids)
	}
}

func TestSharePlayRememberAndResolve(t *testing.T) {
	var hits int
	mux := http.NewServeMux()
	mux.HandleFunc("/files/get_info", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"state":false,"errno":20018,"error":"文件不存在"}`)
	})
	mux.HandleFunc("/app/share/downurl", func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = io.WriteString(w, `{"state":true,"data":"not-valid-cipher"}`)
	})
	c := testClient(t, mux)
	c.RememberSharePlay("swcode", "pa51", "10001", "ep01.mkv", 12)
	_, err := c.ResolveDownload(context.Background(), "10001", "")
	if err == nil {
		t.Fatal("expected decrypt failure after share downurl")
	}
	if hits != 1 {
		t.Fatalf("share downurl hits=%d", hits)
	}
}

func testClient(t *testing.T, mux *http.ServeMux) *Client {
	t.Helper()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c, err := NewClient(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.SetHTTPClient(&http.Client{Transport: rewriteHost(srv)})
	if err := c.SetCookie(context.Background(), "UID=u; CID=c; SEID=s; KID=k"); err != nil {
		t.Fatal(err)
	}
	return c
}


func TestDownloadLinkHeadersPreserveResponseCookies(t *testing.T) {
	h := http.Header{"User-Agent": {"signed-UA"}, "Cookie": {"UID=u; SEID=old; remove=1"}, "Content-Type": {"application/x-www-form-urlencoded"}}
	link := buildDownloadLinkHeaders(h, []*http.Cookie{
		{Name: "SEID", Value: "new"},
		{Name: "cdn_ticket", Value: "short-lived", Path: "/", HttpOnly: true},
		{Name: "remove", MaxAge: -1},
	})
	if link.responseCookieCount != 3 || link.headers.Get("User-Agent") != "signed-UA" {
		t.Fatal("link metadata not preserved")
	}
	req := &http.Request{Header: link.headers}
	for name, value := range map[string]string{"UID": "u", "SEID": "new", "cdn_ticket": "short-lived"} {
		cookie, err := req.Cookie(name)
		if err != nil || cookie.Value != value {
			t.Fatalf("missing or incorrect cookie %s", name)
		}
	}
	if _, err := req.Cookie("remove"); err == nil {
		t.Fatal("deleted cookie remained")
	}
	if link.headers.Get("Content-Type") != "" || strings.Contains(link.headers.Get("Cookie"), "HttpOnly") || strings.Contains(link.headers.Get("Cookie"), "Path=") {
		t.Fatal("unexpected request header or Set-Cookie attribute")
	}
	if h.Get("Cookie") != "UID=u; SEID=old; remove=1" {
		t.Fatal("source header was modified")
	}
}

func TestResolveDownloadCapturesPerLinkCookie(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/files/get_info", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"state":true,"data":[{"file_id":"10001","file_name":"s.mp4","file_size":12,"pick_code":"pc01"}]}`)
	})
	mux.HandleFunc("/app/chrome/downurl", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"state":false,"error":"mock legacy fallback"}`)
	})
	mux.HandleFunc("/files/download", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "cdn_ticket", Value: "short-lived", Path: "/", HttpOnly: true})
		_, _ = io.WriteString(w, `{"state":true,"file_url":"https://cdn.115.com/a.mp4","file_name":"s.mp4","file_size":12}`)
	})
	c := testClient(t, mux)
	proxy, err := c.ResolveProxyDownload(context.Background(), "10001", "")
	if err != nil {
		t.Fatal(err)
	}
	if proxy.ResponseCookieCount != 1 || !strings.Contains(proxy.Headers.Get("Cookie"), "cdn_ticket=short-lived") || proxy.Headers.Get("User-Agent") != clientUA {
		t.Fatal("missing signed CDN request headers")
	}
	if strings.Contains(c.CurrentCookie(), "cdn_ticket") {
		t.Fatal("per-link cookie leaked into account settings")
	}
	native, err := c.ResolveNativeDownload(context.Background(), "10001")
	if err != nil {
		t.Fatal(err)
	}
	if native.Headers.Get("Cookie") != "" || native.Headers.Get("User-Agent") != clientUA {
		t.Fatal("native response must not disclose cookies or change signing UA")
	}
}
