package danmaku

import (
	"context"
	"encoding/json"
	"math"
)

const (
	ModeScroll = 1
	ModeBottom = 4
	ModeTop    = 5

	DefaultColorRGB = 16777215 // #FFFFFF
)

// Comment 表示单条标准化弹幕。
type Comment struct {
	TimeSec float64 // 出现时间（秒）
	Mode    int     // 1=滚动, 4=底部, 5=顶部
	Color   int     // 十进制 RGB (0..16777215)
	Text    string  // 弹幕文本
	Like    int     // 点赞权重（用于均匀抽样优先保留高赞弹幕）
}

// MarshalJSON 序列化为四端通用的极简二维数组格式 [time_sec, mode, color, text]，体积比对象数组小 55%+。
func (c Comment) MarshalJSON() ([]byte, error) {
	t := math.Round(c.TimeSec*100) / 100
	if t < 0 {
		t = 0
	}
	mode := c.Mode
	if mode != ModeBottom && mode != ModeTop {
		mode = ModeScroll
	}
	color := c.Color
	if color <= 0 || color > 0xFFFFFF {
		color = DefaultColorRGB
	}
	return json.Marshal([4]any{t, mode, color, c.Text})
}

// UnmarshalJSON 反序列化 [time_sec, mode, color, text]。
func (c *Comment) UnmarshalJSON(data []byte) error {
	var arr [4]json.RawMessage
	if err := json.Unmarshal(data, &arr); err != nil {
		return err
	}
	_ = json.Unmarshal(arr[0], &c.TimeSec)
	_ = json.Unmarshal(arr[1], &c.Mode)
	_ = json.Unmarshal(arr[2], &c.Color)
	_ = json.Unmarshal(arr[3], &c.Text)
	if c.Mode != ModeBottom && c.Mode != ModeTop {
		c.Mode = ModeScroll
	}
	if c.Color <= 0 || c.Color > 0xFFFFFF {
		c.Color = DefaultColorRGB
	}
	return nil
}

// MatchRequest 描述一次自动弹幕匹配请求（四端统一入参）。
type MatchRequest struct {
	// 仅由服务端填充，避免客户端伪造影库映射。
	LibraryIdentity string   `json:"-"`
	OriginalTitle   string   `json:"-"`
	TMDBID          int      `json:"-"`
	AltTitles       []string `json:"-"`
	Viewer          int64    `json:"-"`
	Title           string   `json:"title"`
	FileName        string   `json:"file_name"`
	MediaType       string   `json:"media_type"` // "movie" | "tv" | "anime" | ""
	Year            int      `json:"year"`
	Season          int      `json:"season"`
	Episode         int      `json:"episode"`
	DurationSec     float64  `json:"duration_sec"`
	MediaKey        string   `json:"media_key"`
	Force           bool     `json:"force"`
	// 可选手动绑定覆盖（用户手选源跨集沿用）
	BindProvider      string  `json:"bind_provider,omitempty"`
	BindExternalID    string  `json:"bind_external_id,omitempty"`
	BindTitle         string  `json:"bind_title,omitempty"`
	BindYear          int     `json:"bind_year,omitempty"`
	BindOffsetSec     float64 `json:"bind_offset_sec,omitempty"`
	BindEpisodeOffset int     `json:"bind_episode_offset,omitempty"`
	EpisodeOverride   int     `json:"episode_override,omitempty"`
}

// AnimeCandidate 表示某个平台搜索到的作品候选。
type AnimeCandidate struct {
	Provider     string             `json:"provider"`       // tencent | iqiyi | bilibili | mango | youku | animeko | bahamut
	ProviderName string             `json:"provider_label"` // 腾讯视频 | 爱奇艺 | 哔哩哔哩 | 芒果TV | 优酷 | Animeko | 巴哈姆特
	ExternalID   string             `json:"external_id"`    // 平台作品ID或360聚合直链标识
	PlayURL      string             `json:"play_url,omitempty"`
	Title        string             `json:"title"`
	MediaType    string             `json:"media_type"` // movie | tv | anime | variety
	Year         int                `json:"year"`
	Season       int                `json:"season,omitempty"`
	EpisodeCount int                `json:"episode_count"`
	Channel      string             `json:"channel,omitempty"`
	Episodes     []EpisodeCandidate `json:"episodes,omitempty"`
	Score        int                `json:"score,omitempty"`
}

// EpisodeCandidate 表示某作品下的一集（或电影正片）。
type EpisodeCandidate struct {
	EpisodeNum     int    `json:"episode_num"`
	Title          string `json:"title"`
	EpisodeID      string `json:"episode_id"` // 用于拉取弹幕的唯一标识（URL / vid / cid）
	PlayURL        string `json:"play_url,omitempty"`
	DurationSec    int    `json:"duration_sec,omitempty"`
	alternateTitle string // supplementary upstream title; never serialized to clients
}

// QualityStats 吸收并强化猫窝 dmQuality 的三项核心质量指标，用于服务端自动筛除错配源。
type QualityStats struct {
	Count     int     `json:"count"`
	Scroll    int     `json:"scroll"`
	Top       int     `json:"top"`
	Bottom    int     `json:"bottom"`
	MaxTime   float64 `json:"max_time_sec"`
	P95Time   float64 `json:"p95_time_sec"`
	Cover     float64 `json:"cover"`
	PeakShare float64 `json:"peak_share"`
}

// MatchSource 描述多源合并时每个参与来源的元数据。
type MatchSource struct {
	Provider      string `json:"provider"`
	ProviderLabel string `json:"provider_label"`
	ExternalID    string `json:"external_id,omitempty"`
	Title         string `json:"title,omitempty"`
	EpisodeNum    int    `json:"episode_num,omitempty"`
	EpisodeTitle  string `json:"episode_title,omitempty"`
	Count         int    `json:"count"`
}

// MatchMeta 返回给客户端的匹配元数据。
type MatchMeta struct {
	Provider      string        `json:"provider"`
	ProviderLabel string        `json:"provider_label"`
	ExternalID    string        `json:"external_id"`
	Title         string        `json:"title"`
	Year          int           `json:"year,omitempty"`
	EpisodeNum    int           `json:"episode_num,omitempty"`
	EpisodeTitle  string        `json:"episode_title,omitempty"`
	Count         int           `json:"count"`
	MaxTimeSec    float64       `json:"max_time_sec"`
	Cover         float64       `json:"cover,omitempty"`
	PeakShare     float64       `json:"peak_share,omitempty"`
	Confidence    int           `json:"confidence"`
	Cached        bool          `json:"cached"`
	Bound         bool          `json:"bound,omitempty"`
	OffsetSec     float64       `json:"offset_sec"`
	EpisodeOffset int           `json:"episode_offset,omitempty"`
	ElapsedMs     int64         `json:"elapsed_ms,omitempty"`
	Merged        bool          `json:"merged,omitempty"`
	Sources       []MatchSource `json:"sources,omitempty"`
}

// MatchResponse 是 /api/v1/danmaku/match 的统一响应体。
type MatchResponse struct {
	// 仅供本次请求诊断，不写入对外响应或磁盘缓存。
	cacheTier string
	rawCount  int

	Matched     bool      `json:"matched"`
	EmptyKind   string    `json:"empty_kind,omitempty"` // "" | "no_match" | "no_data" | "failed"
	EmptyReason string    `json:"empty_reason,omitempty"`
	Meta        MatchMeta `json:"meta"`
	Items       []Comment `json:"items"`
}

// Provider 定义单个内置弹幕平台适配器接口。
type Provider interface {
	Name() string
	DisplayName() string
	Search(ctx context.Context, keyword string) ([]AnimeCandidate, error)
	ListEpisodes(ctx context.Context, cand AnimeCandidate) ([]EpisodeCandidate, error)
	FetchComments(ctx context.Context, ep EpisodeCandidate) ([]Comment, error)
}

// ProviderLabel 返回平台中文名。
func ProviderLabel(p string) string {
	switch p {
	case "tencent", "qq":
		return "腾讯视频"
	case "iqiyi", "qiyi":
		return "爱奇艺"
	case "bilibili", "bili":
		return "哔哩哔哩"
	case "mango", "imgo", "mgtv":
		return "芒果TV"
	case "animeko":
		return "Animeko"
	case "bahamut":
		return "巴哈姆特"
	case "youku":
		return "优酷"
	case "kan360", "360影视":
		return "360影视"
	case "aiyifan":
		return "爱壹帆"
	case "hanjutv":
		return "韩剧TV"
	case "renren":
		return "人人视频"
	default:
		return p
	}
}
