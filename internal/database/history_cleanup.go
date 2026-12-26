package database

import "context"

// PruneWatchHistory removes expired records and records beyond the per-user
// count limit. Zero disables that criterion. It never touches cloud files.
func (d *DB) PruneWatchHistory(ctx context.Context, maxEntries int, cutoff int64) (int64, error) {
	if maxEntries <= 0 && cutoff <= 0 { return 0, nil }
	result, err := d.sql.ExecContext(ctx, `DELETE FROM watch_history WHERE
		(? > 0 AND updated_at < ?) OR
		(? > 0 AND id IN (
			SELECT id FROM (
				SELECT id, ROW_NUMBER() OVER (PARTITION BY user_id ORDER BY updated_at DESC, id DESC) AS rn
				FROM watch_history
			) WHERE rn > ?
		))`, cutoff, cutoff, maxEntries, maxEntries)
	if err != nil { return 0, err }
	return result.RowsAffected()
}
