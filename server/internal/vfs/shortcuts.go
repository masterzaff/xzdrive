package vfs

import (
	"context"
	"path"
	"time"

	"xzdrive/internal/store"
)

// Favorites and recent files, for the sidebar. Both are keyed by path and
// kept in step with xzdrive's own moves and deletes; changes made directly on
// the provider can leave stale entries, which fail with not-found on open.

// pathGone updates the search index and shortcuts after rel (and anything
// under it) left its place. Best-effort, like the index.
func (v *VFS) pathGone(ctx context.Context, m *Mount, rel string) {
	v.indexDelete(ctx, m, rel)
	_ = v.st.ForgetPaths(ctx, m.ID, rel)
}

func (v *VFS) pathMoved(ctx context.Context, m *Mount, from, to string) {
	v.indexMove(ctx, m, from, to)
	_ = v.st.MovePaths(ctx, m.ID, from, to)
}

type Favorite struct {
	Path    string    `json:"path"`
	Name    string    `json:"name"`
	IsDir   bool      `json:"isDir"`
	AddedAt time.Time `json:"addedAt"`
}

// AddFavorite stars a file or folder (not a mount root: drives are always
// in the sidebar).
func (v *VFS) AddFavorite(ctx context.Context, p string) (Favorite, error) {
	m, rel, err := v.resolve(p)
	if err != nil {
		return Favorite{}, err
	}
	if m == nil || rel == "" {
		return Favorite{}, ErrIsRoot
	}
	e, err := v.Stat(ctx, p)
	if err != nil {
		return Favorite{}, err
	}
	f := store.Favorite{MountID: m.ID, Path: rel, IsDir: e.IsDir, AddedAt: time.Now()}
	if err := v.st.AddFavorite(ctx, f); err != nil {
		return Favorite{}, err
	}
	return toFavorite(m, f), nil
}

func (v *VFS) RemoveFavorite(ctx context.Context, p string) error {
	m, rel, err := v.resolve(p)
	if err != nil {
		return err
	}
	if m == nil || rel == "" {
		return ErrIsRoot
	}
	return v.st.RemoveFavorite(ctx, m.ID, rel)
}

func (v *VFS) Favorites(ctx context.Context) ([]Favorite, error) {
	fs, err := v.st.ListFavorites(ctx)
	if err != nil {
		return nil, err
	}
	out := []Favorite{}
	for _, f := range fs {
		if m := v.mountByID(f.MountID); m != nil {
			out = append(out, toFavorite(m, f))
		}
	}
	return out, nil
}

func toFavorite(m *Mount, f store.Favorite) Favorite {
	return Favorite{Path: join(m.Name, f.Path), Name: path.Base(f.Path), IsDir: f.IsDir, AddedAt: f.AddedAt.UTC()}
}

const (
	RecentOpened   = "opened"
	RecentUploaded = "uploaded"
)

type RecentFile struct {
	Path   string    `json:"path"`
	Name   string    `json:"name"`
	Action string    `json:"action"`
	At     time.Time `json:"at"`
}

// NoteRecent records that the file at p was opened or uploaded. Best-effort.
func (v *VFS) NoteRecent(ctx context.Context, p, action string) {
	m, rel, err := v.resolve(p)
	if err != nil || m == nil || rel == "" {
		return
	}
	_ = v.st.TouchRecent(ctx, store.Recent{MountID: m.ID, Path: rel, Action: action, At: time.Now()})
}

// Recent returns recently opened or uploaded files, newest first.
func (v *VFS) Recent(ctx context.Context) ([]RecentFile, error) {
	rs, err := v.st.ListRecent(ctx)
	if err != nil {
		return nil, err
	}
	out := []RecentFile{}
	for _, r := range rs {
		if m := v.mountByID(r.MountID); m != nil {
			out = append(out, RecentFile{Path: join(m.Name, r.Path), Name: path.Base(r.Path), Action: r.Action, At: r.At.UTC()})
		}
	}
	return out, nil
}

func (v *VFS) ClearRecent(ctx context.Context) error { return v.st.ClearRecent(ctx) }
