package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// TrashItem is a deleted file or folder kept in its mount's trash folder.
type TrashItem struct {
	ID        string
	MountID   int64
	OrigPath  string // relative to the mount root
	IsDir     bool
	Size      int64
	Encrypted bool
	DeletedAt time.Time
}

func (s *Store) AddTrash(ctx context.Context, t TrashItem) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO trash (id, mount_id, orig_path, is_dir, size, encrypted, deleted_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.MountID, t.OrigPath, t.IsDir, t.Size, t.Encrypted, t.DeletedAt.UnixMilli())
	return err
}

const trashCols = `id, mount_id, orig_path, is_dir, size, encrypted, deleted_at`

func scanTrash(sc interface{ Scan(...any) error }) (TrashItem, error) {
	var t TrashItem
	var ms int64
	err := sc.Scan(&t.ID, &t.MountID, &t.OrigPath, &t.IsDir, &t.Size, &t.Encrypted, &ms)
	t.DeletedAt = time.UnixMilli(ms)
	return t, err
}

func (s *Store) GetTrash(ctx context.Context, id string) (TrashItem, error) {
	t, err := scanTrash(s.db.QueryRowContext(ctx, `SELECT `+trashCols+` FROM trash WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return TrashItem{}, ErrNotFound
	}
	return t, err
}

// ListTrash returns items deleted before cutoff (zero: all), newest first.
func (s *Store) ListTrash(ctx context.Context, before time.Time) ([]TrashItem, error) {
	q, args := `SELECT `+trashCols+` FROM trash`, []any{}
	if !before.IsZero() {
		q, args = q+` WHERE deleted_at < ?`, append(args, before.UnixMilli())
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY deleted_at DESC, rowid DESC`, args...) // same millisecond: newest insert first
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TrashItem
	for rows.Next() {
		t, err := scanTrash(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) DeleteTrash(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM trash WHERE id = ?`, id)
	return err
}
