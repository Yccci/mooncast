package pan115

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"mooncast/internal/domain"
)

type fileRow struct {
	FID  flexString `json:"fid"`
	CID  flexString `json:"cid"`
	PID  flexString `json:"pid"`
	Name string     `json:"n"`
	PC   flexString `json:"pc"`
	ICO  string     `json:"ico"`
	FC   int        `json:"fc"`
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
			Count  int       `json:"count"`
			Offset int       `json:"offset"`
			Data   []fileRow `json:"data"`
		}
		raw, err := c.doJSON(ctx, http.MethodGet, webAPIBase+"/files", q, nil, &out)
		if err != nil {
			return nil, err
		}
		if cerr := c.checkEnvelope(raw, "列出 115 目录失败"); cerr != nil {
			return nil, cerr
		}
		if len(out.Data) == 0 {
			break
		}
		for _, row := range out.Data {
			if id := row.id(); id == "" {
				continue
			}
			items = append(items, row.toFileItem())
		}
		offset += len(out.Data)
		total := out.Count
		if total > 0 && offset >= total {
			break
		}
		if len(out.Data) < listPageSize {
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
			FileID   string `json:"file_id"`
			FileName string `json:"file_name"`
			FileSize any    `json:"file_size"`
			PickCode string `json:"pick_code"`
			IsDir    any    `json:"file_category"`
		} `json:"data"`
	}
	raw, err := c.doJSON(ctx, http.MethodGet, webAPIBase+"/files/get_info", q, nil, &out)
	if err != nil {
		return nil, err
	}
	if cerr := c.checkEnvelope(raw, "获取 115 文件信息失败"); cerr != nil {
		return nil, cerr
	}
	if len(out.Data) == 0 || strings.TrimSpace(out.Data[0].FileID) == "" && strings.TrimSpace(out.Data[0].FileName) == "" {
		return nil, domain.Errorf(domain.CodeNotFound, "115 文件不存在")
	}
	d := out.Data[0]
	fid := strings.TrimSpace(d.FileID)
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
			FileID   string `json:"file_id"`
			FileName string `json:"file_name"`
			FileSize any    `json:"file_size"`
			PickCode string `json:"pick_code"`
			PC       string `json:"pc"`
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
	pc := strings.TrimSpace(d.PickCode)
	if pc == "" {
		pc = strings.TrimSpace(d.PC)
	}
	item := &domain.FileItem{
		ID:     strings.TrimSpace(d.FileID),
		Name:   d.FileName,
		Size:   anyToInt64(d.FileSize),
		IDKind: domain.IDStable,
	}
	if item.ID == "" {
		item.ID = id
	}
	return pc, item, nil
}

func (c *Client) ResolveDownload(ctx context.Context, fileID, ua string) (*domain.DownloadInfo, error) {
	id := strings.TrimSpace(fileID)
	if id == "" {
		return nil, domain.Errorf(domain.CodeValidation, "file_id 不能为空")
	}
	pc, info, err := c.pickCodeOf(ctx, id)
	if err != nil {
		return nil, err
	}
	if pc == "" {
		return nil, domain.Errorf(domain.CodeDriverError, "115 未返回 pickcode")
	}
	q := url.Values{"pickcode": {pc}}
	var out struct {
		apiEnvelope
		FileURL  string `json:"file_url"`
		FileName string `json:"file_name"`
		FileSize any    `json:"file_size"`
		Data     struct {
			URL      string `json:"url"`
			FileURL  string `json:"file_url"`
			FileName string `json:"file_name"`
			FileSize any    `json:"file_size"`
		} `json:"data"`
	}
	raw, err := c.doJSON(ctx, http.MethodGet, webAPIBase+"/files/download", q, nil, &out)
	if err != nil {
		return nil, err
	}
	if cerr := c.checkEnvelope(raw, "获取 115 下载链接失败"); cerr != nil {
		return nil, cerr
	}
	dl := strings.TrimSpace(out.FileURL)
	if dl == "" {
		dl = strings.TrimSpace(out.Data.URL)
	}
	if dl == "" {
		dl = strings.TrimSpace(out.Data.FileURL)
	}
	if dl == "" {
		return nil, domain.Errorf(domain.CodeDriverError, "115 未返回下载链接")
	}
	name := strings.TrimSpace(out.FileName)
	if name == "" {
		name = strings.TrimSpace(out.Data.FileName)
	}
	if name == "" && info != nil {
		name = info.Name
	}
	size := anyToInt64(out.FileSize)
	if size == 0 {
		size = anyToInt64(out.Data.FileSize)
	}
	if size == 0 && info != nil {
		size = info.Size
	}
	headers := http.Header{}
	headers.Set("Cookie", c.CurrentCookie())
	headers.Set("Referer", referer+"/")
	headers.Set("User-Agent", clientUA)
	if strings.TrimSpace(ua) != "" {
		headers.Set("User-Agent", ua)
	}
	return &domain.DownloadInfo{
		URL:        dl,
		Headers:    headers,
		Mode:       domain.DownloadProxy,
		Expiration: downloadURLTTLSeconds * time.Second,
		Size:       size,
		FileName:   name,
	}, nil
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
		CID   string `json:"cid"`
		CName string `json:"cname"`
	}
	raw, err := c.doJSON(ctx, http.MethodPost, webAPIBase+"/files/add", nil, form, &out)
	if err != nil {
		return nil, err
	}
	if cerr := c.checkEnvelope(raw, "创建 115 文件夹失败"); cerr != nil {
		return nil, cerr
	}
	id := strings.TrimSpace(out.CID)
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
