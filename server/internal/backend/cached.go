package backend

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// Watcher is implemented by backends that can report changes made on the
// provider (e.g. Google Drive's change feed).
type Watcher interface {
	// Watch calls fn with each changed path, polling every interval, until
	// ctx ends. It reports false if this provider can't.
	Watch(ctx context.Context, every time.Duration, fn func(p string, isDir bool)) bool
}

// CacheOptions configures Cached.
type CacheOptions struct {
	// Namespace keys this backend's files in Content (e.g. the mount name).
	Namespace string
	// Content caches file bytes on disk; nil leaves reads uncached.
	Content *ContentCache
	// ListTTL is how long a listing is trusted. It applies when the backend
	// can't report changes; WatchedTTL applies when it can.
	ListTTL, WatchedTTL time.Duration
	// WatchEvery is how often to poll for provider changes (0: don't).
	WatchEvery time.Duration
	// OnListed is called with every listing fetched from the provider.
	OnListed func(ctx context.Context, dir string, entries []Entry)
	// OnChanged is called with the folders whose contents the provider
	// reported as changed, batched over a short delay.
	OnChanged func(dirs []string)
	// StateFile, if set, keeps listings across restarts: they are loaded
	// from it at start and saved to it on Close and every few minutes.
	// Loaded listings count as stale, since changes made while the server
	// was down weren't seen.
	StateFile string
	// StateKey identifies what the listings describe (e.g. provider and
	// root); a saved file with a different key is ignored.
	StateKey string
}

// Cached wraps a remote backend with an in-memory listing cache and an
// optional on-disk content cache. Its own writes update the cache in place,
// like the search index; changes made elsewhere show up when the provider
// reports them (Watcher) or when a listing expires.
type Cached struct {
	b           Backend
	opt         CacheOptions
	stop        context.CancelFunc
	sf          singleflight.Group
	changeDelay time.Duration

	mu sync.Mutex
	// epoch changes with every cache update, so a listing fetched across an
	// update (and possibly missing it) isn't stored.
	epoch   uint64
	ttl     time.Duration
	dirs    map[string]*cachedDir
	changed map[string]bool
	flush   *time.Timer
	// refreshing holds folders being re-listed in the background.
	refreshing map[string]bool
	// gen counts stored listings; with epoch it tells whether there are
	// changes to save.
	gen, savedGen, savedEpoch uint64
	saveMu                    sync.Mutex
	closed                    bool
}

type cachedDir struct {
	entries []Entry
	fetched time.Time
	// stale marks a listing loaded from disk: never trusted as fresh, but
	// good enough to show while a new one is fetched.
	stale bool
	// retryAt holds back background refreshes after one failed.
	retryAt time.Time
}

const (
	// maxStale is how old a listing may be and still be shown while a new
	// one is fetched.
	maxStale = 7 * 24 * time.Hour
	// refreshTimeout bounds a background refresh.
	refreshTimeout = 2 * time.Minute
	saveEvery      = 5 * time.Minute
)

const maxCachedDirs = 20_000

var (
	_ Backend   = (*Cached)(nil)
	_ io.Closer = (*Cached)(nil)
)

// NewCached wraps b. Call Close when the backend is no longer used.
func NewCached(b Backend, opt CacheOptions) *Cached {
	ctx, stop := context.WithCancel(context.Background())
	c := &Cached{
		b: b, opt: opt, stop: stop, changeDelay: 2 * time.Second,
		ttl: opt.ListTTL, dirs: map[string]*cachedDir{}, changed: map[string]bool{},
		refreshing: map[string]bool{},
	}
	if opt.StateFile != "" {
		c.load()
		go c.saveLoop(ctx)
	}
	if w, ok := b.(Watcher); ok && opt.WatchEvery > 0 && w.Watch(ctx, opt.WatchEvery, c.providerChanged) {
		c.mu.Lock()
		c.ttl = opt.WatchedTTL
		c.mu.Unlock()
	}
	return c
}

// Close stops watching for changes and saves the listings, if kept.
func (c *Cached) Close() error {
	c.stop()
	err := c.save()
	c.saveMu.Lock()
	c.closed = true
	c.saveMu.Unlock()
	return err
}

// Discard stops watching for changes and deletes saved listings, for a
// mount that is going away.
func (c *Cached) Discard() {
	c.stop()
	c.saveMu.Lock()
	defer c.saveMu.Unlock()
	c.closed = true
	if c.opt.StateFile != "" {
		_ = os.Remove(c.opt.StateFile)
	}
}

// Unwrap returns the wrapped backend.
func (c *Cached) Unwrap() Backend { return c.b }

// About passes through to the wrapped backend (the API caches it).
func (c *Cached) About(ctx context.Context) (Usage, error) {
	if a, ok := c.b.(Abouter); ok {
		return a.About(ctx)
	}
	return Usage{}, errors.ErrUnsupported
}

func parentDir(p string) string {
	if d := path.Dir(p); d != "." {
		return d
	}
	return ""
}

func under(p, root string) bool {
	return root == "" || p == root || strings.HasPrefix(p, root+"/")
}

// freshLocked returns dir's cached listing if it is still trusted.
func (c *Cached) freshLocked(dir string) *cachedDir {
	if d := c.dirs[dir]; d != nil && !d.stale && time.Since(d.fetched) < c.ttl {
		return d
	}
	return nil
}

// List returns dir's children, from the provider if the cached listing
// has expired.
func (c *Cached) List(ctx context.Context, dir string) ([]Entry, error) {
	dir = clean(dir)
	c.mu.Lock()
	if d := c.freshLocked(dir); d != nil {
		out := slices.Clone(d.entries)
		c.mu.Unlock()
		return out, nil
	}
	epoch := c.epoch
	c.mu.Unlock()
	return c.fetch(ctx, dir, epoch)
}

// ListStale is List for showing a folder to a person: an expired listing
// (up to a week old) is returned at once, with stale set, while a new one
// is fetched in the background. Folders the provider reported as changed
// aren't cached at all, so they are always fetched.
func (c *Cached) ListStale(ctx context.Context, dir string) ([]Entry, bool, error) {
	dir = clean(dir)
	c.mu.Lock()
	if d := c.freshLocked(dir); d != nil {
		out := slices.Clone(d.entries)
		c.mu.Unlock()
		return out, false, nil
	}
	if d := c.dirs[dir]; d != nil && time.Since(d.fetched) < maxStale {
		out := slices.Clone(d.entries)
		if !c.refreshing[dir] && time.Now().After(d.retryAt) {
			c.refreshing[dir] = true
			go c.refresh(dir, c.epoch)
		}
		c.mu.Unlock()
		return out, true, nil
	}
	epoch := c.epoch
	c.mu.Unlock()
	es, err := c.fetch(ctx, dir, epoch)
	return es, false, err
}

func (c *Cached) refresh(dir string, epoch uint64) {
	ctx, cancel := context.WithTimeout(context.Background(), refreshTimeout)
	defer cancel()
	_, err := c.fetch(ctx, dir, epoch)
	c.mu.Lock()
	delete(c.refreshing, dir)
	if d := c.dirs[dir]; err != nil && d != nil {
		d.retryAt = time.Now().Add(time.Minute)
	}
	c.mu.Unlock()
}

// fetch lists dir on the provider and caches the result, unless the cache
// changed (epoch) since the caller looked.
func (c *Cached) fetch(ctx context.Context, dir string, epoch uint64) ([]Entry, error) {
	v, err, _ := c.sf.Do(dir, func() (any, error) { return c.b.List(ctx, dir) })
	if err != nil {
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrNotDir) {
			c.mu.Lock()
			c.dropTreeLocked(dir)
			c.mu.Unlock()
		}
		return nil, err
	}
	es := v.([]Entry)
	c.mu.Lock()
	if c.epoch == epoch {
		c.storeLocked(dir, es)
	}
	c.mu.Unlock()
	if c.opt.OnListed != nil {
		c.opt.OnListed(ctx, dir, slices.Clone(es))
	}
	return slices.Clone(es), nil
}

func (c *Cached) storeLocked(dir string, es []Entry) {
	if _, ok := c.dirs[dir]; !ok && len(c.dirs) >= maxCachedDirs {
		// Make room by dropping the oldest tenth.
		type aged struct {
			dir string
			at  time.Time
		}
		all := make([]aged, 0, len(c.dirs))
		for d, cd := range c.dirs {
			all = append(all, aged{d, cd.fetched})
		}
		slices.SortFunc(all, func(a, b aged) int { return a.at.Compare(b.at) })
		for _, a := range all[:len(all)/10+1] {
			delete(c.dirs, a.dir)
		}
	}
	c.dirs[dir] = &cachedDir{entries: slices.Clone(es), fetched: time.Now()}
	c.gen++
}

// dropTreeLocked forgets the listings of dir and every folder under it.
func (c *Cached) dropTreeLocked(dir string) {
	c.epoch++
	for d := range c.dirs {
		if under(d, dir) {
			delete(c.dirs, d)
		}
	}
}

// removeLocked takes p out of its parent's listing and forgets anything
// cached under it. It returns p's entry if the parent listing had it.
func (c *Cached) removeLocked(p string) (Entry, bool) {
	c.dropTreeLocked(p)
	d := c.dirs[parentDir(p)]
	if d == nil {
		return Entry{}, false
	}
	for i, e := range d.entries {
		if e.Path == p {
			d.entries = slices.Delete(d.entries, i, i+1)
			return e, true
		}
	}
	return Entry{}, false
}

// upsertLocked puts e into its parent's cached listing (replacing a file,
// keeping an existing folder) and makes sure the folders leading to it
// appear in theirs, as a write that creates parents would.
func (c *Cached) upsertLocked(e Entry) {
	c.epoch++
	now := time.Now()
	for p := e.Path; p != ""; p = parentDir(p) {
		ent := e
		if p != e.Path {
			ent = Entry{Path: p, Name: path.Base(p), IsDir: true, Size: -1, ModTime: now}
		}
		d := c.dirs[parentDir(p)]
		if d == nil {
			continue
		}
		i := slices.IndexFunc(d.entries, func(x Entry) bool { return x.Path == p })
		switch {
		case i < 0:
			d.entries = append(d.entries, ent)
		case !ent.IsDir:
			d.entries[i] = ent
		default:
			return // the folder was already listed, and so are its parents
		}
	}
}

func (c *Cached) Stat(ctx context.Context, p string) (Entry, error) {
	p = clean(p)
	if p != "" {
		c.mu.Lock()
		if d := c.freshLocked(parentDir(p)); d != nil {
			if i := slices.IndexFunc(d.entries, func(x Entry) bool { return x.Path == p }); i >= 0 {
				e := d.entries[i]
				c.mu.Unlock()
				return e, nil
			}
		}
		c.mu.Unlock()
	}
	// Not in a listing: ask the provider rather than trust a cached absence.
	return c.b.Stat(ctx, p)
}

func (c *Cached) Open(ctx context.Context, p string, off, length int64) (io.ReadCloser, error) {
	cc := c.opt.Content
	if cc == nil || length == 0 {
		return c.b.Open(ctx, p, off, length)
	}
	e, err := c.Stat(ctx, p)
	if err != nil {
		return nil, err
	}
	if e.IsDir {
		return nil, ErrIsDir
	}
	if e.Version == "" || e.Size <= 0 || off < 0 || off >= e.Size {
		return c.b.Open(ctx, p, off, length)
	}
	end := e.Size
	if length > 0 && off+length < end {
		end = off + length
	}
	ns := c.opt.Namespace
	if end-off < cc.smallRead && !cc.covered(ns, e.Path, e.Version, off, end) {
		return c.b.Open(ctx, p, off, length)
	}
	return &chunkReader{ctx: ctx, c: cc, b: c.b, ns: ns, p: e.Path, ver: e.Version, size: e.Size, off: off, end: end}, nil
}

func (c *Cached) Put(ctx context.Context, p string, r io.Reader, size int64, modTime time.Time) (Entry, error) {
	e, err := c.b.Put(ctx, p, r, size, modTime)
	c.wrote(p, e, err)
	return e, err
}

func (c *Cached) Replace(ctx context.Context, p string, r io.Reader, size int64, modTime time.Time, ifVersion string) (Entry, error) {
	e, err := c.b.Replace(ctx, p, r, size, modTime, ifVersion)
	c.wrote(p, e, err)
	return e, err
}

// wrote records a file write. After a failure the state is unknown, so the
// parent's listing is dropped instead.
func (c *Cached) wrote(p string, e Entry, err error) {
	p = clean(p)
	c.mu.Lock()
	if err != nil {
		c.epoch++
		delete(c.dirs, parentDir(p))
	} else {
		c.upsertLocked(e)
	}
	c.mu.Unlock()
	if c.opt.Content != nil {
		c.opt.Content.Drop(c.opt.Namespace, p) // the old version's bytes
	}
}

func (c *Cached) Mkdir(ctx context.Context, dir string) error {
	err := c.b.Mkdir(ctx, dir)
	dir = clean(dir)
	c.mu.Lock()
	if err != nil {
		c.epoch++
		delete(c.dirs, parentDir(dir))
	} else if dir != "" {
		c.upsertLocked(Entry{Path: dir, Name: path.Base(dir), IsDir: true, Size: -1, ModTime: time.Now()})
	}
	c.mu.Unlock()
	return err
}

func (c *Cached) Delete(ctx context.Context, p string) error {
	err := c.b.Delete(ctx, p)
	p = clean(p)
	c.mu.Lock()
	c.removeLocked(p)
	if err != nil {
		delete(c.dirs, parentDir(p))
	}
	c.mu.Unlock()
	if c.opt.Content != nil {
		c.opt.Content.Drop(c.opt.Namespace, p)
	}
	return err
}

func (c *Cached) Move(ctx context.Context, from, to string) error {
	err := c.b.Move(ctx, from, to)
	from, to = clean(from), clean(to)
	c.mu.Lock()
	if err != nil {
		c.epoch++
		delete(c.dirs, parentDir(from))
		delete(c.dirs, parentDir(to))
		c.mu.Unlock()
		return err
	}
	e, known := c.removeLocked(from)
	c.removeLocked(to) // a file it replaced
	if known {
		e.Path, e.Name = to, path.Base(to)
		c.upsertLocked(e)
	} else {
		delete(c.dirs, parentDir(to))
		if pd := parentDir(to); pd != "" {
			c.upsertLocked(Entry{Path: pd, Name: path.Base(pd), IsDir: true, Size: -1, ModTime: time.Now()})
		}
	}
	c.mu.Unlock()
	if c.opt.Content != nil {
		c.opt.Content.Move(c.opt.Namespace, from, to)
	}
	return nil
}

// Invalidate forgets dir's listing so the next List asks the provider.
func (c *Cached) Invalidate(dir string) {
	c.mu.Lock()
	c.epoch++
	delete(c.dirs, clean(dir))
	c.mu.Unlock()
}

// providerChanged handles a change the provider reported at p.
func (c *Cached) providerChanged(p string, isDir bool) {
	p = clean(p)
	c.mu.Lock()
	c.epoch++
	delete(c.dirs, parentDir(p))
	if isDir {
		// Renamed, moved or deleted: whatever was cached under it is suspect.
		c.dropTreeLocked(p)
	}
	if c.opt.OnChanged != nil {
		c.changed[parentDir(p)] = true
		if c.flush == nil {
			c.flush = time.AfterFunc(c.changeDelay, c.flushChanges)
		}
	}
	c.mu.Unlock()
	if !isDir && c.opt.Content != nil {
		c.opt.Content.Drop(c.opt.Namespace, p)
	}
}

func (c *Cached) flushChanges() {
	c.mu.Lock()
	dirs := make([]string, 0, len(c.changed))
	for d := range c.changed {
		dirs = append(dirs, d)
	}
	c.changed, c.flush = map[string]bool{}, nil
	c.mu.Unlock()
	slices.Sort(dirs)
	c.opt.OnChanged(dirs)
}
