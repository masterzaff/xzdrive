package vfs

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"xzdrive/internal/backend"
	"xzdrive/internal/store"
)

// Remote mounts (Drive, WebDAV) are wrapped in a backend.Cached: listings
// are served from memory and file contents from disk. Like the search index,
// the cache trusts xzdrive's own changes; changes made on the provider arrive
// through Drive's change feed, or when a WebDAV listing expires. Every
// listing fetched from a provider also refreshes that folder in the index.

const (
	remoteListTTL  = 5 * time.Minute // without a change feed
	watchedListTTL = time.Hour       // a safety net behind the change feed
	watchEvery     = time.Minute
)

// indexingKey marks contexts that update the index themselves, so listings
// fetched under them don't trigger a second, per-folder update.
type indexingKey struct{}

func indexing(ctx context.Context) context.Context {
	return context.WithValue(ctx, indexingKey{}, true)
}

// EnableCache turns on listing caching for remote mounts, and content
// caching when cc is non-nil. Call it before LoadMounts.
func (v *VFS) EnableCache(cc *backend.ContentCache) {
	v.cacheOn = true
	v.content = cc
}

// KeepListings saves remote mounts' cached listings under dir, so they
// survive a restart. Call it before LoadMounts, and Close at shutdown.
func (v *VFS) KeepListings(dir string) {
	v.listingDir = dir
}

func (v *VFS) listingFile(id int64) string {
	if v.listingDir == "" {
		return ""
	}
	return filepath.Join(v.listingDir, strconv.FormatInt(id, 10)+".json.gz")
}

// dropListings deletes a mount's saved listings (e.g. left by an earlier
// mount with the same ID).
func (v *VFS) dropListings(id int64) {
	if f := v.listingFile(id); f != "" {
		_ = os.Remove(f)
	}
}

// Close stops change feeds and saves cached listings.
func (v *VFS) Close() error {
	v.mu.RLock()
	defer v.mu.RUnlock()
	var errs []error
	for _, m := range v.mounts {
		if c, ok := m.B.(io.Closer); ok {
			errs = append(errs, c.Close())
		}
	}
	return errors.Join(errs...)
}

func (v *VFS) wrap(m *Mount, b backend.Backend) backend.Backend {
	if !v.cacheOn || b == nil || m.Type == "local" {
		return b
	}
	return backend.NewCached(b, backend.CacheOptions{
		Namespace:  m.Name,
		Content:    v.content,
		ListTTL:    remoteListTTL,
		WatchedTTL: watchedListTTL,
		WatchEvery: watchEvery,
		OnListed: func(ctx context.Context, dir string, es []backend.Entry) {
			if ctx.Value(indexingKey{}) == nil && !inTrash(dir) {
				_, _ = v.st.SyncDirNames(ctx, m.ID, dir, indexRows(m, dir, es))
			}
		},
		OnChanged: func(dirs []string) { v.providerChanged(m, dirs) },
		StateFile: v.listingFile(m.ID),
		StateKey:  m.Type + ":" + m.Root,
	})
}

// closeBackend stops a mount's change feed and drops its cached files and
// saved listings.
func (v *VFS) closeBackend(m *Mount) {
	if c, ok := m.B.(*backend.Cached); ok {
		c.Discard()
	} else if c, ok := m.B.(io.Closer); ok {
		_ = c.Close()
	}
	v.dropListings(m.ID)
	if v.content != nil {
		v.content.Drop(m.Name, "")
	}
}

func indexRows(m *Mount, dir string, es []backend.Entry) []store.NameRow {
	rows := make([]store.NameRow, 0, len(es))
	for _, e := range es {
		if dir == "" && e.Path == TrashDir {
			continue
		}
		rows = append(rows, store.NameRow{MountID: m.ID, Path: e.Path, IsDir: e.IsDir})
	}
	return rows
}

// providerChanged re-lists folders the provider reported as changed and
// brings the index in line, walking folders that newly appeared (e.g. moved
// in from elsewhere on the drive).
func (v *VFS) providerChanged(m *Mount, dirs []string) {
	ctx, cancel := context.WithTimeout(indexing(context.Background()), 10*time.Minute)
	defer cancel()
	for _, dir := range dirs {
		if inTrash(dir) {
			continue
		}
		es, err := m.B.List(ctx, dir)
		if errors.Is(err, backend.ErrNotFound) || errors.Is(err, backend.ErrNotDir) {
			if dir != "" {
				_ = v.st.DeleteNames(ctx, m.ID, dir)
			}
			continue
		}
		if err != nil {
			continue
		}
		added, err := v.st.SyncDirNames(ctx, m.ID, dir, indexRows(m, dir, es))
		if err != nil {
			continue
		}
		for _, d := range added {
			rows, _ := walk(ctx, m, d)
			for _, r := range rows {
				v.indexAdd(ctx, m, r.Path, r.IsDir)
			}
		}
	}
}

// Refresh makes the next listing of dir come from the provider.
func (v *VFS) Refresh(p string) error {
	m, rel, err := v.resolve(p)
	if err != nil || m == nil {
		return err
	}
	if c, ok := m.B.(*backend.Cached); ok {
		c.Invalidate(rel)
	}
	return nil
}
