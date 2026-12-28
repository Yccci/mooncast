package database

import "context"

// 只读取当前用户的唯一命中记录，避免加载整季分集及海报等无关字段。
func (d *DB) DanmakuMetadata(ctx context.Context, uid, id int64, title, file string) (*MediaItem, int, int) {
	if uid <= 0 || (id <= 0 && title == "") {
		return nil, 0, 0
	}
	query := `SELECT id, title, original_title, media_type, year, genres, tmdb_id, metadata_source, metadata_source_id, metadata_revision
		FROM media_items WHERE user_id=? AND `
	var arg any = title
	if id > 0 {
		query += "id=?"
		arg = id
	} else {
		query += "title=?"
	}
	rows, err := d.sql.QueryContext(ctx, query+" LIMIT 2", uid, arg)
	if err != nil {
		return nil, 0, 0
	}
	defer rows.Close()
	var m MediaItem
	if !rows.Next() || rows.Scan(&m.ID, &m.Title, &m.OriginalTitle, &m.MediaType, &m.Year, &m.Genres,
		&m.TMDBID, &m.MetadataSource, &m.MetadataSourceID, &m.MetadataRevision) != nil || rows.Next() || rows.Err() != nil {
		return nil, 0, 0
	}
	if file == "" {
		return &m, 0, 0
	}
	var sn, ep int
	err = d.sql.QueryRowContext(ctx, `SELECT MIN(season_num), MIN(episode_num) FROM media_episodes
		WHERE media_item_id=? AND file_name=? HAVING COUNT(*)=1`, m.ID, file).Scan(&sn, &ep)
	if err != nil {
		return &m, 0, 0
	}
	return &m, sn, ep
}
