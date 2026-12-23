package pan115

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"mooncast/internal/domain"
	"mooncast/internal/pan115/m115"
)

// downloadLinkHeaders keeps per-link cookies on the server, not in the account
// settings or shared cookie jar. 115driver's DownloadWithUA also combines the
// actual request headers and the cookies returned by the download endpoint.
type downloadLinkHeaders struct {
	headers http.Header
	responseCookieCount int
}

func buildDownloadLinkHeaders(sent http.Header, cookies []*http.Cookie) downloadLinkHeaders {
	h := make(http.Header)
	for _, name := range []string{"User-Agent", "Referer", "Origin", "Cookie"} {
		if value := sent.Get(name); value != "" {
			h.Set(name, value)
		}
	}
	// Send only name=value pairs, never Set-Cookie attributes. Replace an
	// existing cookie of the same name with the value from this response.
	request := &http.Request{Header: h}
	merged := request.Cookies()
	for _, cookie := range cookies {
		if cookie == nil || cookie.Name == "" {
			continue
		}
		for i := 0; i < len(merged); {
			if merged[i].Name == cookie.Name {
				merged = append(merged[:i], merged[i+1:]...)
			} else {
				i++
			}
		}
		if cookie.MaxAge >= 0 && (cookie.Expires.IsZero() || cookie.Expires.After(time.Now())) {
			merged = append(merged, &http.Cookie{Name: cookie.Name, Value: cookie.Value})
		}
	}
	if len(cookies) > 0 {
		h.Del("Cookie")
		for _, cookie := range merged {
			request.AddCookie(cookie)
		}
	}
	return downloadLinkHeaders{headers: h, responseCookieCount: len(cookies)}
}

func applyDownloadLinkHeaders(dl *domain.DownloadInfo, link downloadLinkHeaders) {
	if link.headers != nil {
		dl.Headers = link.headers
	}
	dl.ResponseCookieCount = link.responseCookieCount
}

func (c *Client) downloadInfo(dl, ua, name string, size int64) *domain.DownloadInfo {
	headers := http.Header{}
	headers.Set("Cookie", c.CurrentCookie())
	headers.Set("Referer", referer+"/")
	headers.Set("Origin", referer)
	playUA := clientUA
	if strings.TrimSpace(ua) != "" && is115ClientUA(ua) {
		playUA = ua
	}
	headers.Set("User-Agent", playUA)
	return &domain.DownloadInfo{
		URL:        dl,
		Headers:    headers,
		Mode:       domain.DownloadProxy,
		Expiration: downloadURLTTLSeconds * time.Second,
		Size:       size,
		FileName:   name,
	}
}

func is115ClientUA(ua string) bool {
	for _, marker := range []string{"115Browser", "115disk", "115Desktop", "115wangpan", "UDown"} {
		if strings.Contains(ua, marker) {
			return true
		}
	}
	return false
}

func shareDownurlUA(ua string) string {
	if is115ClientUA(ua) {
		return ua
	}
	return ua115Browser
}

func (c *Client) postEncrypted(ctx context.Context, endpoint string, payload []byte, key m115.Key, link *downloadLinkHeaders) ([]byte, error) {
	form := url.Values{"data": {m115.Encode(payload, key)}}
	q := url.Values{"t": {strconv.FormatInt(time.Now().Unix(), 10)}}
	var out struct {
		apiEnvelope
		Data flexString `json:"data"`
	}
	raw, err := c.doJSONWithLinkHeaders(ctx, http.MethodPost, endpoint, q, form, &out, true, link)
	if err != nil {
		return nil, err
	}
	if cerr := c.checkEnvelope(raw, "115 取链失败"); cerr != nil {
		return nil, cerr
	}
	enc := strings.TrimSpace(string(out.Data))
	if enc == "" {
		var loose struct {
			Data json.RawMessage `json:"data"`
		}
		_ = json.Unmarshal(raw, &loose)
		enc = strings.Trim(strings.TrimSpace(string(loose.Data)), `"`)
	}
	if enc == "" {
		return nil, domain.Errorf(domain.CodeDriverError, "115 未返回下载数据")
	}
	decoded, err := m115.Decode(enc, key)
	if err != nil {
		return nil, domain.Errorf(domain.CodeDriverError, "115 下载数据解密失败")
	}
	return decoded, nil
}

func (c *Client) resolveChromeDownload(ctx context.Context, pickCode, ua string, info *domain.FileItem) (*domain.DownloadInfo, error) {
	key := m115.GenerateKey()
	params, err := json.Marshal(map[string]string{"pickcode": pickCode})
	if err != nil {
		return nil, domain.Wrap(domain.CodeInternal, err)
	}
	playUA := clientUA
	if strings.TrimSpace(ua) != "" {
		playUA = ua
	}
	var link downloadLinkHeaders
	decoded, err := c.postEncrypted(ctx, proAPIBase+"/app/chrome/downurl", params, key, &link)
	if err != nil {
		return nil, err
	}
	urls := collectHTTPURLs(parseRawJSON(decoded))
	if len(urls) == 0 {
		return nil, domain.Errorf(domain.CodeDriverError, "115 未返回下载链接")
	}
	name := ""
	size := int64(0)
	if info != nil {
		name = info.Name
		size = info.Size
	}
	meta := extractFileMeta(parseRawJSON(decoded))
	if name == "" {
		name = meta.name
	}
	if size == 0 {
		size = meta.size
	}
	dl := c.downloadInfo(urls[0], playUA, name, size)
	dl.Source = "chrome/downurl"
	applyDownloadLinkHeaders(dl, link)
	return dl, nil
}

// ResolveShareDownload 按 OpenList 115 分享播放：proapi share/downurl，不先转存。
func (c *Client) ResolveShareDownload(ctx context.Context, shareCode, receiveCode, fileID, ua string) (*domain.DownloadInfo, error) {
	shareCode = strings.TrimSpace(shareCode)
	receiveCode = NormalizeReceiveCode(receiveCode)
	fileID = strings.TrimSpace(fileID)
	if shareCode == "" || fileID == "" {
		return nil, domain.Errorf(domain.CodeValidation, "分享码或文件 ID 不能为空")
	}
	key := m115.GenerateKey()
	params, err := json.Marshal(map[string]string{
		"share_code":   shareCode,
		"receive_code": receiveCode,
		"file_id":      fileID,
	})
	if err != nil {
		return nil, domain.Wrap(domain.CodeInternal, err)
	}
	var link downloadLinkHeaders
	decoded, err := c.postEncrypted(ctx, proAPIBase+"/app/share/downurl", params, key, &link)
	if err != nil {
		return nil, err
	}
	urls := collectHTTPURLs(parseRawJSON(decoded))
	if len(urls) == 0 {
		return nil, domain.Errorf(domain.CodeDriverError, "115 未返回下载链接")
	}
	meta := extractFileMeta(parseRawJSON(decoded))
	dl := c.downloadInfo(urls[0], shareDownurlUA(ua), meta.name, meta.size)
	dl.Source = "share/downurl"
	applyDownloadLinkHeaders(dl, link)
	return dl, nil
}

type fileMeta struct {
	name string
	size int64
}

func extractFileMeta(v any) fileMeta {
	var m fileMeta
	var walk func(any)
	walk = func(node any) {
		obj, ok := node.(map[string]any)
		if !ok {
			if arr, ok := node.([]any); ok {
				for _, item := range arr {
					walk(item)
				}
			}
			return
		}
		if m.name == "" {
			for _, k := range []string{"file_name", "fn", "name"} {
				if s, ok := obj[k].(string); ok && strings.TrimSpace(s) != "" {
					m.name = strings.TrimSpace(s)
					break
				}
			}
		}
		if m.size == 0 {
			for _, k := range []string{"file_size", "fs", "size"} {
				if obj[k] != nil {
					m.size = anyToInt64(obj[k])
					if m.size > 0 {
						break
					}
				}
			}
		}
		for _, val := range obj {
			walk(val)
		}
	}
	walk(v)
	return m
}
