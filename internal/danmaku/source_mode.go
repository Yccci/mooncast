package danmaku

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

// 弹幕源代理策略：proxy 表示经弹幕代理（danmu_proxy_url，留空时等同直连），direct 表示强制直连。
const (
	SourceModeProxy  = "proxy"
	SourceModeDirect = "direct"
)

// SourceInfo 描述一个可在设置页单独配置直连/代理并测试连接的弹幕源。
type SourceInfo struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Group string `json:"group"`
}

var danmakuSourceCatalog = []SourceInfo{
	{ID: "tencent", Label: "腾讯视频", Group: "domestic"},
	{ID: "iqiyi", Label: "爱奇艺", Group: "domestic"},
	{ID: "youku", Label: "优酷", Group: "domestic"},
	{ID: "bilibili", Label: "哔哩哔哩", Group: "domestic"},
	{ID: "mango", Label: "芒果TV", Group: "domestic"},
	{ID: "animeko", Label: "Animeko", Group: "anime"},
	{ID: "bahamut", Label: "巴哈姆特", Group: "anime"},
	{ID: "kan360", Label: "360影视", Group: "aggregate"},
	{ID: "aiyifan", Label: "爱壹帆", Group: "overseas"},
}

// SourceCatalog 返回全部可配置弹幕源（按展示顺序）。
func SourceCatalog() []SourceInfo {
	out := make([]SourceInfo, len(danmakuSourceCatalog))
	copy(out, danmakuSourceCatalog)
	return out
}

// IsKnownSource 判断是否为可配置的弹幕源 ID。
func IsKnownSource(id string) bool {
	for _, info := range danmakuSourceCatalog {
		if info.ID == id {
			return true
		}
	}
	return false
}

// NormalizeSourceMode 归一化代理策略，仅 direct 为直连，其余一律按 proxy 处理。
func NormalizeSourceMode(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), SourceModeDirect) {
		return SourceModeDirect
	}
	return SourceModeProxy
}

// SetSourceModes 设置各弹幕源的直连/代理策略（未提供的源默认 proxy，沿用全局弹幕代理）。
// 策略发生变化时清空搜索缓存与源健康熔断，使新策略立即生效。
func (s *Service) SetSourceModes(modes map[string]string) {
	if s == nil {
		return
	}
	normalized := make(map[string]string, len(danmakuSourceCatalog))
	for _, info := range danmakuSourceCatalog {
		normalized[info.ID] = NormalizeSourceMode(modes[info.ID])
	}
	s.sourceModeMu.Lock()
	changed := len(s.sourceModes) != len(normalized)
	if !changed {
		for k, v := range normalized {
			if s.sourceModes[k] != v {
				changed = true
				break
			}
		}
	}
	s.sourceModes = normalized
	s.sourceModeMu.Unlock()
	if !changed {
		return
	}
	s.scheduler.mu.Lock()
	s.scheduler.searches = nil
	s.scheduler.health = nil
	s.scheduler.mu.Unlock()
	if s.log != nil {
		direct := make([]string, 0, len(danmakuSourceCatalog))
		proxy := make([]string, 0, len(danmakuSourceCatalog))
		for _, info := range danmakuSourceCatalog {
			if normalized[info.ID] == SourceModeDirect {
				direct = append(direct, info.Label)
			} else {
				proxy = append(proxy, info.Label)
			}
		}
		s.log.Info(fmt.Sprintf("[弹幕] 源代理策略已更新 | 直连=[%s] | 代理=[%s]",
			strings.Join(direct, " "), strings.Join(proxy, " ")))
	}
}

// SourceModes 返回全部弹幕源当前的直连/代理策略（缺省源为 proxy）。
func (s *Service) SourceModes() map[string]string {
	out := make(map[string]string, len(danmakuSourceCatalog))
	if s == nil {
		for _, info := range danmakuSourceCatalog {
			out[info.ID] = SourceModeProxy
		}
		return out
	}
	s.sourceModeMu.RLock()
	defer s.sourceModeMu.RUnlock()
	for _, info := range danmakuSourceCatalog {
		mode := s.sourceModes[info.ID]
		if mode == "" {
			mode = SourceModeProxy
		}
		out[info.ID] = mode
	}
	return out
}

// sourceUsesDirect 判断某弹幕源是否强制直连（未知源沿用全局弹幕代理）。
func (s *Service) sourceUsesDirect(source string) bool {
	if s == nil || source == "" {
		return false
	}
	s.sourceModeMu.RLock()
	defer s.sourceModeMu.RUnlock()
	return s.sourceModes[source] == SourceModeDirect
}

type danmakuSourceCtxKey struct{}

// withDanmakuSource 在请求上下文标记弹幕源 ID，供传输层按源选择直连或代理。
func withDanmakuSource(ctx context.Context, source string) context.Context {
	if ctx == nil || source == "" {
		return ctx
	}
	return context.WithValue(ctx, danmakuSourceCtxKey{}, source)
}

func danmakuSourceFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(danmakuSourceCtxKey{}).(string); ok {
		return v
	}
	return ""
}

// sourceRouteTransport 依据请求上下文中的弹幕源 ID 在代理传输与直连传输之间分流。
type sourceRouteTransport struct {
	svc     *Service
	proxied http.RoundTripper
	direct  http.RoundTripper
}

func (t *sourceRouteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.svc != nil && t.svc.sourceUsesDirect(danmakuSourceFromContext(req.Context())) {
		return t.direct.RoundTrip(req)
	}
	if t.proxied == nil {
		return t.direct.RoundTrip(req)
	}
	return t.proxied.RoundTrip(req)
}

const (
	sourceTestKeyword = "爱情"
	sourceTestTimeout = 8 * time.Second
)

// SourceTestResult 是单个弹幕源连接测试结果。
type SourceTestResult struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Group     string `json:"group"`
	Mode      string `json:"mode"`
	OK        bool   `json:"ok"`
	LatencyMs int64  `json:"latency_ms"`
	Count     int    `json:"count"`
	Message   string `json:"message,omitempty"`
}

// TestSources 并行测试各弹幕源连通性（使用当前生效的直连/代理策略与实时网络，不走搜索缓存）。
// ids 为空时测试全部已配置弹幕源。
func (s *Service) TestSources(ctx context.Context, ids []string) []SourceTestResult {
	if s == nil {
		return nil
	}
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		if IsKnownSource(id) {
			want[id] = true
		}
	}
	modes := s.SourceModes()
	results := make([]SourceTestResult, 0, len(danmakuSourceCatalog))
	var ch = make(chan SourceTestResult, len(danmakuSourceCatalog))
	total := 0
	for _, info := range danmakuSourceCatalog {
		if len(want) > 0 && !want[info.ID] {
			continue
		}
		total++
		info := info
		go func() {
			res := SourceTestResult{ID: info.ID, Label: info.Label, Group: info.Group, Mode: modes[info.ID]}
			testCtx, cancel := context.WithTimeout(ctx, sourceTestTimeout)
			defer cancel()
			testCtx = withDanmakuSource(testCtx, info.ID)
			start := time.Now()
			var (
				rows []AnimeCandidate
				err  error
			)
			if p := s.provider(info.ID); p != nil {
				rows, err = p.Search(testCtx, sourceTestKeyword)
			} else if info.ID == "kan360" {
				rows, err = SearchKan360(testCtx, s.hc, sourceTestKeyword)
			} else {
				err = fmt.Errorf("源未配置")
			}
			res.LatencyMs = time.Since(start).Milliseconds()
			res.Count = len(rows)
			if err != nil {
				res.Message = shortenSourceTestError(testCtx, err)
			} else {
				res.OK = true
			}
			ch <- res
		}()
	}
	for range total {
		results = append(results, <-ch)
	}
	sort.SliceStable(results, func(i, j int) bool {
		return sourceOrderIndex(results[i].ID) < sourceOrderIndex(results[j].ID)
	})
	if s.log != nil {
		for _, r := range results {
			status := "成功"
			detail := fmt.Sprintf("候选=%d", r.Count)
			if !r.OK {
				status = "失败"
				detail = "原因=" + r.Message
			}
			s.log.Info(fmt.Sprintf("[弹幕] 连接测试 | %s | 方式=%s | %s | %s | %dms",
				r.Label, sourceModeLabel(r.Mode), status, detail, r.LatencyMs))
		}
	}
	return results
}

func sourceOrderIndex(id string) int {
	for i, info := range danmakuSourceCatalog {
		if info.ID == id {
			return i
		}
	}
	return len(danmakuSourceCatalog)
}

func sourceModeLabel(mode string) string {
	if mode == SourceModeDirect {
		return "直连"
	}
	return "代理"
}

func shortenSourceTestError(ctx context.Context, err error) string {
	if err == nil {
		return ""
	}
	if ctx != nil && ctx.Err() != nil {
		return "连接超时"
	}
	msg := strings.TrimSpace(err.Error())
	if msg == "" {
		msg = "连接失败"
	}
	if r := []rune(msg); len(r) > 120 {
		msg = string(r[:120]) + "…"
	}
	return msg
}
