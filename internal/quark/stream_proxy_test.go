package quark

import (
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestProxyResourceSignature(t *testing.T) {
	const secret, fid, target = "secret", "file-1", "https://video-play.drive.quark.cn/a.ts?auth_key=abc"
	exp := time.Now().Add(time.Hour).Unix()
	sig := proxyResourceSignature(secret, fid, target, exp)
	if !verifyProxyResourceSignature(secret, fid, target, exp, sig) {
		t.Fatal("expected signed proxy resource to verify")
	}
	if verifyProxyResourceSignature(secret, fid, target+"&x=1", exp, sig) {
		t.Fatal("modified target must not verify")
	}
	if verifyProxyResourceSignature(secret, fid, target, time.Now().Add(-time.Minute).Unix(), sig) {
		t.Fatal("expired proxy resource must not verify")
	}
}

func TestIsAllowedQuarkMediaURL(t *testing.T) {
	for _, raw := range []string{
		"https://video-play-hp-zb.drive.quark.cn/a.ts",
		"https://cdn.quark.cn/a.m3u8",
		"https://bucket.aliyuncs.com/a.ts",
	} {
		if !isAllowedQuarkMediaURL(raw) {
			t.Errorf("expected allowed URL: %s", raw)
		}
	}
	for _, raw := range []string{
		"http://video-play.drive.quark.cn/a.ts",
		"https://quark.cn.evil.example/a.ts",
		"https://evil.example/a.ts",
		"https://127.0.0.1/a.ts",
	} {
		if isAllowedQuarkMediaURL(raw) {
			t.Errorf("expected rejected URL: %s", raw)
		}
	}
}

func TestRewriteM3U8ProxyManifest(t *testing.T) {
	raw := strings.Join([]string{
		"#EXTM3U",
		"#EXT-X-KEY:METHOD=AES-128,URI=\"key.bin?auth_key=k1\"",
		"#EXT-X-MAP:URI=\"init.mp4\"",
		"#EXTINF:10.0,",
		"seg0.ts?auth_key=s0",
		"#EXT-X-ENDLIST",
	}, "\n")
	base, _ := url.Parse("https://video-play-hp-zb.drive.quark.cn/path/index.m3u8")
	manifest, err := rewriteM3U8ProxyManifest([]byte(raw), base, true, func(target string) (string, error) {
		if !isAllowedQuarkMediaURL(target) {
			return "", errors.New("unsupported proxy target")
		}
		return "/api/v1/stream/proxy/resource/file-1?target=" + url.QueryEscape(target), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{
		"/api/v1/stream/proxy/resource/file-1?target=",
		"key.bin",
		"init.mp4",
		"seg0.ts",
	} {
		if !strings.Contains(manifest, expected) {
			t.Fatalf("rewritten manifest missing %q: %s", expected, manifest)
		}
	}
	if strings.Contains(manifest, "https://video-play-hp-zb.drive.quark.cn") {
		t.Fatalf("manifest must not expose direct CDN resource URLs: %s", manifest)
	}
}
