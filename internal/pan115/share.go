package pan115

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"mooncast/internal/domain"
)

var (
	re115Share = regexp.MustCompile(`(?i)https?://(?:www\.)?(?:115\.com|115cdn\.com|anxia\.com)/s/([A-Za-z0-9]+)`)
	re115Pwd   = regexp.MustCompile(`(?i)(?:[?&]|#|&amp;)(?:password|pwd)=([A-Za-z0-9]{3,8})`)
)

// IsShareURL 识别 115 / 115cdn / anxia 分享链接。
func IsShareURL(raw string) bool {
	return re115Share.FindStringSubmatch(strings.TrimSpace(raw)) != nil
}

func ParseShareURL(rawURL string) (shareCode, passcode string, err error) {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return "", "", domain.Errorf(domain.CodeValidation, "分享链接不能为空")
	}
	m := re115Share.FindStringSubmatch(u)
	if len(m) < 2 {
		return "", "", domain.Errorf(domain.CodeValidation, "无法从链接中识别 115 分享码")
	}
	shareCode = m[1]
	if parsed, perr := url.Parse(u); perr == nil {
		passcode = NormalizeReceiveCode(parsed.Query().Get("password"))
		if passcode == "" {
			passcode = NormalizeReceiveCode(parsed.Query().Get("pwd"))
		}
	}
	if passcode == "" {
		if pm := re115Pwd.FindStringSubmatch(u); len(pm) >= 2 {
			passcode = NormalizeReceiveCode(pm[1])
		} else if i := strings.Index(u, "#"); i >= 0 {
			frag := strings.TrimSpace(u[i+1:])
			if j := strings.IndexAny(frag, "&?"); j >= 0 {
				frag = frag[:j]
			}
			passcode = NormalizeReceiveCode(frag)
		}
	}
	return shareCode, passcode, nil
}

// NormalizeReceiveCode 去掉「提取码: xxxx」等尾巴，只留 3～8 位字母数字。
func NormalizeReceiveCode(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if dec, err := url.QueryUnescape(raw); err == nil && strings.TrimSpace(dec) != "" {
		raw = strings.TrimSpace(dec)
	}
	var b strings.Builder
	for _, r := range raw {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			b.WriteRune(r)
			if b.Len() >= 8 {
				break
			}
			continue
		}
		break
	}
	out := b.String()
	if len(out) < 3 {
		return ""
	}
	return out
}

// CanonicalShareURL 去掉 password 后面拼上的「提取码」等脏文本。
func CanonicalShareURL(rawURL string) (clean, code, pwd string, err error) {
	code, pwd, err = ParseShareURL(rawURL)
	if err != nil {
		return "", "", "", err
	}
	host := "115cdn.com"
	low := strings.ToLower(rawURL)
	switch {
	case strings.Contains(low, "anxia.com"):
		host = "anxia.com"
	case strings.Contains(low, "115.com") && !strings.Contains(low, "115cdn.com"):
		host = "115.com"
	}
	clean = "https://" + host + "/s/" + code
	if pwd != "" {
		clean += "?password=" + pwd
	}
	return clean, code, pwd, nil
}

type shareFileRow struct {
	FID  flexString `json:"fid"`
	CID  flexString `json:"cid"`
	PID  flexString `json:"pid"`
	Name string     `json:"n"`
	ICO  string     `json:"ico"`
	FC   flexInt    `json:"fc"`
	Size any        `json:"s"`
	PC   flexString `json:"pc"`
}

func (r shareFileRow) isDir() bool {
	if r.FC == 1 {
		return false
	}
	if r.FC == 0 {
		return true
	}
	fid := strings.TrimSpace(string(r.FID))
	return fid == "" || fid == "0"
}

func (r shareFileRow) id() string {
	if r.isDir() {
		if id := strings.TrimSpace(string(r.CID)); id != "" {
			return id
		}
	}
	if id := strings.TrimSpace(string(r.FID)); id != "" && id != "0" {
		return id
	}
	return strings.TrimSpace(string(r.CID))
}

type shareSnapData struct {
	Count     int            `json:"count"`
	NextOff   int            `json:"next_offset"`
	List      []shareFileRow `json:"list"`
	ShareInfo struct {
		ShareTitle string `json:"share_title"`
		ShareState int    `json:"share_state"`
	} `json:"shareinfo"`
}

func (c *Client) snapShare(ctx context.Context, shareCode, receiveCode, cid string, offset int) (*shareSnapData, error) {
	if strings.TrimSpace(cid) == "" {
		cid = "0"
	}
	q := url.Values{
		"share_code":   {shareCode},
		"receive_code": {receiveCode},
		"cid":          {cid},
		"limit":        {"115"},
		"offset":       {strconv.Itoa(offset)},
		"asc":          {"0"},
		"format":       {"json"},
	}
	var out struct {
		apiEnvelope
		Data json.RawMessage `json:"data"`
	}
	raw, err := c.doJSONAuth(ctx, http.MethodGet, cdnAPIBase+"/webapi/share/snap", q, nil, &out, false)
	if err != nil {
		raw, err = c.doJSONAuth(ctx, http.MethodGet, webAPIBase+"/share/snap", q, nil, &out, false)
		if err != nil {
			return nil, err
		}
	}
	if cerr := c.checkEnvelope(raw, "解析 115 分享失败"); cerr != nil {
		return nil, mapShareError(cerr)
	}
	var data shareSnapData
	if len(bytes.TrimSpace(out.Data)) > 0 && out.Data[0] == '{' {
		if uerr := json.Unmarshal(out.Data, &data); uerr != nil {
			return nil, domain.Errorf(domain.CodeDriverError, "115 分享目录解析失败")
		}
	}
	return &data, nil
}

func mapShareError(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	low := strings.ToLower(msg)
	for _, pat := range []string{"过期", "取消", "不存在", "删除", "失效", "违规"} {
		if strings.Contains(msg, pat) || strings.Contains(low, pat) {
			return domain.Errorf(domain.CodeNotFound, "%s", msg)
		}
	}
	return err
}

type ShareFileItem struct {
	FID           string `json:"fid"`
	FileName      string `json:"file_name"`
	Size          int64  `json:"size"`
	IsDir         bool   `json:"is_dir"`
	ShareFidToken string `json:"share_fid_token"`
	RelPath       string `json:"rel_path"`
	IsVideo       bool   `json:"is_video"`
	IsSubtitle    bool   `json:"is_subtitle"`
}

func isVideoFilename(name string) bool {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(name))) {
	case ".mp4", ".mkv", ".avi", ".ts", ".mov", ".wmv", ".flv", ".webm", ".m2ts", ".rmvb", ".mpg", ".mpeg", ".m4v":
		return true
	default:
		return false
	}
}

func isSubtitleFilename(name string) bool {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(name))) {
	case ".srt", ".ass", ".ssa", ".vtt":
		return true
	default:
		return false
	}
}

func (c *Client) listShareDir(ctx context.Context, shareCode, receiveCode, cid string) ([]ShareFileItem, error) {
	var all []ShareFileItem
	offset := 0
	for {
		data, err := c.snapShare(ctx, shareCode, receiveCode, cid, offset)
		if err != nil {
			return nil, err
		}
		if len(data.List) == 0 {
			break
		}
		for _, row := range data.List {
			isDir := row.isDir()
			id := row.id()
			if id == "" {
				continue
			}
			name := strings.TrimSpace(row.Name)
			all = append(all, ShareFileItem{
				FID:           id,
				FileName:      name,
				Size:          anyToInt64(row.Size),
				IsDir:         isDir,
				ShareFidToken: strings.TrimSpace(string(row.PC)),
				RelPath:       name,
				IsVideo:       !isDir && isVideoFilename(name),
				IsSubtitle:    !isDir && isSubtitleFilename(name),
			})
		}
		offset += len(data.List)
		if data.Count > 0 && offset >= data.Count {
			break
		}
		if len(data.List) < 115 {
			break
		}
	}
	return all, nil
}

func (c *Client) InspectShareFiles(ctx context.Context, shareURL, passcode string) (title, shareCode, stoken string, items []ShareFileItem, err error) {
	shareCode, urlPwd, err := ParseShareURL(shareURL)
	if err != nil {
		return "", "", "", nil, err
	}
	passcode = NormalizeReceiveCode(passcode)
	if passcode == "" {
		passcode = urlPwd
	}
	data, err := c.snapShare(ctx, shareCode, passcode, "0", 0)
	if err != nil {
		return "", "", "", nil, err
	}
	title = strings.TrimSpace(data.ShareInfo.ShareTitle)
	top, err := c.listShareDir(ctx, shareCode, passcode, "0")
	if err != nil {
		return "", "", "", nil, err
	}
	var result []ShareFileItem
	var walk func(list []ShareFileItem, prefix string, depth int) error
	walk = func(list []ShareFileItem, prefix string, depth int) error {
		for _, it := range list {
			rel := it.FileName
			if prefix != "" {
				rel = prefix + "/" + it.FileName
			}
			it.RelPath = rel
			if !it.IsDir {
				result = append(result, it)
				continue
			}
			if depth >= 2 {
				result = append(result, it)
				continue
			}
			sub, serr := c.listShareDir(ctx, shareCode, passcode, it.FID)
			if serr != nil || len(sub) == 0 {
				result = append(result, it)
				continue
			}
			if err := walk(sub, rel, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(top, "", 0); err != nil {
		return "", "", "", nil, err
	}
	if title == "" && len(result) > 0 {
		title = result[0].FileName
	}
	return title, shareCode, passcode, result, nil
}

func (c *Client) SaveShareFiles(ctx context.Context, shareCode, receiveCode, toDirFID string, items []ShareFileItem) ([]string, error) {
	if len(items) == 0 {
		return nil, domain.Errorf(domain.CodeValidation, "请选择至少一个要转存的文件")
	}
	ids := make([]string, 0, len(items))
	for _, it := range items {
		if id := strings.TrimSpace(it.FID); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, domain.Errorf(domain.CodeValidation, "请选择至少一个要转存的文件")
	}
	target := strings.TrimSpace(toDirFID)
	if target == "" {
		target = "0"
	}
	form := url.Values{
		"share_code":   {shareCode},
		"receive_code": {receiveCode},
		"file_id":      {strings.Join(ids, ",")},
		"cid":          {target},
		"is_check":     {"0"},
	}
	raw, err := c.doJSON(ctx, http.MethodPost, cdnAPIBase+"/webapi/share/receive", nil, form, nil)
	if err != nil {
		raw, err = c.doJSON(ctx, http.MethodPost, webAPIBase+"/share/receive", nil, form, nil)
		if err != nil {
			return nil, err
		}
	}
	if cerr := c.checkEnvelope(raw, "转存 115 分享失败"); cerr != nil {
		if !isDuplicateReceive(raw) {
			return nil, mapShareError(cerr)
		}
	}
	return c.waitSavedFileIDs(ctx, target, len(ids))
}

func isDuplicateReceive(raw []byte) bool {
	if envelopeErrno(raw) == 4100024 {
		return true
	}
	var env apiEnvelope
	if json.Unmarshal(raw, &env) != nil {
		return false
	}
	msg := env.errMsg("")
	for _, hint := range []string{"文件已接收", "无需重复接收", "已接收，无需重复接收"} {
		if strings.Contains(msg, hint) {
			return true
		}
	}
	return false
}

func (c *Client) waitSavedFileIDs(ctx context.Context, dirID string, minCount int) ([]string, error) {
	if minCount < 1 {
		minCount = 1
	}
	deadline := time.Now().Add(6 * time.Second)
	var last []string
	for {
		items, err := c.ListFiles(ctx, dirID)
		if err == nil {
			ids := make([]string, 0, len(items))
			for _, it := range items {
				if id := strings.TrimSpace(it.ID); id != "" {
					ids = append(ids, id)
				}
			}
			last = ids
			if len(ids) >= minCount {
				return ids, nil
			}
		}
		if time.Now().After(deadline) {
			return last, nil
		}
		select {
		case <-ctx.Done():
			return last, ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
	}
}

func (c *Client) SaveShareFilesBySubDir(ctx context.Context, shareCode, receiveCode, rootDirFID, _ string, items []ShareFileItem, _ map[string]string, _ []ShareFileItem) ([]string, error) {
	return c.SaveShareFiles(ctx, shareCode, receiveCode, rootDirFID, items)
}

// CheckSharePublic 不依赖管理员 Cookie 的分享验活（搜片过滤用）。
func CheckSharePublic(ctx context.Context, httpClient *http.Client, shareURL, password string) (ok bool, reason string, shareSize int64) {
	ok, reason, shareSize, _ = CheckSharePublicWithFileCount(ctx, httpClient, shareURL, password)
	return
}

// CheckSharePublicWithFileCount also returns a confirmed file count if available.
func CheckSharePublicWithFileCount(ctx context.Context, httpClient *http.Client, shareURL, password string) (ok bool, reason string, shareSize int64, fileCount int) {
	code, urlPwd, err := ParseShareURL(shareURL)
	if err != nil {
		return false, "无效 115 分享链接", 0, 0
	}
	password = NormalizeReceiveCode(password)
	if password == "" {
		password = urlPwd
	}
	q := url.Values{
		"share_code":   {code},
		"receive_code": {password},
		"cid":          {"0"},
		"limit":        {"20"},
		"offset":       {"0"},
		"format":       {"json"},
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 6 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cdnAPIBase+"/webapi/share/snap?"+q.Encode(), nil)
	if err != nil {
		return false, "构造请求失败", 0, 0
	}
	req.Header.Set("User-Agent", clientUA)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Referer", "https://115cdn.com/s/"+code+"?password="+password+"&")
	resp, err := httpClient.Do(req)
	if err != nil {
		return false, "请求超时或网络波动", 0, 0
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	var env apiEnvelope
	if json.Unmarshal(body, &env) != nil {
		return false, "115 分享接口返回异常", 0, 0
	}
	if !env.ok() {
		msg := env.errMsg("115 分享无效")
		return false, msg, 0, 0
	}
	var parsed struct {
		Data struct {
			Count int `json:"count"`
			List  []struct {
				Size any `json:"s"`
			} `json:"list"`
		} `json:"data"`
	}
	_ = json.Unmarshal(body, &parsed)
	var total int64
	for _, it := range parsed.Data.List {
		total += anyToInt64(it.Size)
	}
	// A snap count is a top-level item count, not a recursive file count.
	// Only use it if all entries were returned and each is explicitly a file.
	var snapshot struct {
		Data shareSnapData `json:"data"`
	}
	count := 0
	if json.Unmarshal(body, &snapshot) == nil {
		count = confirmedFlatFileCount(snapshot.Data)
	}
	return true, "", total, count
}

func confirmedFlatFileCount(data shareSnapData) int {
	if data.Count <= 0 || data.Count != len(data.List) {
		return 0
	}
	for _, row := range data.List {
		if row.isDir() || strings.TrimSpace(string(row.FID)) == "" || string(row.FID) == "0" {
			return 0
		}
	}
	return data.Count
}
