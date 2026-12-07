package vfs

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strconv"
	"sync"
	"time"

	"xzdrive/internal/store"
)

// The search index holds every path on every mount. xzdrive keeps it up to
// date for its own changes; RunIndexer re-walks each mount periodically to
// pick up changes made directly on the provider. Index updates are
// best-effort: a failure never fails the file operation.

const (
	indexWorkers  = 4
	maxIndexPaths = 500_000
)

// IndexMetaPrefix starts the meta keys recording when each mount was indexed.
const IndexMetaPrefix = "index."

func indexMetaKey(mountID int64) string { return IndexMetaPrefix + strconv.FormatInt(mountID, 10) }

type indexState struct {
	mu      sync.Mutex
	running map[int64]bool
	kick    chan int64
}

func (v *VFS) idx() *indexState {
	v.indexOnce.Do(func() { v.index = &indexState{running: map[int64]bool{}, kick: make(chan int64, 16)} })
	return v.index
}

// walk lists everything under rel (rel itself excluded).
func walk(ctx context.Context, m *Mount, rel string) ([]store.NameRow, error) {
	var (
		mu    sync.Mutex
		rows  []store.NameRow
		errs  []error
		wg    sync.WaitGroup
		sem   = make(chan struct{}, indexWorkers)
		visit func(dir string)
	)
	visit = func(dir string) {
		defer wg.Done()
		sem <- struct{}{}
		es, err := m.B.List(ctx, dir)
		<-sem
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			errs = append(errs, fmt.Errorf("listing %q: %w", dir, err))
			return
		}
		for _, e := range es {
			if dir == "" && e.Path == TrashDir {
				continue
			}
			if len(rows) >= maxIndexPaths {
				return
			}
			rows = append(rows, store.NameRow{MountID: m.ID, Path: e.Path, IsDir: e.IsDir})
			if e.IsDir {
				wg.Add(1)
				go visit(e.Path)
			}
		}
	}
	wg.Add(1)
	go visit(rel)
	wg.Wait()
	return rows, errors.Join(errs...)
}

// IndexMount rebuilds one mount's search index.
func (v *VFS) IndexMount(ctx context.Context, m *Mount) error {
	ix := v.idx()
	ix.mu.Lock()
	if ix.running[m.ID] {
		ix.mu.Unlock()
		return nil
	}
	ix.running[m.ID] = true
	ix.mu.Unlock()
	defer func() {
		ix.mu.Lock()
		delete(ix.running, m.ID)
		ix.mu.Unlock()
	}()

	rows, err := walk(indexing(ctx), m, "")
	if err != nil {
		return err // keep the old index rather than a partial one
	}
	if err := v.st.ReplaceNames(ctx, m.ID, rows); err != nil {
		return err
	}
	return v.st.SetMeta(ctx, indexMetaKey(m.ID), []byte(strconv.FormatInt(time.Now().Unix(), 10)))
}

func (v *VFS) indexedAt(ctx context.Context, m *Mount) time.Time {
	raw, err := v.st.GetMeta(ctx, indexMetaKey(m.ID))
	if err != nil {
		return time.Time{}
	}
	sec, _ := strconv.ParseInt(string(raw), 10, 64)
	return time.Unix(sec, 0)
}

// RunIndexer re-indexes each available mount whose index is older than
// every, and new mounts right away, until ctx ends. onErr reports failures.
func (v *VFS) RunIndexer(ctx context.Context, every time.Duration, onErr func(mount string, err error)) {
	ix := v.idx()
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		for _, m := range v.Mounts() {
			if m.Err == nil && time.Since(v.indexedAt(ctx, m)) > every {
				if err := v.IndexMount(ctx, m); err != nil && ctx.Err() == nil {
					onErr(m.Name, err)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case id := <-ix.kick:
			if m := v.mountByID(id); m != nil && m.Err == nil {
				if err := v.IndexMount(ctx, m); err != nil && ctx.Err() == nil {
					onErr(m.Name, err)
				}
			}
		}
	}
}

// LoadRestored loads the mounts of a database just restored from a backup
// and indexes them for search.
func (v *VFS) LoadRestored(ctx context.Context) error {
	if err := v.LoadMounts(ctx); err != nil {
		return err
	}
	for _, m := range v.Mounts() {
		if m.Err == nil {
			v.kickIndex(m.ID)
		}
	}
	return nil
}

func (v *VFS) kickIndex(id int64) {
	select {
	case v.idx().kick <- id:
	default:
	}
}

// SearchHit is one search result.
type SearchHit struct {
	Path  string `json:"path"`
	Name  string `json:"name"`
	IsDir bool   `json:"isDir"`
}

type SearchResult struct {
	Results   []SearchHit `json:"results"`
	Truncated bool        `json:"truncated"`
	// Indexing is true while some mount hasn't finished its first index.
	Indexing bool `json:"indexing"`
}

// Search finds paths whose name contains q (case-insensitive).
func (v *VFS) Search(ctx context.Context, q string, limit int) (SearchResult, error) {
	rows, err := v.st.SearchNames(ctx, q, limit+1)
	if err != nil {
		return SearchResult{}, err
	}
	res := SearchResult{Results: []SearchHit{}}
	if len(rows) > limit {
		rows, res.Truncated = rows[:limit], true
	}
	for _, r := range rows {
		if m := v.mountByID(r.MountID); m != nil {
			res.Results = append(res.Results, SearchHit{Path: join(m.Name, r.Path), Name: path.Base(r.Path), IsDir: r.IsDir})
		}
	}
	ix := v.idx()
	for _, m := range v.Mounts() {
		ix.mu.Lock()
		running := ix.running[m.ID]
		ix.mu.Unlock()
		if m.Err == nil && (running || v.indexedAt(ctx, m).IsZero()) {
			res.Indexing = true
		}
	}
	return res, nil
}

// --- incremental updates ---

func (v *VFS) indexAdd(ctx context.Context, m *Mount, rel string, isDir bool) {
	_ = v.st.AddName(ctx, m.ID, rel, isDir)
}

func (v *VFS) indexDelete(ctx context.Context, m *Mount, rel string) {
	_ = v.st.DeleteNames(ctx, m.ID, rel)
}

func (v *VFS) indexMove(ctx context.Context, m *Mount, from, to string) {
	_ = v.st.MoveNames(ctx, m.ID, from, to)
}

// indexTree adds rel and, for a folder, everything under it.
func (v *VFS) indexTree(ctx context.Context, m *Mount, rel string, isDir bool) {
	v.indexAdd(ctx, m, rel, isDir)
	if !isDir {
		return
	}
	rows, _ := walk(ctx, m, rel)
	for _, r := range rows {
		v.indexAdd(ctx, m, r.Path, r.IsDir)
	}
}
