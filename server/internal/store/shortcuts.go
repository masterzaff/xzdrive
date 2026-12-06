package store

import (
	"context"
	"database/sql"
	"time"
)

// Favorites and recent files are per-path rows that follow their file when
// it moves and go away when it's deleted (see ForgetPaths, MovePaths).

// MaxRecent is how many recent files are kept.
const MaxRecent = 100

var shortcutTables = []string{"favorites", "recent"}

// ForgetPaths drops favorites and recent entries at or under p.
func (s *Store) ForgetPaths(ctx context.Context, mountID int64, p string) error {
	for _, t := range shortcutTables {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM `+t+` WHERE mount_id = ? AND `+underClause,
			append([]any{mountID}, underArgs(p)...)...); err != nil {
			return err
		}
	}
	return nil
}

// MovePaths re-keys favorites and recent entries at or under from to live
// under to. Rows already at the destination are replaced.
func (s *Store) MovePaths(ctx context.Context, mountID int64, from, to string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, t := range shortcutTables {
		paths, err := queryPaths(ctx, tx, `SELECT path FROM `+t+` WHERE mount_id = ? AND `+underClause,
			append([]any{mountID}, underArgs(from)...)...)
		if err != nil {
			return err
		}
		for _, p := range paths {
			if _, err := tx.ExecContext(ctx, `UPDATE OR REPLACE `+t+` SET path = ? WHERE mount_id = ? AND path = ?`,
				to+p[len(from):], mountID, p); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func queryPaths(ctx context.Context, tx *sql.Tx, q string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// --- favorites ---

type Favorite struct {
	MountID int64
	Path    string // relative to the mount root
	IsDir   bool
	AddedAt time.Time
}

// AddFavorite stars a path; starring it again keeps the original time.
func (s *Store) AddFavorite(ctx context.Context, f Favorite) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO favorites (mount_id, path, is_dir, added_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT(mount_id, path) DO UPDATE SET is_dir = excluded.is_dir`,
		f.MountID, f.Path, f.IsDir, f.AddedAt.UnixMilli())
	return err
}

func (s *Store) RemoveFavorite(ctx context.Context, mountID int64, p string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM favorites WHERE mount_id = ? AND path = ?`, mountID, p)
	return err
}

// ListFavorites returns favorites in the order they were added.
func (s *Store) ListFavorites(ctx context.Context) ([]Favorite, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT mount_id, path, is_dir, added_at FROM favorites ORDER BY added_at, path`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Favorite
	for rows.Next() {
		var f Favorite
		var ms int64
		if err := rows.Scan(&f.MountID, &f.Path, &f.IsDir, &ms); err != nil {
			return nil, err
		}
		f.AddedAt = time.UnixMilli(ms)
		out = append(out, f)
	}
	return out, rows.Err()
}

// --- recent ---

type Recent struct {
	MountID int64
	Path    string // relative to the mount root
	Action  string // "opened" or "uploaded"
	At      time.Time
}

// TouchRecent records an open or upload, keeping the newest MaxRecent.
func (s *Store) TouchRecent(ctx context.Context, r Recent) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO recent (mount_id, path, action, at) VALUES (?, ?, ?, ?)
		 ON CONFLICT(mount_id, path) DO UPDATE SET action = excluded.action, at = excluded.at`,
		r.MountID, r.Path, r.Action, r.At.UnixMilli()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM recent WHERE rowid NOT IN (SELECT rowid FROM recent ORDER BY at DESC LIMIT ?)`, MaxRecent); err != nil {
		return err
	}
	return tx.Commit()
}

// ListRecent returns recent files, newest first.
func (s *Store) ListRecent(ctx context.Context) ([]Recent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT mount_id, path, action, at FROM recent ORDER BY at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Recent
	for rows.Next() {
		var r Recent
		var ms int64
		if err := rows.Scan(&r.MountID, &r.Path, &r.Action, &ms); err != nil {
			return nil, err
		}
		r.At = time.UnixMilli(ms)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) ClearRecent(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM recent`)
	return err
}
