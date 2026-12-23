package pan115

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"mooncast/internal/domain"
)

type fileRow struct {
	FID  flexString `json:"fid"`
	CID  flexString `json:"cid"`
	PID  flexString `json:"pid"`
	Name string     `json:"n"`
	PC   flexString `json:"pc"`
	ICO  string     `json:"ico"`
	FC   flexInt    `json:"fc"`
	Size any        `json:"s"`
}

func (r fileRow) isDir() bool {
	if r.FC == 1 {
		return false
	}
	if r.FC == 0 {
		return true
	}
	fid := strings.TrimSpace(string(r.FID))
	return fid == "" || fid == "0"
}

func (r fileRow) id() string {
	if r.isDir() {
		if id := strings.TrimSpace(string(r.CID)); id != "" && id != "0" {
			return id
		}
	}
	if id := strings.TrimSpace(string(r.FID)); id != "" && id != "0" {
		return id
	}
	return strings.TrimSpace(string(r.CID))
}

func (r fileRow) parentID() string {
	if p := strings.TrimSpace(string(r.PID)); p != "" {
		return p
	}
	if r.isDir() {
		return ""
	}
	return strings.TrimSpace(string(r.CID))
}

func (r fileRow) toFileItem() domain.FileItem {
	return domain.FileItem{
		ID:       r.id(),
		ParentID: r.parentID(),
		Name:     r.Name,
		Size:     anyToInt64(r.Size),
		IsDir:    r.isDir(),
		IDKind:   domain.IDStable,
	}
}

func (c *Client) ListFiles(ctx context.Context, parentID string) ([]domain.FileItem, error) {
	parent := strings.TrimSpace(parentID)
	if parent == "" || parent == "/" || parent == "root" {
		parent = "0"
	}
	var items []domain.FileItem
	offset := 0
	for {
		q := url.Values{
			"aid":      {"1"},
			"cid":      {parent},
			"o":        {"user_ptime"},
			"asc":      {"0"},
			"offset":   {strconv.Itoa(offset)},
			"show_dir": {"1"},
			"limit":    {strconv.Itoa(listPageSize)},
			"code":     {""},
			"scid":     {""},
			"snap":     {"0"},
			"natsort":  {"1"},
			"format":   {"json"},
			"fc_mix":   {"0"},
		}
		var out struct {
			apiEnvelope
			Count  int             `json:"count"`
			Offset int             `json:"offset"`
			Data   json.RawMessage `json:"data"`
		}
		raw, err := c.doJSON(ctx, http.MethodGet, webAPIBase+"/files", q, nil, &out)
		if err != nil {
			return nil, err
		}
		if cerr := c.checkEnvelope(raw, "列出 115 目录失败"); cerr != nil {
			return nil, cerr
		}
		rows := decodeFileRows(out.Data)
		if len(rows) == 0 {
			break
		}
		for _, row := range rows {
			if id := row.id(); id == "" {
				continue
			}
			items = append(items, row.toFileItem())
		}
		offset += len(rows)
		total := out.Count
		if total > 0 && offset >= total {
			break
		}
		if len(rows) < listPageSize {
			break
		}
	}
	return items, nil
}

func (c *Client) GetFileInfo(ctx context.Context, fileID string) (*domain.FileItem, error) {
	id := strings.TrimSpace(fileID)
	if id == "" || id == "0" || id == "/" || id == "root" {
		return &domain.FileItem{ID: "0", Name: "根目录", IsDir: true, IDKind: domain.IDStable}, nil
	}
	q := url.Values{"file_id": {id}}
	var out struct {
		apiEnvelope
		Data []struct {
			FileID   flexString `json:"file_id"`
			FileName string     `json:"file_name"`
			FileSize any        `json:"file_size"`
			PickCode flexString `json:"pick_code"`
			PC       flexString `json:"pc"`
			IsDir    any        `json:"file_category"`
		} `json:"data"`
	}
	raw, err := c.doJSON(ctx, http.MethodGet, webAPIBase+"/files/get_info", q, nil, &out)
	if err != nil {
		return nil, err
	}
	if cerr := c.checkEnvelope(raw, "获取 115 文件信息失败"); cerr != nil {
		return nil, cerr
	}
	if len(out.Data) == 0 || strings.TrimSpace(string(out.Data[0].FileID)) == "" && strings.TrimSpace(out.Data[0].FileName) == "" {
		return nil, domain.Errorf(domain.CodeNotFound, "115 文件不存在")
	}
	d := out.Data[0]
	fid := strings.TrimSpace(string(d.FileID))
	if fid == "" {
		fid = id
	}
	return &domain.FileItem{
		ID:     fid,
		Name:   d.FileName,
		Size:   anyToInt64(d.FileSize),
		IsDir:  anyToInt64(d.IsDir) == 0,
		IDKind: domain.IDStable,
	}, nil
}

func (c *Client) pickCodeOf(ctx context.Context, fileID string) (string, *domain.FileItem, error) {
	id := strings.TrimSpace(fileID)
	q := url.Values{"file_id": {id}}
	var out struct {
		apiEnvelope
		Data []struct {
			FileID   flexString `json:"file_id"`
			FileName string     `json:"file_name"`
			FileSize any        `json:"file_size"`
			PickCode flexString `json:"pick_code"`
			PC       flexString `json:"pc"`
		} `json:"data"`
	}
	raw, err := c.doJSON(ctx, http.MethodGet, webAPIBase+"/files/get_info", q, nil, &out)
	if err != nil {
		return "", nil, err
	}
	if cerr := c.checkEnvelope(raw, "获取 115 文件信息失败"); cerr != nil {
		return "", nil, cerr
	}
	if len(out.Data) == 0 {
		return "", nil, domain.Errorf(domain.CodeNotFound, "115 文件不存在")
	}
	d := out.Data[0]
	pc := strings.TrimSpace(string(d.PickCode))
	if pc == "" {
		pc = strings.TrimSpace(string(d.PC))
	}
	item := &domain.FileItem{
		ID:     strings.TrimSpace(string(d.FileID)),
		Name:   d.FileName,
		Size:   anyToInt64(d.FileSize),
		IDKind: domain.IDStable,
	}
	if item.ID == "" {
		item.ID = id
	}
	return pc, item, nil
}

func (c *Client) RememberSharePlay(shareCode, receiveCode, fileID, name string, size int64) {
	fileID = strings.TrimSpace(fileID)
	shareCode = strings.TrimSpace(shareCode)
	if fileID == "" || shareCode == "" {
		return
	}
	c.mu.Lock()
	if c.sharePlay == nil {
		c.sharePlay = map[string]sharePlayRef{}
	}
	c.sharePlay[fileID] = sharePlayRef{
		ShareCode:   shareCode,
		ReceiveCode: NormalizeReceiveCode(receiveCode),
		FileID:      fileID,
		Name:        strings.TrimSpace(name),
		Size:        size,
	}
	c.mu.Unlock()
}

func (c *Client) sharePlayOf(fileID string) (sharePlayRef, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	ref, ok := c.sharePlay[strings.TrimSpace(fileID)]
	return ref, ok
}

func (c *Client) ResolveDownload(ctx context.Context, fileID, ua string) (*domain.DownloadInfo, error) {
	return c.resolveDownload(ctx, fileID, ua, false)
}

// ResolveProxyDownload prefers OpenList's encrypted Chrome downurl endpoint,
// while retaining the account Cookie in the returned headers for server-side
// streaming. The caller must never expose these headers to a client.
func (c *Client) ResolveProxyDownload(ctx context.Context, fileID, ua string) (*domain.DownloadInfo, error) {
	return c.resolveDownload(ctx, fileID, ua, true)
}

// ResolveNativeDownload issues a per-file CDN URL, following the Link pattern
// used by OpenList's 115 drivers. Only non-secret playback headers are returned.
// Account cookies stay on the server; a CDN that requires them must fail closed.
func (c *Client) ResolveNativeDownload(ctx context.Context, fileID string) (*domain.DownloadInfo, error) {
	dl, err := c.ResolveProxyDownload(ctx, fileID, clientUA)
	if err != nil {
		return nil, err
	}
	if dl == nil {
		return nil, domain.Errorf(domain.CodeDriverError, "115 未返回原画直链")
	}
	u, err := url.Parse(strings.TrimSpace(dl.URL))
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return nil, domain.Errorf(domain.CodeDriverError, "115 原画直链无效")
	}
	direct := *dl
	direct.URL = u.String()
	direct.Mode = domain.DownloadRedirect
	direct.Headers = make(http.Header)
	for _, key := range []string{"User-Agent", "Referer", "Origin"} {
		if value := dl.Headers.Get(key); value != "" {
			direct.Headers.Set(key, value)
		}
	}
	// Preserve the actual signing UA, without exporting any Cookie.
	if direct.Headers.Get("User-Agent") == "" {
		direct.Headers.Set("User-Agent", clientUA)
	}
	return &direct, nil
}

func (c *Client) resolveDownload(ctx context.Context, fileID, ua string, preferChrome bool) (*domain.DownloadInfo, error) {
	id := strings.TrimSpace(fileID)
	if id == "" {
		return nil, domain.Errorf(domain.CodeValidation, "file_id 不能为空")
	}
	pc, info, err := c.pickCodeOf(ctx, id)
	if err != nil {
		if ref, ok := c.sharePlayOf(id); ok {
			return c.ResolveShareDownload(ctx, ref.ShareCode, ref.ReceiveCode, ref.FileID, ua)
		}
		return nil, err
	}
	if pc == "" {
		if ref, ok := c.sharePlayOf(id); ok && preferChrome {
			return c.ResolveShareDownload(ctx, ref.ShareCode, ref.ReceiveCode, ref.FileID, ua)
		}
		return nil, domain.Errorf(domain.CodeDriverError, "115 未返回 pickcode")
	}
	// OpenList's ordinary 115 Link uses the encrypted downurl endpoint.
	// Keep the existing web endpoint as a fallback for compatible accounts.
	var chromeErr error
	if preferChrome {
		if dl, err := c.resolveChromeDownload(ctx, pc, ua, info); err == nil && dl != nil {
			return dl, nil
		} else {
			chromeErr = err
		}
	}
	q := url.Values{"pickcode": {pc}}
	var link downloadLinkHeaders
	raw, err := c.doJSONWithLinkHeaders(ctx, http.MethodGet, webAPIBase+"/files/download", q, nil, nil, true, &link)
	if err != nil {
		return nil, err
	}
	if cerr := c.checkEnvelope(raw, "获取 115 下载链接失败"); cerr != nil {
		if isSizeLimitError(raw) {
			if preferChrome && chromeErr != nil {
				return nil, chromeErr
			}
			return c.resolveChromeDownload(ctx, pc, ua, info)
		}
		return nil, cerr
	}
	urls := collectHTTPURLs(parseRawJSON(raw))
	if len(urls) == 0 {
		if preferChrome && chromeErr != nil {
			return nil, chromeErr
		}
		return c.resolveChromeDownload(ctx, pc, ua, info)
	}
	name := ""
	size := int64(0)
	var parsed struct {
		FileName string `json:"file_name"`
		FileSize any    `json:"file_size"`
	}
	_ = json.Unmarshal(raw, &parsed)
	name = strings.TrimSpace(parsed.FileName)
	size = anyToInt64(parsed.FileSize)
	if name == "" && info != nil {
		name = info.Name
	}
	if size == 0 && info != nil {
		size = info.Size
	}
	dl := c.downloadInfo(urls[0], ua, name, size)
	dl.Source = "files/download"
	applyDownloadLinkHeaders(dl, link)
	if preferChrome && chromeErr != nil {
		dl.FallbackReason = "chrome/downurl:resolve_error"
	}
	return dl, nil
}

func (c *Client) CreateFolder(ctx context.Context, parentID, name string) (*domain.FileItem, error) {
	parent := strings.TrimSpace(parentID)
	if parent == "" || parent == "/" || parent == "root" {
		parent = "0"
	}
	folderName := strings.TrimSpace(name)
	if folderName == "" {
		return nil, domain.Errorf(domain.CodeValidation, "文件夹名称不能为空")
	}
	form := url.Values{"pid": {parent}, "cname": {folderName}}
	var out struct {
		apiEnvelope
		CID    flexString      `json:"cid"`
		CName  string          `json:"cname"`
		FileID flexString      `json:"file_id"`
		Data   json.RawMessage `json:"data"`
	}
	raw, err := c.doJSON(ctx, http.MethodPost, webAPIBase+"/files/add", nil, form, &out)
	if err != nil {
		return nil, err
	}
	id := firstNonEmpty(string(out.CID), string(out.FileID), folderIDFromData(out.Data))
	if cerr := c.checkEnvelope(raw, "创建 115 文件夹失败"); cerr != nil {
		if existing := c.findChildDir(ctx, parent, folderName); existing != "" {
			id = existing
		} else if id == "" {
			return nil, cerr
		}
	}
	if id == "" {
		if existing := c.findChildDir(ctx, parent, folderName); existing != "" {
			id = existing
		}
	}
	if id == "" {
		return nil, domain.Errorf(domain.CodeDriverError, "创建 115 文件夹失败")
	}
	return &domain.FileItem{
		ID:       id,
		ParentID: parent,
		Name:     folderName,
		IsDir:    true,
		IDKind:   domain.IDStable,
	}, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" && s != "0" {
			return s
		}
	}
	return ""
}

func folderIDFromData(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return ""
	}
	var inner struct {
		CID    flexString `json:"cid"`
		ID     flexString `json:"id"`
		FileID flexString `json:"file_id"`
	}
	if json.Unmarshal(raw, &inner) != nil {
		return ""
	}
	return firstNonEmpty(string(inner.CID), string(inner.ID), string(inner.FileID))
}

func (c *Client) findChildDir(ctx context.Context, parentID, name string) string {
	items, err := c.ListFiles(ctx, parentID)
	if err != nil {
		return ""
	}
	for _, it := range items {
		if it.IsDir && it.Name == name {
			return it.ID
		}
	}
	return ""
}

func (c *Client) PermanentDelete(ctx context.Context, fileIDs []string) error {
	ids := make([]string, 0, len(fileIDs))
	for _, id := range fileIDs {
		if id = strings.TrimSpace(id); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	form := url.Values{}
	for i, id := range ids {
		form.Set("fid["+strconv.Itoa(i)+"]", id)
	}
	raw, err := c.doJSON(ctx, http.MethodPost, webAPIBase+"/rb/delete", nil, form, nil)
	if err != nil {
		return err
	}
	return c.checkEnvelope(raw, "删除 115 文件失败")
}

func (c *Client) MoveFiles(ctx context.Context, fileIDs []string, targetParentID, _ string) error {
	ids := make([]string, 0, len(fileIDs))
	for _, id := range fileIDs {
		if id = strings.TrimSpace(id); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	target := strings.TrimSpace(targetParentID)
	if target == "" {
		target = "0"
	}
	form := url.Values{"pid": {target}}
	for i, id := range ids {
		form.Set("fid["+strconv.Itoa(i)+"]", id)
	}
	raw, err := c.doJSON(ctx, http.MethodPost, webAPIBase+"/files/move", nil, form, nil)
	if err != nil {
		return err
	}
	return c.checkEnvelope(raw, "移动 115 文件失败")
}

func (c *Client) InvalidateDirCache(dirPath string) {
	clean := "/" + strings.Trim(strings.TrimSpace(dirPath), "/")
	c.mu.Lock()
	delete(c.dirCache, clean)
	c.mu.Unlock()
}

func (c *Client) EnsureDirPath(ctx context.Context, dirPath string) (string, error) {
	clean := "/" + strings.Trim(strings.TrimSpace(dirPath), "/")
	if clean == "/" {
		return "0", nil
	}
	c.mu.RLock()
	if cached, ok := c.dirCache[clean]; ok && cached != "" {
		c.mu.RUnlock()
		return cached, nil
	}
	c.mu.RUnlock()

	segs := strings.Split(strings.TrimPrefix(clean, "/"), "/")
	curID := "0"
	builtPath := ""
	for _, seg := range segs {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		builtPath += "/" + seg
		c.mu.RLock()
		cached := c.dirCache[builtPath]
		c.mu.RUnlock()
		if cached != "" {
			curID = cached
			continue
		}
		items, err := c.ListFiles(ctx, curID)
		if err != nil {
			return "", err
		}
		foundID := ""
		for _, it := range items {
			if it.IsDir && it.Name == seg {
				foundID = it.ID
				break
			}
		}
		if foundID == "" {
			created, err := c.CreateFolder(ctx, curID, seg)
			if err != nil {
				return "", err
			}
			foundID = created.ID
		}
		c.mu.Lock()
		c.dirCache[builtPath] = foundID
		c.mu.Unlock()
		curID = foundID
	}
	return curID, nil
}
