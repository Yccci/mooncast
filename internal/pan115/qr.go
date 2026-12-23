package pan115

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"mooncast/internal/domain"
)

const (
	qrTokenURL  = "https://qrcodeapi.115.com/api/1.0/web/1.0/token"
	qrStatusURL = "https://qrcodeapi.115.com/get/status/"
	qrLoginURL  = "https://passportapi.115.com/app/1.0/web/1.0/login/qrcode"
	qrTimeout   = 300
)

type CookieQRStartResult struct {
	Token     string `json:"token"`
	QRImage   string `json:"qr_image"`
	QRURL     string `json:"qr_url"`
	ExpiresIn int    `json:"expires_in"`
}

type CookieQRPollResult struct {
	Status  string                 `json:"status"`
	Message string                 `json:"message,omitempty"`
	Profile *domain.AccountProfile `json:"profile,omitempty"`
}

type cookieQRSession struct {
	UID     string `json:"u"`
	Sign    string `json:"s"`
	Time    int64  `json:"t"`
	Created int64  `json:"ts"`
}

func (c *Client) StartCookieQRLogin(ctx context.Context) (*CookieQRStartResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, qrTokenURL, nil)
	if err != nil {
		return nil, domain.Wrap(domain.CodeInternal, err)
	}
	req.Header.Set("User-Agent", clientUA)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Referer", referer+"/")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, domain.Wrap(domain.CodeDriverError, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	var out struct {
		apiEnvelope
		Data struct {
			UID    string `json:"uid"`
			Time   int64  `json:"time"`
			Sign   string `json:"sign"`
			QRCode string `json:"qrcode"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || strings.TrimSpace(out.Data.UID) == "" {
		return nil, domain.Errorf(domain.CodeDriverError, "获取 115 扫码二维码失败")
	}

	content := strings.TrimSpace(out.Data.QRCode)
	if content == "" {
		content = out.Data.UID
	}
	png, err := qrcode.Encode(content, qrcode.Medium, 256)
	if err != nil {
		return nil, domain.Wrap(domain.CodeInternal, err)
	}
	opaque, _ := json.Marshal(cookieQRSession{
		UID:     out.Data.UID,
		Sign:    out.Data.Sign,
		Time:    out.Data.Time,
		Created: time.Now().Unix(),
	})
	return &CookieQRStartResult{
		Token:     base64.RawURLEncoding.EncodeToString(opaque),
		QRImage:   "data:image/png;base64," + base64.StdEncoding.EncodeToString(png),
		QRURL:     content,
		ExpiresIn: qrTimeout,
	}, nil
}

func (c *Client) PollCookieQRLogin(ctx context.Context, opaque string) (*CookieQRPollResult, error) {
	rawSess, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(opaque))
	if err != nil {
		return nil, domain.Errorf(domain.CodeValidation, "扫码会话无效，请重新获取二维码")
	}
	var sess cookieQRSession
	if err := json.Unmarshal(rawSess, &sess); err != nil || sess.UID == "" {
		return nil, domain.Errorf(domain.CodeValidation, "扫码会话无效，请重新获取二维码")
	}
	if time.Now().Unix()-sess.Created > qrTimeout {
		return &CookieQRPollResult{Status: "expired", Message: "二维码已过期，请重新获取"}, nil
	}

	q := url.Values{
		"uid":  {sess.UID},
		"time": {strconv.FormatInt(sess.Time, 10)},
		"sign": {sess.Sign},
		"_":    {strconv.FormatInt(time.Now().Unix(), 10)},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, qrStatusURL+"?"+q.Encode(), nil)
	if err != nil {
		return nil, domain.Wrap(domain.CodeInternal, err)
	}
	req.Header.Set("User-Agent", clientUA)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Referer", referer+"/")
	resp, err := c.http.Do(req)
	if err != nil {
		return &CookieQRPollResult{Status: "waiting", Message: "请使用 115 App 扫码并确认登录"}, nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()

	var st struct {
		apiEnvelope
		Data struct {
			Status int    `json:"status"`
			Msg    string `json:"msg"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &st); err != nil {
		return &CookieQRPollResult{Status: "waiting", Message: "请使用 115 App 扫码并确认登录"}, nil
	}
	switch st.Data.Status {
	case 0:
		return &CookieQRPollResult{Status: "waiting", Message: "请使用 115 App 扫码并确认登录"}, nil
	case 1:
		return &CookieQRPollResult{Status: "waiting", Message: "已扫码，请在手机上确认登录"}, nil
	case -1:
		return &CookieQRPollResult{Status: "expired", Message: "二维码已过期，请重新获取"}, nil
	case -2:
		return &CookieQRPollResult{Status: "failed", Message: "已取消扫码登录"}, nil
	case 2:
		return c.finalizeQRLogin(ctx, sess.UID), nil
	default:
		msg := strings.TrimSpace(st.Data.Msg)
		if msg == "" {
			msg = "请使用 115 App 扫码并确认登录"
		}
		return &CookieQRPollResult{Status: "waiting", Message: msg}, nil
	}
}

func (c *Client) finalizeQRLogin(ctx context.Context, uid string) *CookieQRPollResult {
	form := url.Values{"account": {uid}, "app": {"web"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, qrLoginURL, strings.NewReader(form.Encode()))
	if err != nil {
		return &CookieQRPollResult{Status: "failed", Message: "提交扫码登录失败"}
	}
	req.Header.Set("User-Agent", clientUA)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Referer", referer+"/")
	resp, err := c.http.Do(req)
	if err != nil {
		return &CookieQRPollResult{Status: "failed", Message: "提交扫码登录失败"}
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()

	var out struct {
		apiEnvelope
		Data struct {
			Cookie struct {
				UID  string `json:"UID"`
				CID  string `json:"CID"`
				SEID string `json:"SEID"`
				KID  string `json:"KID"`
			} `json:"cookie"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return &CookieQRPollResult{Status: "failed", Message: "解析 115 登录结果失败"}
	}
	ck := fmt.Sprintf("UID=%s; CID=%s; SEID=%s; KID=%s", out.Data.Cookie.UID, out.Data.Cookie.CID, out.Data.Cookie.SEID, out.Data.Cookie.KID)
	if out.Data.Cookie.UID == "" {
		// 部分接口把 cookie 放在 Set-Cookie
		ck = cookieFromResponse(resp, raw)
	}
	norm, nerr := NormalizeCookie(ck)
	if nerr != nil {
		return &CookieQRPollResult{Status: "failed", Message: "登录完成但未获取到完整 Cookie，请重试"}
	}
	old := c.CurrentCookie()
	if err := c.SetCookie(ctx, norm); err != nil {
		return &CookieQRPollResult{Status: "failed", Message: "保存 Cookie 失败：" + err.Error()}
	}
	prof, err := c.GetAccountProfile(ctx)
	if err != nil {
		_ = c.SetCookie(ctx, old)
		return &CookieQRPollResult{Status: "failed", Message: "Cookie 校验失败：" + err.Error()}
	}
	if c.log != nil {
		c.log.Info("115 Cookie 扫码更新成功", "nickname", prof.Nickname, "membership", prof.Membership)
	}
	return &CookieQRPollResult{
		Status:  "confirmed",
		Message: fmt.Sprintf("扫码成功，115 Cookie 已自动更新（%s · %s）", prof.Nickname, prof.Membership),
		Profile: prof,
	}
}

func cookieFromResponse(resp *http.Response, body []byte) string {
	var parts []string
	if resp != nil {
		for _, c := range resp.Cookies() {
			if c.Name == "" || c.Value == "" {
				continue
			}
			parts = append(parts, c.Name+"="+c.Value)
		}
	}
	if len(parts) == 0 && len(body) > 0 {
		var generic map[string]any
		if json.Unmarshal(body, &generic) == nil {
			if data, ok := generic["data"].(map[string]any); ok {
				if ck, ok := data["cookie"].(map[string]any); ok {
					for k, v := range ck {
						if s, ok := v.(string); ok && s != "" {
							parts = append(parts, k+"="+s)
						}
					}
				}
			}
		}
	}
	return strings.Join(parts, "; ")
}
