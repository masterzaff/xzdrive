package store

import (
	"context"
	"database/sql"
	"path"
	"strings"
)

// NameRow is one indexed path.
type NameRow struct {
	MountID int64
	Path    string // relative to the mount root
	IsDir   bool
}

func fold(p string) string { return strings.ToLower(path.Base(p)) }

type execer interface {
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
}

func upsertName(ctx context.Context, x execer, mountID int64, p string, isDir bool) error {
	_, err := x.ExecContext(ctx,
		`INSERT INTO names (mount_id, path, name_fold, is_dir) VALUES (?, ?, ?, ?)
		 ON CONFLICT(mount_id, path) DO UPDATE SET is_dir = excluded.is_dir`,
		mountID, p, fold(p), isDir)
	return err
}

// AddName indexes p and its parent folders.
func (s *Store) AddName(ctx context.Context, mountID int64, p string, isDir bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := upsertName(ctx, tx, mountID, p, isDir); err != nil {
		return err
	}
	for d := path.Dir(p); d != "." && d != "/" && d != ""; d = path.Dir(d) {
		if err := upsertName(ctx, tx, mountID, d, true); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DeleteNames removes p and everything under it from the index.
func (s *Store) DeleteNames(ctx context.Context, mountID int64, p string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM names WHERE mount_id = ? AND `+underClause,
		append([]any{mountID}, underArgs(p)...)...)
	return err
}

// MoveNames re-keys p and everything under it to live under to.
func (s *Store) MoveNames(ctx context.Context, mountID int64, from, to string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT path, is_dir FROM names WHERE mount_id = ? AND `+underClause,
		append([]any{mountID}, underArgs(from)...)...)
	if err != nil {
		return err
	}
	var moved []NameRow
	for rows.Next() {
		var r NameRow
		if err := rows.Scan(&r.Path, &r.IsDir); err != nil {
			rows.Close()
			return err
		}
		moved = append(moved, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, p := range []string{from, to} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM names WHERE mount_id = ? AND `+underClause,
			append([]any{mountID}, underArgs(p)...)...); err != nil {
			return err
		}
	}
	for _, r := range moved {
		if err := upsertName(ctx, tx, mountID, to+r.Path[len(from):], r.IsDir); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ReplaceNames swaps a mount's whole index for rows.
func (s *Store) ReplaceNames(ctx context.Context, mountID int64, rows []NameRow) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM names WHERE mount_id = ?`, mountID); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO names (mount_id, path, name_fold, is_dir) VALUES (?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, r := range rows {
		if _, err := stmt.ExecContext(ctx, mountID, r.Path, fold(r.Path), r.IsDir); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SearchNames returns up to limit paths whose base name contains q
// (case-insensitive), names starting with q first, then shorter paths.
func (s *Store) SearchNames(ctx context.Context, q string, limit int) ([]NameRow, error) {
	q = strings.ToLower(q)
	rows, err := s.db.QueryContext(ctx,
		`SELECT mount_id, path, is_dir FROM names WHERE instr(name_fold, ?) > 0
		 ORDER BY instr(name_fold, ?) != 1, name_fold != ?, length(path), path LIMIT ?`,
		q, q, q, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NameRow
	for rows.Next() {
		var r NameRow
		if err := rows.Scan(&r.MountID, &r.Path, &r.IsDir); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SyncDirNames makes the index's direct children of dir match children
// (one fresh listing): missing ones are removed with everything under them,
// new ones added. It returns the folders that weren't indexed before.
func (s *Store) SyncDirNames(ctx context.Context, mountID int64, dir string, children []NameRow) ([]string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// Direct children: under dir, with no further '/'. substr and length
	// both count characters here, so they agree for any name.
	q, args := `SELECT path FROM names WHERE mount_id = ? AND instr(path, '/') = 0`, []any{mountID}
	if dir != "" {
		q = `SELECT path FROM names WHERE mount_id = ? AND path >= ? AND path < ? AND instr(substr(path, length(?) + 2), '/') = 0`
		args = append(args, dir+"/", dir+"0", dir)
	}
	rows, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			rows.Close()
			return nil, err
		}
		known[p] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var added []string
	for _, c := range children {
		if !known[c.Path] && c.IsDir {
			added = append(added, c.Path)
		}
		delete(known, c.Path)
		if err := upsertName(ctx, tx, mountID, c.Path, c.IsDir); err != nil {
			return nil, err
		}
	}
	for gone := range known {
		if _, err := tx.ExecContext(ctx, `DELETE FROM names WHERE mount_id = ? AND `+underClause,
			append([]any{mountID}, underArgs(gone)...)...); err != nil {
			return nil, err
		}
	}
	return added, tx.Commit()
}
