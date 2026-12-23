package quark

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mooncast/internal/pan115"
)

type pan115DirectTestTransport func(*http.Request) (*http.Response, error)

func (f pan115DirectTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func Test115NativeOriginalUsesDirectURLWithoutAccountCookie(t *testing.T) {
	c, err := pan115.NewClient(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetCookie(context.Background(), "UID=u; CID=c; SEID=s; KID=k"); err != nil {
		t.Fatal(err)
	}
	const fid = "123456789012"
	const cdn = "https://cdn.115.com/video.mkv?token=short-lived"
	var chromeCalls, webCalls int
	c.SetHTTPClient(&http.Client{Transport: pan115DirectTestTransport(func(r *http.Request) (*http.Response, error) {
		var body string
		switch r.URL.Path {
		case "/files/get_info":
			body = `{"state":true,"data":[{"file_id":"123456789012","file_name":"video.mkv","file_size":1024,"pick_code":"pc01"}]}`
		case "/app/chrome/downurl":
			chromeCalls++
			body = `{"state":false,"error":"test fallback"}`
		case "/files/download":
			webCalls++
			body = `{"state":true,"file_url":"` + cdn + `","file_name":"video.mkv","file_size":1024}`
		default:
			t.Fatalf("unexpected request path: %s", r.URL.Path)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})})
	p := NewPlayService(nil, nil)
	p.SetPan115(c)
	// ResolvePlayWithHint is used by share preview and room playback.
	res, err := p.ResolvePlayWithHint(context.Background(), fid, "apk", "", "video.mkv", 1024)
	if err != nil {
		t.Fatal(err)
	}
	if res.Original == nil || res.Original.DirectURL != cdn || !res.Original.DirectNoCookie {
		t.Fatal("expected a cookie-free 115 CDN URL")
	}
	if res.Original.Stream302URL != "" || res.Original.URL != "" || len(res.Original.Headers) != 0 {
		t.Fatal("native original must not expose a NAS proxy fallback")
	}
	for k := range res.Original.DirectHeaders {
		if k != "User-Agent" && k != "Referer" && k != "Origin" {
			t.Fatalf("unexpected playback header: %s", k)
		}
	}
	if !strings.Contains(res.Original.DirectHeaders["User-Agent"], "115Browser") {
		t.Fatal("missing matching CDN User-Agent")
	}
	if chromeCalls != 1 || webCalls != 1 {
		t.Fatalf("unexpected direct resolution attempts: chrome=%d web=%d", chromeCalls, webCalls)
	}
	web, err := p.ResolvePlayWithHint(context.Background(), fid, "web", "", "video.mkv", 1024)
	if err != nil {
		t.Fatal(err)
	}
	if web.Original == nil || web.Original.DirectURL != "" || !strings.HasPrefix(web.Original.Stream302URL, "/api/v1/stream/original/") {
		t.Fatal("existing web behavior must stay unchanged")
	}
	if chromeCalls != 2 || webCalls != 2 {
		t.Fatalf("web 115 playback must use the same Chrome-first resolver, got chrome=%d web=%d", chromeCalls, webCalls)
	}
	CapPlayForMaxRes(res, "super")
	if res.Original != nil {
		t.Fatal("guest resolution cap must still remove original")
	}
}

func Test115NativeOriginalDoesNotFallBackToNASOnResolutionFailure(t *testing.T) {
	c, err := pan115.NewClient(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetCookie(context.Background(), "UID=u; CID=c; SEID=s; KID=k"); err != nil {
		t.Fatal(err)
	}
	c.SetHTTPClient(&http.Client{Transport: pan115DirectTestTransport(func(r *http.Request) (*http.Response, error) {
		body := `{"state":false,"error":"download unavailable"}`
		if r.URL.Path == "/files/get_info" {
			body = `{"state":true,"data":[{"file_id":"123456789012","file_name":"video.mkv","file_size":1024,"pick_code":"pc01"}]}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})})
	p := NewPlayService(nil, nil)
	p.SetPan115(c)
	res, err := p.ResolvePlayWithHint(context.Background(), "123456789012", "tv", "", "video.mkv", 1024)
	if err == nil || res != nil {
		t.Fatal("115 native direct resolution failure must not return a NAS stream")
	}
}


func Test115WebOriginalUses115ResolverAndReportsCDN403(t *testing.T) {
	var sawCookie, sawRange, sawUA bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawCookie = strings.Contains(r.Header.Get("Cookie"), "UID=u") && strings.Contains(r.Header.Get("Cookie"), "cdn_ticket=mock-ticket")
		sawRange = r.Header.Get("Range") == "bytes=0-1023"
		sawUA = strings.Contains(r.Header.Get("User-Agent"), "115Browser")
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, "forbidden")
	}))
	defer upstream.Close()

	c, err := pan115.NewClient(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetCookie(context.Background(), "UID=u; CID=c; SEID=s; KID=k"); err != nil {
		t.Fatal(err)
	}
	var chromeCalls, webCalls int
	c.SetHTTPClient(&http.Client{Transport: pan115DirectTestTransport(func(r *http.Request) (*http.Response, error) {
		var body string
		switch r.URL.Path {
		case "/files/get_info":
			body = `{"state":true,"data":[{"file_id":"3590377961104082381","file_name":"episode.mkv","file_size":1024,"pick_code":"pc01"}]}`
		case "/app/chrome/downurl":
			chromeCalls++
			body = `{"state":false,"error":"test Chrome resolver fallback"}`
		case "/files/download":
			webCalls++
			body = `{"state":true,"file_url":"` + upstream.URL + `/video.mkv","file_name":"episode.mkv","file_size":1024}`
		default:
			t.Fatalf("unexpected 115 API path: %s", r.URL.Path)
		}
		headers := make(http.Header)
		if r.URL.Path == "/files/download" {
			headers.Add("Set-Cookie", "cdn_ticket=mock-ticket; Path=/; HttpOnly")
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     headers,
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    r,
		}, nil
	})})

	p := NewPlayService(newTestQuarkClientForServer(upstream), nil)
	p.SetPan115(c)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/stream/original/3590377961104082381", nil)
	req.Header.Set("Range", "bytes=0-1023")
	rec := httptest.NewRecorder()
	route, err := p.ServeOriginalProxyWithRoute(rec, req, "3590377961104082381")
	if err == nil || !strings.Contains(err.Error(), "115 原画 CDN 拉取失败 HTTP 403") {
		t.Fatalf("expected provider-specific 115 403 error, got %v", err)
	}
	if strings.Contains(err.Error(), "夸克") {
		t.Fatalf("115 error must not be mislabeled as Quark: %v", err)
	}
	if route.Provider != "115" || route.Stage != "upstream_115" {
		t.Fatalf("incorrect provider/stage diagnostics: %+v", route)
	}
	if route.UpstreamStatus != http.StatusForbidden || route.ResponseType != "text/html" {
		t.Fatalf("missing upstream response diagnostics: %+v", route)
	}
	if route.RequestRange != "bytes=0-1023" || route.RequestMethod != http.MethodGet {
		t.Fatalf("missing request diagnostics: %+v", route)
	}
	if route.LinkSource != "files/download" || route.TargetHost == "" {
		t.Fatalf("missing selected download route: %+v", route)
	}
	if !strings.Contains(route.Attempts, "chrome/downurl:resolve_error") {
		t.Fatalf("missing resolver fallback diagnostics: %+v", route)
	}
	if chromeCalls != 1 || webCalls != 1 {
		t.Fatalf("expected Chrome endpoint then legacy fallback, got chrome=%d web=%d", chromeCalls, webCalls)
	}
	if !sawCookie || !sawRange || !sawUA {
		t.Fatalf("115 CDN request headers missing: cookie=%v range=%v ua=%v", sawCookie, sawRange, sawUA)
	}
}

func Test115MissingCookieNeverFallsThroughToQuark(t *testing.T) {
	c, err := pan115.NewClient(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := NewPlayService(&Client{http: http.DefaultClient}, nil)
	p.SetPan115(c)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/stream/original/3590377961104082381", nil)
	route, err := p.ServeOriginalProxyWithRoute(httptest.NewRecorder(), req, "3590377961104082381")
	if err == nil || !strings.Contains(err.Error(), "115 Cookie") {
		t.Fatalf("expected explicit 115 Cookie error, got %v", err)
	}
	if route.Provider != "115" || route.Stage != "resolve_115" {
		t.Fatalf("numeric ID was not kept on the 115 path: %+v", route)
	}
}
