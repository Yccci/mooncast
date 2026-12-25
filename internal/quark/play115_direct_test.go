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
	if web.Original == nil || web.Original.DirectURL != "" || !web.Original.DirectNoCookie ||
		!strings.HasPrefix(web.Original.Stream302URL, "/api/v1/stream/302/") ||
		!strings.Contains(web.Original.Stream302URL, "mode=original") {
		t.Fatal("web playback must use a direct 302 URL and must not expose a NAS proxy endpoint")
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
	webRes, webErr := p.ResolvePlayWithHint(context.Background(), "123456789012", "web", "", "video.mkv", 1024)
	if webErr == nil || webRes != nil {
		t.Fatal("115 web direct resolution failure must not return a NAS proxy stream")
	}
}

func Test115WebOriginalUsesDirect302WithoutNASProxy(t *testing.T) {
	c, err := pan115.NewClient(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetCookie(context.Background(), "UID=u; CID=c; SEID=s; KID=k"); err != nil {
		t.Fatal(err)
	}
	const fid = "3590377961104082381"
	const ua = "Mozilla/5.0 MoonCast-Test-Browser/159"
	const cdn = "https://cdn.115.com/episode.mkv?token=short-lived"
	var chromeCalls, webCalls int
	c.SetHTTPClient(&http.Client{Transport: pan115DirectTestTransport(func(r *http.Request) (*http.Response, error) {
		var body string
		switch r.URL.Path {
		case "/files/get_info":
			body = `{"state":true,"data":[{"file_id":"3590377961104082381","file_name":"episode.mkv","file_size":1024,"pick_code":"pc01"}]}`
		case "/app/chrome/downurl":
			if r.UserAgent() != ua {
				t.Errorf("chrome UA = %q, want %q", r.UserAgent(), ua)
			}
			chromeCalls++
			body = `{"state":false,"error":"test Chrome resolver fallback"}`
		case "/files/download":
			if r.UserAgent() != ua {
				t.Errorf("fallback UA = %q, want %q", r.UserAgent(), ua)
			}
			webCalls++
			body = `{"state":true,"file_url":"` + cdn + `","file_name":"episode.mkv","file_size":1024}`
		default:
			t.Fatalf("unexpected 115 API path: %s", r.URL.Path)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    r,
		}, nil
	})})
	p := NewPlayService(nil, nil)
	p.SetPan115(c)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/stream/302/"+fid+"?mode=original", nil)
	req.Header.Set("User-Agent", ua)
	rec := httptest.NewRecorder()
	route, err := p.Serve302WithRoute(rec, req, fid, "", "original")
	if err != nil {
		t.Fatalf("expected direct 302 redirect, got %v", err)
	}
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != cdn {
		t.Fatalf("expected direct CDN redirect, status=%d location=%q", rec.Code, rec.Header().Get("Location"))
	}
	if rec.Header().Get("Set-Cookie") != "" || rec.Header().Get("Cookie") != "" {
		t.Fatal("redirect must not expose account or download cookies")
	}
	if route.LinkKind != "直连" || route.Provider != "115" || route.Stage != "redirect_115" || route.TargetHost != "cdn.115.com" {
		t.Fatalf("incorrect direct route diagnostics: %+v", route)
	}
	if chromeCalls != 1 || webCalls != 1 {
		t.Fatalf("expected Chrome-first link resolution without CDN proxy request, got chrome=%d web=%d", chromeCalls, webCalls)
	}
}

func Test115OriginalDirectRedirectRequires115Cookie(t *testing.T) {
	c, err := pan115.NewClient(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := NewPlayService(&Client{http: http.DefaultClient}, nil)
	p.SetPan115(c)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/stream/302/3590377961104082381?mode=original", nil)
	_, err = p.Serve302WithRoute(httptest.NewRecorder(), req, "3590377961104082381", "", "original")
	if err == nil || !strings.Contains(err.Error(), "115 Cookie") {
		t.Fatalf("expected explicit 115 Cookie error, got %v", err)
	}
}

func TestQuarkOriginalWithoutDirectTVLinkDoesNotProxyThroughNAS(t *testing.T) {
	p := NewPlayService(&Client{http: http.DefaultClient}, nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/stream/302/fid_123?mode=original", nil)
	_, err := p.Serve302WithRoute(httptest.NewRecorder(), req, "fid_123", "", "original")
	if err == nil || !strings.Contains(err.Error(), "TV 直连服务未初始化") {
		t.Fatalf("expected fail-closed direct-link error instead of NAS proxy, got %v", err)
	}
}
