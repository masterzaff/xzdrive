package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type AppPassword struct {
	ID         string
	Name       string
	CreatedAt  time.Time
	LastUsedAt time.Time // zero if never used
}

func (s *Store) CreateAppPassword(ctx context.Context, id, name string, hash []byte) (AppPassword, error) {
	now := time.Now()
	_, err := s.db.ExecContext(ctx, `INSERT INTO app_passwords (id, name, hash, created_at) VALUES (?, ?, ?, ?)`,
		id, name, hash, now.Unix())
	return AppPassword{ID: id, Name: name, CreatedAt: time.Unix(now.Unix(), 0)}, err
}

func (s *Store) ListAppPasswords(ctx context.Context) ([]AppPassword, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, created_at, last_used_at FROM app_passwords ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AppPassword{}
	for rows.Next() {
		var a AppPassword
		var c, u int64
		if err := rows.Scan(&a.ID, &a.Name, &c, &u); err != nil {
			return nil, err
		}
		a.CreatedAt = time.Unix(c, 0)
		if u > 0 {
			a.LastUsedAt = time.Unix(u, 0)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) DeleteAppPassword(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM app_passwords WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// UseAppPassword reports whether hash belongs to an app password and, if so,
// records the use (at most once a minute, to spare writes).
func (s *Store) UseAppPassword(ctx context.Context, hash []byte) (bool, error) {
	var id string
	var last int64
	err := s.db.QueryRowContext(ctx, `SELECT id, last_used_at FROM app_passwords WHERE hash = ?`, hash).Scan(&id, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if now := time.Now().Unix(); now-last >= 60 {
		_, _ = s.db.ExecContext(ctx, `UPDATE app_passwords SET last_used_at = ? WHERE id = ?`, now, id)
	}
	return true, nil
}
