package pansou

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"mooncast/internal/database"
)

const (
	maxTelegramChannels      = 200
	defaultChannelCatalogRev = "1.1.10"
	channelCatalogRevSetting = "pansou_channel_catalog_rev"
)

var telegramChannelName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{4,31}$`)

// NormalizeTelegramChannels 把设置页/导入里的频道名单收成可查询的 Telegram 用户名。
// 接受 @name、t.me/name、https://t.me/s/name；空行忽略；重复按小写去重。
func NormalizeTelegramChannels(raw []string) ([]string, error) {
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, item := range raw {
		for _, piece := range splitChannelPieces(item) {
			piece = strings.TrimSpace(piece)
			if piece == "" {
				continue
			}
			name, err := normalizeTelegramChannel(piece)
			if err != nil {
				return nil, err
			}
			key := strings.ToLower(name)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, key)
			if len(out) > maxTelegramChannels {
				return nil, fmt.Errorf("频道最多 %d 个", maxTelegramChannels)
			}
		}
	}
	return out, nil
}

func splitChannelPieces(raw string) []string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, ",", "\n")
	raw = strings.ReplaceAll(raw, ";", "\n")
	raw = strings.ReplaceAll(raw, " ", "\n")
	return strings.Split(raw, "\n")
}

func normalizeTelegramChannel(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "https://")
	s = strings.TrimPrefix(s, "http://")
	s = strings.TrimPrefix(s, "www.")
	if strings.HasPrefix(strings.ToLower(s), "t.me/") {
		s = s[5:]
	} else if strings.HasPrefix(strings.ToLower(s), "telegram.me/") {
		s = s[len("telegram.me/"):]
	} else if strings.HasPrefix(strings.ToLower(s), "telegram.dog/") {
		s = s[len("telegram.dog/"):]
	}
	s = strings.TrimPrefix(s, "s/")
	s = strings.TrimPrefix(s, "@")
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return "", fmt.Errorf("频道名不能为空")
	}
	if !telegramChannelName.MatchString(s) {
		return "", fmt.Errorf("频道名无效：%s（填写 t.me/用户名 或用户名，5–32 位字母数字下划线）", raw)
	}
	return s, nil
}

// MergeKnownAndEnabled 合并标签目录与当前开启的频道。
// 开启名单必须是合法用户名；未出现在目录里的开启项会补进目录，关掉的仍留在目录里。
func MergeKnownAndEnabled(known, enabled []string) (all, on []string, err error) {
	all, err = NormalizeTelegramChannels(known)
	if err != nil {
		return nil, nil, err
	}
	on, err = NormalizeTelegramChannels(enabled)
	if err != nil {
		return nil, nil, err
	}
	have := make(map[string]struct{}, len(all)+len(on))
	for _, name := range all {
		have[name] = struct{}{}
	}
	for _, name := range on {
		if _, ok := have[name]; ok {
			continue
		}
		if len(all)+1 > maxTelegramChannels {
			return nil, nil, fmt.Errorf("频道最多 %d 个", maxTelegramChannels)
		}
		have[name] = struct{}{}
		all = append(all, name)
	}
	return all, on, nil
}

func parseChannelSlice(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

func unionTelegramChannels(lists ...[]string) []string {
	out := make([]string, 0, maxTelegramChannels)
	seen := make(map[string]struct{}, maxTelegramChannels)
	for _, list := range lists {
		for _, item := range list {
			name, err := normalizeTelegramChannel(item)
			if err != nil {
				continue
			}
			key := strings.ToLower(name)
			if _, ok := seen[key]; ok {
				continue
			}
			if len(out) >= maxTelegramChannels {
				return out
			}
			seen[key] = struct{}{}
			out = append(out, key)
		}
	}
	return out
}

// EnsureDefaultChannelCatalog 把内置默认频道写入设置：补进目录并默认启用。
// 只按版本号跑一次，之后用户关掉的频道不会被再次打开。
func EnsureDefaultChannelCatalog(ctx context.Context, db *database.DB) error {
	if db == nil {
		return nil
	}
	rev, err := db.GetSetting(ctx, channelCatalogRevSetting)
	if err != nil {
		return err
	}
	if strings.TrimSpace(rev) == defaultChannelCatalogRev {
		return nil
	}
	all, err := db.GetAllSettings(ctx)
	if err != nil {
		return err
	}
	known := parseChannelSlice(all["pansou_known_channels"])
	enabled := parseChannelSlice(all["pansou_channels"])
	if len(known) == 0 {
		known = append([]string{}, enabled...)
	}
	known = unionTelegramChannels(known, enabled, DefaultTelegramChannels)
	enabled = unionTelegramChannels(enabled, DefaultTelegramChannels)
	rawKnown, err := json.Marshal(known)
	if err != nil {
		return err
	}
	rawEnabled, err := json.Marshal(enabled)
	if err != nil {
		return err
	}
	return db.SetSettingsBatch(ctx, map[string]string{
		"pansou_known_channels":  string(rawKnown),
		"pansou_channels":        string(rawEnabled),
		channelCatalogRevSetting: defaultChannelCatalogRev,
	})
}

// PresentDefaultChannels reports whether settings should show the built-in catalog
// (never imported yet). After the one-shot seed, an empty list is left empty.
func PresentDefaultChannels(catalogRev string) bool {
	return strings.TrimSpace(catalogRev) != defaultChannelCatalogRev
}
