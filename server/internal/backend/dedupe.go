package backend

import (
	"context"
	"errors"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/operations"
)

// Some providers (Google Drive) allow several files or folders with the same
// name in one folder. Their shared path is ambiguous, so the user is asked to
// resolve them.

// DedupeMode says how to resolve entries that share a name.
type DedupeMode string

const (
	// DedupeRename keeps every file, renaming all but the newest to
	// "name (1).ext", "name (2).ext", …
	DedupeRename DedupeMode = "rename"
	// DedupeNewest keeps the newest file and deletes the others (on Drive
	// they go to Drive's own trash).
	DedupeNewest DedupeMode = "newest"
	// DedupeMerge moves the contents of same-named folders into one.
	DedupeMerge DedupeMode = "merge"
)

var ErrUnsupported = errors.New("backend: not supported by this provider")

// Deduper is implemented by backends that can hold duplicate names.
type Deduper interface {
	Dedupe(ctx context.Context, p string, mode DedupeMode) error
}

var _ Deduper = (*Rclone)(nil)

// UniqueName returns name, or "base (n).ext" with the smallest n ≥ 1 not in
// taken. The same rule is used by the web app for "keep both".
func UniqueName(name string, taken map[string]bool) string {
	if !taken[name] {
		return name
	}
	base, ext := name, ""
	if i := strings.LastIndexByte(name, '.'); i > 0 {
		base, ext = name[:i], name[i:]
	}
	for n := 1; ; n++ {
		if c := base + " (" + strconv.Itoa(n) + ")" + ext; !taken[c] {
			return c
		}
	}
}

func (r *Rclone) Dedupe(ctx context.Context, p string, mode DedupeMode) error {
	if !r.f.Features().DuplicateFiles {
		return ErrUnsupported
	}
	p = clean(p)
	dir := parentDir(p)
	entries, err := r.f.List(ctx, dir)
	if err != nil {
		return mapErr(err)
	}
	var objs []fs.Object
	var dirs []fs.Directory
	taken := map[string]bool{}
	for _, e := range entries {
		taken[path.Base(e.Remote())] = true
		if e.Remote() != p {
			continue
		}
		switch v := e.(type) {
		case fs.Object:
			objs = append(objs, v)
		case fs.Directory:
			dirs = append(dirs, v)
		}
	}
	switch mode {
	case DedupeMerge:
		if len(dirs) < 2 {
			return fmt.Errorf("%w: no duplicate folders named %q", ErrNotFound, path.Base(p))
		}
		merge := r.f.Features().MergeDirs
		if merge == nil {
			return ErrUnsupported
		}
		return merge(ctx, dirs)
	case DedupeRename, DedupeNewest:
		if len(objs) < 2 {
			return fmt.Errorf("%w: no duplicate files named %q", ErrNotFound, path.Base(p))
		}
	default:
		return fmt.Errorf("backend: unknown dedupe mode %q", mode)
	}
	sort.SliceStable(objs, func(i, j int) bool { return objs[i].ModTime(ctx).After(objs[j].ModTime(ctx)) })
	for _, o := range objs[1:] {
		if mode == DedupeNewest {
			err = operations.DeleteFile(ctx, o)
		} else {
			name := UniqueName(path.Base(p), taken)
			taken[name] = true
			_, err = operations.Move(ctx, r.f, nil, path.Join(dir, name), o)
		}
		if err != nil {
			return mapErr(err)
		}
	}
	return nil
}

// Dedupe passes through to the wrapped backend and forgets what it cached
// for the folder.
func (c *Cached) Dedupe(ctx context.Context, p string, mode DedupeMode) error {
	d, ok := c.b.(Deduper)
	if !ok {
		return ErrUnsupported
	}
	err := d.Dedupe(ctx, p, mode)
	p = clean(p)
	c.mu.Lock()
	c.dropTreeLocked(p)
	delete(c.dirs, parentDir(p))
	c.mu.Unlock()
	if c.opt.Content != nil {
		c.opt.Content.Drop(c.opt.Namespace, p)
	}
	return err
}
