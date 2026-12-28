package quark

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"mooncast/internal/domain"
)

const (
	proxyResourceTTL = 4 * time.Hour
	proxyManifestMax = 4 << 20
)

// ProxyFallbackEnabled reports the administrator's persisted system-wide proxy fallback switch.
func (p *PlayService) ProxyFallbackEnabled(ctx context.Context) bool {
	if p == nil || p.client == nil || p.client.db == nil {
		return false
	}
	raw, err := p.client.db.GetSetting(ctx, "proxy_fallback_enabled")
	if err != nil {
		return false
	}
	raw = strings.TrimSpace(raw)
	return raw == "1" || strings.EqualFold(raw, "true")
}

func proxyResourceSignature(secret, fid, target string, exp int64) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = io.WriteString(mac, fid+"\n"+strconv.FormatInt(exp, 10)+"\n"+target)
	return hex.EncodeToString(mac.Sum(nil))
}

func verifyProxyResourceSignature(secret, fid, target string, exp int64, signature string) bool {
	now := time.Now().Unix()
	if exp <= now || exp > now+int64((6*time.Hour)/time.Second) || len(target) == 0 || len(target) > 8192 {
		return false
	}
	expected := proxyResourceSignature(secret, fid, target, exp)
	return hmac.Equal([]byte(expected), []byte(strings.TrimSpace(signature)))
}

func isAllowedQuarkMediaURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return false
	}
	if port := u.Port(); port != "" && port != "443" {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	for _, suffix := range []string{"quark.cn", "aliyuncs.com", "aliyun.com"} {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}
	return false
}

func (p *PlayService) signedProxyResourceURL(ctx context.Context, fid, target string) (string, error) {
	if !isAllowedQuarkMediaURL(target) {
		return "", domain.Errorf(domain.CodeDriverError, "M3U8 包含不受支持的媒体域名")
	}
	exp := time.Now().Add(proxyResourceTTL).Unix()
	sig := proxyResourceSignature(p.streamSecret(ctx), fid, target, exp)
	return fmt.Sprintf("/api/v1/stream/proxy/resource/%s?target=%s&exp=%d&sig=%s",
		url.PathEscape(fid), url.QueryEscape(target), exp, sig), nil
}

func rewriteM3U8ProxyManifest(raw []byte, base *url.URL, wantHTTPS bool, formatter func(string) (string, error)) (string, error) {
	var out strings.Builder
	var rewriteErr error
	format := func(target string) string {
		if formatter == nil || rewriteErr != nil {
			return target
		}
		rewritten, err := formatter(target)
		if err != nil {
			rewriteErr = err
			return target
		}
		return rewritten
	}
	scanner := bufio.NewScanner(strings.NewReader(string(raw)))
	scanner.Buffer(make([]byte, 64*1024), proxyManifestMax)
	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			out.WriteByte('\n')
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			if strings.Contains(trimmed, "URI=\"") && base != nil {
				line = rewriteKeyURI(line, base, wantHTTPS, format)
			}
			out.WriteString(line)
			out.WriteByte('\n')
			continue
		}
		target := resolveM3U8LineURL(trimmed, base, wantHTTPS)
		out.WriteString(format(target))
		out.WriteByte('\n')
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	if rewriteErr != nil {
		return "", rewriteErr
	}
	return out.String(), nil
}

func (p *PlayService) ServeM3U8ProxyManifest(w http.ResponseWriter, r *http.Request, fid, resolution string) (StreamRouteInfo, error) {
	raw, base, err := p.fetchM3U8Raw(r.Context(), fid, strings.ToLower(strings.TrimSpace(resolution)))
	if err != nil {
		return StreamRouteInfo{}, err
	}
	manifest, err := rewriteM3U8ProxyManifest(raw, base, true, func(target string) (string, error) {
		return p.signedProxyResourceURL(r.Context(), fid, target)
	})
	if err != nil {
		return StreamRouteInfo{}, domain.Wrap(domain.CodeDriverError, err)
	}
	writeDynamicRedirectHeaders(w.Header())
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl; charset=utf-8")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Content-Length", strconv.Itoa(len(manifest)))
	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, manifest)
	}
	host := ""
	if base != nil {
		host = base.Hostname()
	}
	return StreamRouteInfo{
		LinkKind: "代理", DetailKind: "HLS NAS代理", Resolution: resolution,
		Format: "m3u8", TargetHost: host,
	}, nil
}

func (p *PlayService) proxyHTTPClient() *http.Client {
	base := p.getStreamClient()
	client := *base
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || !isAllowedQuarkMediaURL(req.URL.String()) {
			return http.ErrUseLastResponse
		}
		return nil
	}
	return &client
}

func copyProxyResponseHeaders(dst, src http.Header) {
	for _, key := range []string{
		"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges",
		"ETag", "Last-Modified", "Cache-Control", "Content-Disposition",
	} {
		if value := src.Get(key); value != "" {
			dst.Set(key, value)
		}
	}
	dst.Set("Access-Control-Allow-Origin", "*")
	dst.Set("Access-Control-Expose-Headers", "Accept-Ranges, Content-Range, Content-Length, ETag, Last-Modified")
}

func (p *PlayService) proxyUpstream(w http.ResponseWriter, r *http.Request, target string, extra http.Header, fid string) error {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return domain.Errorf(domain.CodeValidation, "仅支持 GET / HEAD")
	}
	if !isAllowedQuarkMediaURL(target) {
		return domain.Errorf(domain.CodeDriverError, "上游媒体地址不在允许的夸克 CDN 域名范围内")
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, target, nil)
	if err != nil {
		return domain.Wrap(domain.CodeDriverError, err)
	}
	ua := strings.TrimSpace(r.UserAgent())
	if ua == "" {
		ua = userAgent
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept-Encoding", "identity")
	for _, key := range []string{"Range", "If-Range", "If-None-Match", "If-Modified-Since", "Accept"} {
		if value := r.Header.Get(key); value != "" {
			req.Header.Set(key, value)
		}
	}
	for key, values := range extra {
		switch strings.ToLower(key) {
		case "host", "content-length", "range", "if-range", "accept-encoding", "connection":
			continue
		}
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	resp, err := p.proxyHTTPClient().Do(req)
	if err != nil {
		return domain.Wrap(domain.CodeDriverError, sanitizeErrURL(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return domain.Errorf(domain.CodeDriverError, "CDN 重定向到不受支持的域名（HTTP %d）", resp.StatusCode)
	}

	isPlaylist := strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "mpegurl") ||
		strings.HasSuffix(strings.ToLower(targetURLPath(target)), ".m3u8")
	if isPlaylist && r.Method != http.MethodHead && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, proxyManifestMax+1))
		if readErr != nil {
			return domain.Wrap(domain.CodeDriverError, readErr)
		}
		if len(data) > proxyManifestMax || !strings.HasPrefix(strings.TrimSpace(string(data)), "#EXTM3U") {
			return domain.Errorf(domain.CodeDriverError, "无效或过大的嵌套 M3U8 清单")
		}
		var base *url.URL
		if resp.Request != nil {
			base = resp.Request.URL
		}
		if base == nil {
			base, _ = url.Parse(target)
		}
		manifest, rewriteErr := rewriteM3U8ProxyManifest(data, base, true, func(resource string) (string, error) {
			return p.signedProxyResourceURL(r.Context(), fid, resource)
		})
		if rewriteErr != nil {
			return domain.Wrap(domain.CodeDriverError, rewriteErr)
		}
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl; charset=utf-8")
		w.Header().Set("Content-Length", strconv.Itoa(len(manifest)))
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(resp.StatusCode)
		_, _ = io.WriteString(w, manifest)
		return nil
	}

	copyProxyResponseHeaders(w.Header(), resp.Header)
	if resp.ContentLength >= 0 && w.Header().Get("Content-Length") == "" {
		w.Header().Set("Content-Length", strconv.FormatInt(resp.ContentLength, 10))
	}
	w.WriteHeader(resp.StatusCode)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, resp.Body)
	}
	return nil
}

func targetURLPath(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Path
}

func (p *PlayService) ServeProxyResource(w http.ResponseWriter, r *http.Request, fid string) error {
	target := r.URL.Query().Get("target")
	exp, err := strconv.ParseInt(r.URL.Query().Get("exp"), 10, 64)
	if err != nil || !verifyProxyResourceSignature(p.streamSecret(r.Context()), fid, target, exp, r.URL.Query().Get("sig")) {
		return domain.Errorf(domain.CodeAuthExpired, "代理媒体凭证无效或已过期")
	}
	if !isAllowedQuarkMediaURL(target) {
		return domain.Errorf(domain.CodeDriverError, "代理媒体地址不受支持")
	}
	return p.proxyUpstream(w, r, target, nil, fid)
}

func (p *PlayService) resolveProxyMediaTarget(ctx context.Context, fid, resolution, mode string) (*domain.DownloadInfo, error) {
	if p.is115FID(fid) {
		return nil, domain.Errorf(domain.CodeDriverError, "当前备用代理暂不支持 115 原画")
	}
	if p.tv == nil {
		return nil, domain.Errorf(domain.CodeInternal, "夸克 TV 播放服务未初始化")
	}
	if strings.EqualFold(mode, "original") {
		return p.tv.ResolveOriginalDownload(ctx, fid)
	}
	if !strings.EqualFold(mode, "transcode") {
		return nil, domain.Errorf(domain.CodeValidation, "不支持的代理播放模式")
	}
	qualities, best, err := p.tv.ResolveQualities(ctx, fid)
	if err != nil {
		return nil, sanitizeErrURL(err)
	}
	want := strings.ToLower(strings.TrimSpace(resolution))
	var target string
	for _, quality := range qualities {
		if strings.EqualFold(quality.Resolution, want) {
			target = quality.URL
			break
		}
	}
	if target == "" && want == "" && best != nil && best.Info != nil {
		target = best.Info.URL
	}
	if target == "" && want == "" && len(qualities) > 0 {
		target = qualities[0].URL
	}
	if target == "" {
		return nil, domain.Errorf(domain.CodeNotFound, "未找到可代理的播放地址")
	}
	return &domain.DownloadInfo{URL: target}, nil
}

func (p *PlayService) ServeProxyMedia(w http.ResponseWriter, r *http.Request, fid, resolution, mode string) (StreamRouteInfo, error) {
	dl, err := p.resolveProxyMediaTarget(r.Context(), fid, resolution, mode)
	if err != nil {
		return StreamRouteInfo{}, err
	}
	if dl == nil || strings.TrimSpace(dl.URL) == "" {
		return StreamRouteInfo{}, domain.Errorf(domain.CodeNotFound, "未获取到代理播放地址")
	}
	target := normalizeRedirectScheme(dl.URL, true)
	if !isAllowedQuarkMediaURL(target) {
		return StreamRouteInfo{}, domain.Errorf(domain.CodeDriverError, "上游媒体地址不在允许的夸克 CDN 域名范围内")
	}
	if err := p.proxyUpstream(w, r, target, dl.Headers, fid); err != nil {
		return StreamRouteInfo{}, err
	}
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(targetURLPath(target))), ".")
	res := strings.TrimSpace(resolution)
	if res == "" && strings.EqualFold(mode, "original") {
		res = "original"
	}
	return StreamRouteInfo{
		LinkKind: "代理", DetailKind: "NAS Range代理", Resolution: res,
		Format: ext, TargetHost: targetHostOf(target),
	}, nil
}
