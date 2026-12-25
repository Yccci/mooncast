package pan115

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"mooncast/internal/database"
	"mooncast/internal/domain"
	"mooncast/internal/httpx"
)

const (
	settingKey = "pan115_cookie"

	webAPIBase   = "https://webapi.115.com"
	cdnAPIBase   = "https://115cdn.com"
	proAPIBase   = "https://proapi.115.com"
	my115Base    = "https://my.115.com"
	referer      = "https://115.com"
	clientUA     = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36 115Browser/27.0.7.7"
	ua115Browser = "Mozilla/5.0 115Browser/27.0.5.7"
	listPageSize = 115

	downloadURLTTLSeconds = 300
)

type Client struct {
	http    *http.Client
	db      *database.DB
	log     *slog.Logger
	limiter *rate.Limiter

	mu           sync.RWMutex
	cookie       string
	cookieStatus string
	cookieReason string
	dirCache     map[string]string
	sharePlay    map[string]sharePlayRef
}

type sharePlayRef struct {
	ShareCode   string
	ReceiveCode string
	FileID      string
	Name        string
	Size        int64
}

func NewClient(db *database.DB, log *slog.Logger) (*Client, error) {
	c := &Client{
		http:     httpx.NewClient(httpx.ClientOptions{Timeout: 30 * time.Second}),
		db:       db,
		log:      log,
		limiter:  rate.NewLimiter(rate.Limit(8), 16),
		dirCache: make(map[string]string),
	}
	if db != nil {
		ck, err := db.GetSetting(context.Background(), settingKey)
		if err != nil {
			return nil, err
		}
		if norm, nerr := NormalizeCookie(ck); nerr == nil {
			c.cookie = norm
		} else {
			c.cookie = strings.TrimSpace(ck)
		}
	}
	return c, nil
}

func (c *Client) SetHTTPClient(hc *http.Client) {
	if hc != nil {
		c.http = hc
	}
}

func (c *Client) SetCookie(ctx context.Context, cookie string) error {
	ck := strings.TrimSpace(cookie)
	if ck != "" {
		norm, err := NormalizeCookie(ck)
		if err != nil {
			return err
		}
		ck = norm
	}
	c.mu.Lock()
	c.cookie = ck
	if ck == "" {
		c.cookieStatus = "missing"
		c.cookieReason = "尚未配置 115 Cookie"
	} else {
		c.cookieStatus = "ok"
		c.cookieReason = ""
	}
	c.dirCache = make(map[string]string)
	c.mu.Unlock()
	if c.db != nil && ctx != nil {
		return c.db.SetSetting(ctx, settingKey, ck)
	}
	return nil
}

func (c *Client) CookieHealth() (status, reason string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if strings.TrimSpace(c.cookie) == "" {
		return "missing", "尚未配置 115 Cookie"
	}
	if c.cookieStatus == "" {
		return "ok", ""
	}
	return c.cookieStatus, c.cookieReason
}

func (c *Client) ProbeCookieHealth(ctx context.Context) {
	if c.CurrentCookie() == "" {
		c.mu.Lock()
		c.cookieStatus = "missing"
		c.cookieReason = "尚未配置 115 Cookie"
		c.mu.Unlock()
		return
	}
	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	_, err := c.GetAccountProfile(probeCtx)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil {
		c.cookieStatus = "ok"
		c.cookieReason = ""
		return
	}
	if domain.IsAuthExpiredError(err) || strings.Contains(err.Error(), "失效") || strings.Contains(err.Error(), "401") {
		c.cookieStatus = "expired"
		c.cookieReason = "115 Cookie 已失效，请重新扫码或粘贴"
		return
	}
	c.cookieStatus = "error"
	c.cookieReason = err.Error()
}

func (c *Client) StartCookieKeepalive(ctx context.Context) {
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(35 * time.Second):
			c.ProbeCookieHealth(ctx)
		}
		ticker := time.NewTicker(6 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				c.ProbeCookieHealth(ctx)
			}
		}
	}()
}

func (c *Client) CurrentCookie() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.cookie
}

func (c *Client) HasCookie() bool {
	return c.CurrentCookie() != ""
}

func (c *Client) waitLimit(ctx context.Context) error {
	if c.limiter == nil {
		return nil
	}
	return c.limiter.Wait(ctx)
}

func (c *Client) doJSON(ctx context.Context, method, rawURL string, query url.Values, form url.Values, out any) ([]byte, error) {
	return c.doJSONAuth(ctx, method, rawURL, query, form, out, true)
}

func (c *Client) doJSONAuth(ctx context.Context, method, rawURL string, query url.Values, form url.Values, out any, requireCookie bool) ([]byte, error) {
	return c.doJSONAuthWithDownloadHeaders(ctx, method, rawURL, query, form, out, requireCookie, clientUA, nil)
}

// doJSONAuthWithDownloadHeaders captures per-download credentials only for
// internal use. Never persist response cookies in the account cookie.
func (c *Client) doJSONAuthWithDownloadHeaders(ctx context.Context, method, rawURL string, query url.Values, form url.Values, out any, requireCookie bool, ua string, downloadHeaders *http.Header) ([]byte, error) {
	if err := c.waitLimit(ctx); err != nil {
		return nil, err
	}
	ck := c.CurrentCookie()
	if requireCookie && ck == "" {
		return nil, domain.Errorf(domain.CodeValidation, "未配置 115 Cookie")
	}
	full := rawURL
	if len(query) > 0 {
		if strings.Contains(full, "?") {
			full += "&" + query.Encode()
		} else {
			full += "?" + query.Encode()
		}
	}
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, full, body)
	if err != nil {
		return nil, domain.Wrap(domain.CodeInternal, err)
	}
	req.Header.Set("User-Agent", downloadUserAgent(ua))
	req.Header.Set("Referer", referer+"/")
	req.Header.Set("Origin", referer)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	if ck != "" {
		req.Header.Set("Cookie", ck)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, domain.Wrap(domain.CodeDriverError, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, domain.Wrap(domain.CodeDriverError, err)
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return raw, domain.Errorf(domain.CodeAuthExpired, "115 Cookie 已失效")
	}
	if resp.StatusCode >= 400 {
		return raw, domain.Errorf(domain.CodeDriverError, "115 接口 HTTP %d", resp.StatusCode)
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return raw, domain.Errorf(domain.CodeDriverError, "115 接口返回异常")
		}
	}
	if downloadHeaders != nil {
		*downloadHeaders = mergeDownloadHeaders(req, resp.Cookies())
	}
	return raw, nil
}

// mergeDownloadHeaders keeps the exact playback UA and the per-request
// cookies, including Set-Cookie values returned by the download API.
func mergeDownloadHeaders(req *http.Request, responseCookies []*http.Cookie) http.Header {
	headers := make(http.Header)
	for _, name := range []string{"User-Agent", "Referer", "Origin"} {
		if value := req.Header.Get(name); value != "" {
			headers.Set(name, value)
		}
	}
	cookies := make(map[string]*http.Cookie)
	var order []string
	for _, cookie := range append(req.Cookies(), responseCookies...) {
		if cookie == nil || cookie.Name == "" {
			continue
		}
		if _, ok := cookies[cookie.Name]; !ok {
			order = append(order, cookie.Name)
		}
		cookies[cookie.Name] = cookie
	}
	dlReq := &http.Request{Header: headers}
	for _, name := range order {
		cookie := cookies[name]
		dlReq.AddCookie(&http.Cookie{Name: cookie.Name, Value: cookie.Value})
	}
	return headers
}

type apiEnvelope struct {
	State any     `json:"state"`
	Error string  `json:"error"`
	Errno flexInt `json:"errno"`
	Msg   string  `json:"msg"`
	Code  flexInt `json:"code"`
}

func (e apiEnvelope) ok() bool {
	switch v := e.State.(type) {
	case bool:
		return v
	case float64:
		return v != 0
	case string:
		s := strings.ToLower(strings.TrimSpace(v))
		return s == "true" || s == "1" || s == "ok"
	default:
		return int(e.Errno) == 0 && int(e.Code) == 0 && e.Error == ""
	}
}

func (e apiEnvelope) errMsg(fallback string) string {
	for _, s := range []string{e.Error, e.Msg} {
		if strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	if e.Errno != 0 {
		return fallback + "（errno " + strconv.Itoa(int(e.Errno)) + "）"
	}
	return fallback
}

func (c *Client) checkEnvelope(raw []byte, fallback string) error {
	var env apiEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return domain.Errorf(domain.CodeDriverError, "%s", fallback)
	}
	if env.ok() {
		return nil
	}
	msg := env.errMsg(fallback)
	low := strings.ToLower(msg)
	if strings.Contains(msg, "登录") || strings.Contains(msg, "cookie") || strings.Contains(low, "unlogin") || int(env.Errno) == 99 {
		return domain.Errorf(domain.CodeAuthExpired, "115 Cookie 已失效")
	}
	return domain.Errorf(domain.CodeDriverError, "%s", msg)
}

// NormalizeCookie 规范化 115 Cookie，至少包含 UID、CID、SEID。
func NormalizeCookie(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", domain.Errorf(domain.CodeValidation, "115 Cookie 不能为空")
	}
	raw = strings.TrimPrefix(raw, "Cookie:")
	raw = strings.TrimSpace(raw)
	parts := strings.Split(raw, ";")
	seen := map[string]string{}
	order := make([]string, 0, 8)
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		i := strings.Index(part, "=")
		if i <= 0 {
			continue
		}
		k := strings.TrimSpace(part[:i])
		v := strings.TrimSpace(part[i+1:])
		if k == "" || v == "" {
			continue
		}
		uk := strings.ToUpper(k)
		if _, ok := seen[uk]; !ok {
			order = append(order, uk)
		}
		seen[uk] = v
	}
	if seen["UID"] == "" || seen["CID"] == "" || seen["SEID"] == "" {
		return "", domain.Errorf(domain.CodeValidation, "115 Cookie 需包含 UID、CID、SEID（建议同时带上 KID）")
	}
	prefer := []string{"UID", "CID", "SEID", "KID"}
	var out []string
	used := map[string]bool{}
	for _, k := range prefer {
		if v := seen[k]; v != "" {
			out = append(out, k+"="+v)
			used[k] = true
		}
	}
	for _, k := range order {
		if used[k] {
			continue
		}
		out = append(out, k+"="+seen[k])
	}
	return strings.Join(out, "; "), nil
}

func cookiePreview(ck string) string {
	ck = strings.TrimSpace(ck)
	if ck == "" {
		return ""
	}
	if len(ck) > 24 {
		return ck[:12] + "......" + ck[len(ck)-10:]
	}
	return "已配置"
}

func CookiePreview(ck string) string { return cookiePreview(ck) }

func (c *Client) GetAccountProfile(ctx context.Context) (*domain.AccountProfile, error) {
	if c.CurrentCookie() == "" {
		return nil, domain.Errorf(domain.CodeValidation, "未配置 115 Cookie")
	}
	var nav struct {
		apiEnvelope
		Data struct {
			UserID   json.RawMessage `json:"user_id"`
			UserName string          `json:"user_name"`
			Vip      int             `json:"vip"`
			Mark     int             `json:"mark"`
			IsVIP    int             `json:"is_vip"`
		} `json:"data"`
	}
	raw, err := c.doJSON(ctx, http.MethodGet, my115Base+"/?ct=ajax&ac=nav", nil, nil, &nav)
	if err != nil {
		return nil, err
	}
	if cerr := c.checkEnvelope(raw, "获取 115 账号信息失败"); cerr != nil {
		return nil, cerr
	}
	uid := strings.Trim(strings.TrimSpace(string(nav.Data.UserID)), "\"")
	nick := strings.TrimSpace(nav.Data.UserName)
	if nick == "" {
		nick = "115 用户"
	}
	vip := nav.Data.Vip
	if vip == 0 {
		vip = nav.Data.IsVIP
	}
	if vip == 0 {
		vip = nav.Data.Mark
	}

	prof := &domain.AccountProfile{
		UserID:     uid,
		Nickname:   nick,
		Membership: membershipLabel(vip),
	}

	var idx struct {
		apiEnvelope
		Data struct {
			SpaceInfo struct {
				AllTotal  sizeNode `json:"all_total"`
				AllUse    sizeNode `json:"all_use"`
				AllRemain sizeNode `json:"all_remain"`
			} `json:"space_info"`
		} `json:"data"`
	}
	if _, ierr := c.doJSON(ctx, http.MethodGet, webAPIBase+"/files/index_info", url.Values{"format": {"json"}}, nil, &idx); ierr == nil {
		if idx.ok() {
			prof.UsedBytes = idx.Data.SpaceInfo.AllUse.Size
			prof.TotalBytes = idx.Data.SpaceInfo.AllTotal.Size
			if prof.TotalBytes <= 0 && idx.Data.SpaceInfo.AllRemain.Size > 0 {
				prof.TotalBytes = prof.UsedBytes + idx.Data.SpaceInfo.AllRemain.Size
			}
		}
	}
	return prof, nil
}

func membershipLabel(vip int) string {
	switch {
	case vip >= 18:
		return "年费 VIP"
	case vip >= 1:
		return "VIP"
	default:
		return "普通用户"
	}
}

type sizeNode struct {
	Size int64 `json:"size"`
}

func (s *sizeNode) UnmarshalJSON(b []byte) error {
	var obj struct {
		Size any `json:"size"`
	}
	if err := json.Unmarshal(b, &obj); err == nil && obj.Size != nil {
		s.Size = anyToInt64(obj.Size)
		return nil
	}
	s.Size = anyToInt64(json.RawMessage(b))
	return nil
}

// flexString accepts JSON string, number, or null without losing integer digits.
type flexString string

func (s *flexString) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || string(b) == "null" {
		*s = ""
		return nil
	}
	if b[0] == '"' {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*s = flexString(v)
		return nil
	}
	*s = flexString(string(b))
	return nil
}

type flexInt int

func (n *flexInt) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || string(b) == "null" || string(b) == `""` {
		*n = 0
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		s = strings.TrimSpace(s)
		if s == "" {
			*n = 0
			return nil
		}
		v, err := strconv.Atoi(s)
		if err != nil {
			*n = 0
			return nil
		}
		*n = flexInt(v)
		return nil
	}
	var v int
	if err := json.Unmarshal(b, &v); err != nil {
		var f float64
		if err2 := json.Unmarshal(b, &f); err2 != nil {
			*n = 0
			return nil
		}
		*n = flexInt(f)
		return nil
	}
	*n = flexInt(v)
	return nil
}

func decodeFileRows(raw json.RawMessage) []fileRow {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" || string(raw) == `""` || string(raw) == "[]" {
		return nil
	}
	if raw[0] != '[' {
		return nil
	}
	var rows []fileRow
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil
	}
	return rows
}

func collectHTTPURLs(v any) []string {
	var out []string
	seen := map[string]bool{}
	var walk func(any)
	walk = func(node any) {
		switch t := node.(type) {
		case string:
			s := strings.TrimSpace(t)
			if (strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")) && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		case []any:
			for _, item := range t {
				walk(item)
			}
		case map[string]any:
			for _, key := range []string{"url", "file_url", "download_url", "download_url_web", "download_url_web2"} {
				if val, ok := t[key]; ok {
					walk(val)
				}
			}
			for _, val := range t {
				walk(val)
			}
		}
	}
	walk(v)
	return out
}

func parseRawJSON(raw []byte) any {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil
	}
	return v
}

func envelopeErrno(raw []byte) int {
	var env apiEnvelope
	if json.Unmarshal(raw, &env) != nil {
		return 0
	}
	return int(env.Errno)
}

func isSizeLimitError(raw []byte) bool {
	var env apiEnvelope
	if json.Unmarshal(raw, &env) != nil {
		return false
	}
	if int(env.Errno) == 50028 {
		return true
	}
	msg := env.errMsg("")
	return strings.Contains(msg, "文件大小超出限制") && strings.Contains(msg, "电脑端下载")
}

func anyToInt64(v any) int64 {
	switch t := v.(type) {
	case float64:
		return int64(t)
	case json.Number:
		n, _ := t.Int64()
		return n
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(t), 10, 64)
		return n
	case json.RawMessage:
		s := strings.TrimSpace(string(t))
		s = strings.Trim(s, "\"")
		n, _ := strconv.ParseInt(s, 10, 64)
		return n
	default:
		return 0
	}
}

// LooksLikeFileID 判断是否为 115 数字文件 ID（夸克 fid 为 32 位字母数字）。
func LooksLikeFileID(id string) bool {
	id = strings.TrimSpace(id)
	if len(id) < 5 || len(id) > 24 {
		return false
	}
	for _, c := range id {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
