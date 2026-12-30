package database

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Snapshot contains directory metadata only. Never persist share access tokens.
func (d *DB) StoreShareDirectory(ctx context.Context, userID int64, url, pwd string, files []byte, complete bool) error {
	if userID <= 0 || url == "" || len(files) == 0 || len(files) > 4*1024*1024 { return nil }
	flag := 0
	if complete { flag = 1 }
	_, err := d.sql.ExecContext(ctx, `INSERT INTO share_directory_snapshots(user_id,share_url,share_pwd,files_json,complete,updated_at)
		VALUES(?,?,?,?,?,?) ON CONFLICT(user_id,share_url,share_pwd) DO UPDATE SET
		files_json=excluded.files_json,complete=excluded.complete,updated_at=excluded.updated_at`,
		userID,url,pwd,string(files),flag,time.Now().Unix())
	return err
}

func (d *DB) GetShareDirectory(ctx context.Context, userID int64, url, pwd string) ([]byte, bool, error) {
	var raw string
	var complete int
	err := d.sql.QueryRowContext(ctx,`SELECT files_json,complete FROM share_directory_snapshots WHERE user_id=? AND share_url=? AND share_pwd=?`,userID,url,pwd).Scan(&raw,&complete)
	if errors.Is(err,sql.ErrNoRows) { return nil,false,nil }
	return []byte(raw),complete==1,err
}
