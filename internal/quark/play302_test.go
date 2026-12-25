package quark

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"mooncast/internal/domain"
)

func TestStreamToken_8HourTTL(t *testing.T) {
	const secret = "test-secret"
	const fid = "file_12345"

	before := time.Now()
	streamTok := SignStreamToken(secret, fid, 8*time.Hour)

	if !VerifyStreamToken(secret, fid, streamTok) {
		t.Fatal("expected valid 8h stream token to verify")
	}
	if VerifyStreamToken("wrong-secret", fid, streamTok) {
		t.Fatal("expected stream token with wrong secret to fail")
	}
	if VerifyStreamToken(secret, "other-fid", streamTok) {
		t.Fatal("expected stream token with wrong fid to fail")
	}

	for _, tok := range []string{streamTok} {
		parts := strings.SplitN(tok, ".", 2)
		if len(parts) != 2 {
			t.Fatalf("unexpected token format: %q", tok)
		}
		expUnix, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil {
			t.Fatalf("parse token exp failed: %v", err)
		}
		ttl := time.Unix(expUnix, 0).Sub(before)
		if ttl < 8*time.Hour-5*time.Second || ttl > 8*time.Hour+5*time.Second {
			t.Fatalf("expected ~8h TTL, got %v", ttl)
		}
	}

	expiredTok := SignStreamToken(secret, fid, -2*time.Second)
	if VerifyStreamToken(secret, fid, expiredTok) {
		t.Fatal("expected expired stream token to fail verification")
	}
}

func TestGetStreamClient_Singleton(t *testing.T) {
	pWithClient := NewPlayService(&Client{http: &http.Client{Timeout: 10 * time.Second}}, nil)
	c1 := pWithClient.getStreamClient()
	c2 := pWithClient.getStreamClient()
	if c1 == nil {
		t.Fatal("expected non-nil streamClient")
	}
	if c1 != c2 {
		t.Fatalf("expected getStreamClient to return identical singleton pointer, got %p vs %p", c1, c2)
	}

	// Verify p.client == nil fallback works safely under concurrent access.
	pNilClient := NewPlayService(nil, nil)
	const workers = 8
	results := make([]*http.Client, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(idx int) {
			defer wg.Done()
			results[idx] = pNilClient.getStreamClient()
		}(i)
	}
	wg.Wait()
	if results[0] == nil {
		t.Fatal("expected non-nil streamClient when p.client is nil")
	}
	for i := 1; i < workers; i++ {
		if results[i] != results[0] {
			t.Fatalf("concurrent getStreamClient returned different instances: %p vs %p", results[i], results[0])
		}
	}
}

func TestRewriteM3U8Manifest_AlwaysDirect(t *testing.T) {
	raw := strings.Join([]string{
		"#EXTM3U",
		`#EXT-X-KEY:METHOD=AES-128,URI="key.bin?auth_key=k1"`,
		`#EXT-X-MAP:URI="init.mp4"`,
		"#EXTINF:10.0,",
		"seg0.ts?auth_key=s0",
		"https://cdn.quark.cn/seg1.ts?auth_key=s1",
		"#EXT-X-ENDLIST",
	}, "\n")
	base, _ := url.Parse("https://cdn.quark.cn/hls/index.m3u8")
	manifest, segments := rewriteM3U8Manifest([]byte(raw), base, true)
	if len(segments) != 2 {
		t.Fatalf("expected two segments, got %d", len(segments))
	}
	for _, expected := range []string{
		`URI="https://cdn.quark.cn/hls/key.bin?auth_key=k1"`,
		`URI="https://cdn.quark.cn/hls/init.mp4"`,
		"https://cdn.quark.cn/hls/seg0.ts?auth_key=s0",
		"https://cdn.quark.cn/seg1.ts?auth_key=s1",
	} {
		if !strings.Contains(manifest, expected) {
			t.Fatalf("manifest missing direct CDN resource %q", expected)
		}
	}
	if strings.Contains(manifest, "/api/v1/stream/") {
		t.Fatal("HLS playlist must not contain NAS media relay URLs")
	}
}

func TestSanitizeErrURL(t *testing.T) {
	if sanitizeErrURL(nil) != nil {
		t.Fatal("expected nil for nil error")
	}

	plain := errors.New("connection reset by peer")
	if got := sanitizeErrURL(plain); got != plain {
		t.Fatalf("expected non-sensitive error unchanged, got %v", got)
	}

	rawErr := errors.New(`Get "https://cdn.quark.cn/seg0.ts?access_token=sec_access&auth_key=sec_auth&token=sec_tok&expires=999": dial tcp: i/o timeout`)
	sanitized := sanitizeErrURL(rawErr)
	msg := sanitized.Error()
	for _, leaked := range []string{"sec_access", "sec_auth", "sec_tok"} {
		if strings.Contains(msg, leaked) {
			t.Fatalf("expected %q to be redacted in %q", leaked, msg)
		}
	}
	for _, expected := range []string{"access_token=<redacted>", "auth_key=<redacted>", "token=<redacted>", "expires=999"} {
		if !strings.Contains(msg, expected) {
			t.Fatalf("expected %q in sanitized error %q", expected, msg)
		}
	}

	appErr := domain.Wrap(domain.CodeDriverError, errors.New(`Get "https://cdn.quark.cn/m.m3u8?auth_key=secret_key": EOF`))
	sanitizedApp := sanitizeErrURL(appErr)
	ae, ok := domain.AsAppError(sanitizedApp)
	if !ok || ae.Code != domain.CodeDriverError {
		t.Fatalf("expected CodeDriverError preserved, got %v", sanitizedApp)
	}
	if strings.Contains(ae.Error(), "secret_key") || !strings.Contains(ae.Error(), "auth_key=<redacted>") {
		t.Fatalf("expected AppError message redacted, got %q", ae.Error())
	}
}

func Test115ClassificationDoesNotDependOnCookieAndMkvIsNotWebPlayable(t *testing.T) {
	p := NewPlayService(nil, nil)
	const fid = "3590377961104082381"
	if !p.is115FID(fid) {
		t.Fatal("numeric 115 file ID must be classified even when the client/Cookie is absent")
	}
	if _, err := p.ResolvePlayWithHint(context.Background(), fid, "web", "", "episode.mkv", 1024); err == nil || !strings.Contains(err.Error(), "115") {
		t.Fatalf("expected explicit 115 configuration error, got %v", err)
	}
	cases := []struct {
		name string
		want bool
	}{
		{"episode.mkv", false},
		{"episode.avi", false},
		{"episode.mp4", true},
		{"episode.m4v", true},
		{"episode.webm", true},
		{"unknown", false},
	}
	for _, tc := range cases {
		if got := isWebPlayableContainer(tc.name); got != tc.want {
			t.Errorf("isWebPlayableContainer(%q)=%v, want %v", tc.name, got, tc.want)
		}
	}
}
