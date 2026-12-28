package database

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// UserDanmakuPrefs 用户级弹幕偏好（按 user_id 隔离，四端登录自动同步）。
type UserDanmakuPrefs struct {
	UserID    int64   `json:"user_id,omitempty"`
	Enabled   bool    `json:"enabled"`
	FontScale float64 `json:"font_scale"` // 0.7 ~ 1.5，默认 1.0
	Speed     float64 `json:"speed"`      // 0.5 ~ 2.0，默认 1.0
	Opacity   float64 `json:"opacity"`    // 0.2 ~ 1.0，默认 0.8
	Area      float64 `json:"area"`       // 0.25 / 0.5 / 0.75 / 1.0，默认 0.5
	UpdatedAt int64   `json:"updated_at,omitempty"`
}

// DefaultDanmakuPrefs 返回默认用户弹幕偏好（默认关闭、半屏、80% 透明度、标准字号与速度）。
func DefaultDanmakuPrefs() UserDanmakuPrefs {
	return UserDanmakuPrefs{
		Enabled:   false,
		FontScale: 1.0,
		Speed:     1.0,
		Opacity:   0.8,
		Area:      0.5,
	}
}

// NormalizeDanmakuPrefs 钳制偏好范围，防止异常客户端参数破坏四端渲染。
func NormalizeDanmakuPrefs(p UserDanmakuPrefs) UserDanmakuPrefs {
	if p.FontScale <= 0 {
		p.FontScale = 1.0
	}
	if p.FontScale < 0.7 {
		p.FontScale = 0.7
	} else if p.FontScale > 1.5 {
		p.FontScale = 1.5
	}

	if p.Speed <= 0 {
		p.Speed = 1.0
	}
	if p.Speed < 0.5 {
		p.Speed = 0.5
	} else if p.Speed > 2.0 {
		p.Speed = 2.0
	}

	if p.Opacity <= 0 {
		p.Opacity = 0.8
	}
	if p.Opacity < 0.2 {
		p.Opacity = 0.2
	} else if p.Opacity > 1.0 {
		p.Opacity = 1.0
	}

	// 对齐到合法四档区域：0.25 / 0.5 / 0.75 / 1.0
	switch {
	case p.Area <= 0:
		p.Area = 0.5
	case p.Area <= 0.375:
		p.Area = 0.25
	case p.Area <= 0.625:
		p.Area = 0.5
	case p.Area <= 0.875:
		p.Area = 0.75
	default:
		p.Area = 1.0
	}
	return p
}

// DanmakuBinding 记录用户为某部剧手动改绑的弹幕源（切下集自动沿用同源）。
type DanmakuBinding struct {
	ID            int64   `json:"id"`
	UserID        int64   `json:"user_id"`
	MediaKey      string  `json:"media_key"`
	Provider      string  `json:"provider"`
	ExternalID    string  `json:"external_id"`
	Title         string  `json:"title"`
	Year          int     `json:"year"`
	OffsetSec     float64 `json:"offset_sec"`
	EpisodeOffset int     `json:"episode_offset"`
	UpdatedAt     int64   `json:"updated_at"`
}

func (d *DB) GetUserDanmakuPrefs(ctx context.Context, userID int64) (UserDanmakuPrefs, error) {
	def := DefaultDanmakuPrefs()
	if userID <= 0 {
		return def, nil
	}
	var (
		enabled int
		p       UserDanmakuPrefs
	)
	p.UserID = userID
	err := d.sql.QueryRowContext(ctx,
		`SELECT enabled, font_scale, speed, opacity, area, updated_at FROM user_danmaku_prefs WHERE user_id = ?`,
		userID,
	).Scan(&enabled, &p.FontScale, &p.Speed, &p.Opacity, &p.Area, &p.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		def.UserID = userID
		return def, nil
	}
	if err != nil {
		return def, err
	}
	p.Enabled = enabled != 0
	return NormalizeDanmakuPrefs(p), nil
}

func (d *DB) UpsertUserDanmakuPrefs(ctx context.Context, userID int64, p UserDanmakuPrefs) (UserDanmakuPrefs, error) {
	p = NormalizeDanmakuPrefs(p)
	p.UserID = userID
	p.UpdatedAt = time.Now().Unix()
	enabledInt := 0
	if p.Enabled {
		enabledInt = 1
	}
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO user_danmaku_prefs (user_id, enabled, font_scale, speed, opacity, area, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET
			enabled    = excluded.enabled,
			font_scale = excluded.font_scale,
			speed      = excluded.speed,
			opacity    = excluded.opacity,
			area       = excluded.area,
			updated_at = excluded.updated_at
	`, userID, enabledInt, p.FontScale, p.Speed, p.Opacity, p.Area, p.UpdatedAt)
	return p, err
}

func (d *DB) GetDanmakuBinding(ctx context.Context, userID int64, mediaKey string) (*DanmakuBinding, error) {
	mediaKey = strings.TrimSpace(mediaKey)
	if userID <= 0 || mediaKey == "" {
		return nil, nil
	}
	var b DanmakuBinding
	err := d.sql.QueryRowContext(ctx, `
		SELECT id, user_id, media_key, provider, external_id, title, year, offset_sec, episode_offset, updated_at
		FROM danmaku_bindings
		WHERE user_id = ? AND media_key = ?
	`, userID, mediaKey).Scan(
		&b.ID, &b.UserID, &b.MediaKey, &b.Provider, &b.ExternalID, &b.Title, &b.Year, &b.OffsetSec, &b.EpisodeOffset, &b.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

func (d *DB) UpsertDanmakuBinding(ctx context.Context, b *DanmakuBinding) error {
	if b == nil || b.UserID <= 0 || strings.TrimSpace(b.MediaKey) == "" {
		return errors.New("invalid danmaku binding")
	}
	b.MediaKey = strings.TrimSpace(b.MediaKey)
	b.Provider = strings.TrimSpace(b.Provider)
	b.ExternalID = strings.TrimSpace(b.ExternalID)
	b.Title = strings.TrimSpace(b.Title)
	b.UpdatedAt = time.Now().Unix()
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO danmaku_bindings (user_id, media_key, provider, external_id, title, year, offset_sec, episode_offset, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id, media_key) DO UPDATE SET
			provider       = excluded.provider,
			external_id    = excluded.external_id,
			title          = excluded.title,
			year           = excluded.year,
			offset_sec     = excluded.offset_sec,
			episode_offset = excluded.episode_offset,
			updated_at     = excluded.updated_at
	`, b.UserID, b.MediaKey, b.Provider, b.ExternalID, b.Title, b.Year, b.OffsetSec, b.EpisodeOffset, b.UpdatedAt)
	return err
}

func (d *DB) DeleteDanmakuBinding(ctx context.Context, userID int64, mediaKey string) error {
	mediaKey = strings.TrimSpace(mediaKey)
	if userID <= 0 || mediaKey == "" {
		return nil
	}
	_, err := d.sql.ExecContext(ctx, `DELETE FROM danmaku_bindings WHERE user_id = ? AND media_key = ?`, userID, mediaKey)
	return err
}
