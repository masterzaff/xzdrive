package backend

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// ContentCache keeps file contents read from remote backends on local disk,
// in fixed-size chunks, evicting the least recently read chunks once the
// cache grows past its limit. It stores the raw bytes the provider holds, so
// encrypted files stay encrypted on disk.
//
// Layout: <dir>/m/<namespace>/<path segments>/@<version hash>/<chunk index>.
// Keeping the real path structure lets a folder's cache be dropped or moved
// in one step; the version in the key means a changed file never reads old
// bytes.
type ContentCache struct {
	dir string
	max int64
	// chunkSize is the unit fetched from and cached for the provider;
	// smallRead is the size below which an uncached read skips the cache (so
	// header sniffing doesn't pull whole chunks). Fields so tests can shrink them.
	chunkSize int64
	smallRead int64

	sf singleflight.Group

	mu       sync.Mutex
	size     int64
	evicting bool
}

const (
	defaultChunkSize = 4 << 20
	defaultSmallRead = 256 << 10
	chunkFetchTime   = 5 * time.Minute
)

// NewContentCache opens (or creates) a cache in dir holding up to max bytes.
func NewContentCache(dir string, max int64) (*ContentCache, error) {
	if max <= 0 {
		return nil, errors.New("backend: content cache size must be positive")
	}
	if err := os.MkdirAll(filepath.Join(dir, "m"), 0o700); err != nil {
		return nil, err
	}
	// Partial downloads from a previous run are useless.
	if err := os.RemoveAll(filepath.Join(dir, "tmp")); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(dir, "tmp"), 0o700); err != nil {
		return nil, err
	}
	c := &ContentCache{dir: dir, max: max, chunkSize: defaultChunkSize, smallRead: defaultSmallRead}
	c.size = duTree(filepath.Join(dir, "m"))
	if c.size > c.max {
		c.evict()
	}
	return c, nil
}

// Size returns the bytes currently cached.
func (c *ContentCache) Size() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.size
}

func escSeg(s string) string {
	e := "_" + url.PathEscape(s)
	if len(e) > 200 { // stay under file name limits
		sum := sha256.Sum256([]byte(s))
		return "#" + hex.EncodeToString(sum[:])
	}
	return e
}

// pathDir is where everything cached for p (a file's versions, or a
// folder's contents) lives.
func (c *ContentCache) pathDir(ns, p string) string {
	parts := []string{c.dir, "m", escSeg(ns)}
	for _, seg := range strings.Split(p, "/") {
		if seg != "" {
			parts = append(parts, escSeg(seg))
		}
	}
	return filepath.Join(parts...)
}

func (c *ContentCache) chunkFile(ns, p, version string, idx int64) string {
	sum := sha256.Sum256([]byte(version))
	return filepath.Join(c.pathDir(ns, p), "@"+hex.EncodeToString(sum[:16]), strconv.FormatInt(idx, 10))
}

// covered reports whether every chunk of [off, end) is already cached.
func (c *ContentCache) covered(ns, p, version string, off, end int64) bool {
	for idx := off / c.chunkSize; idx*c.chunkSize < end; idx++ {
		if _, err := os.Stat(c.chunkFile(ns, p, version, idx)); err != nil {
			return false
		}
	}
	return true
}

// chunk returns the local file holding chunk idx of a size-byte object,
// fetching it from b if needed.
func (c *ContentCache) chunk(ctx context.Context, b Backend, ns, p, version string, size, idx int64) (string, error) {
	name := c.chunkFile(ns, p, version, idx)
	if _, err := os.Stat(name); err == nil {
		now := time.Now()
		_ = os.Chtimes(name, now, now) // mtime is the LRU clock
		return name, nil
	}
	_, err, _ := c.sf.Do(name, func() (any, error) {
		if _, err := os.Stat(name); err == nil {
			return nil, nil
		}
		start := idx * c.chunkSize
		n := min(c.chunkSize, size-start)
		if n <= 0 {
			return nil, io.ErrUnexpectedEOF
		}
		// Other readers may be waiting on this fetch; don't let the first
		// one's cancellation fail them all.
		fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), chunkFetchTime)
		defer cancel()
		rc, err := b.Open(fctx, p, start, n)
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		tmp, err := os.CreateTemp(filepath.Join(c.dir, "tmp"), "chunk-")
		if err != nil {
			return nil, err
		}
		defer os.Remove(tmp.Name()) // no-op after the rename
		w, err := io.Copy(tmp, io.LimitReader(rc, n))
		if cerr := tmp.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return nil, err
		}
		if w != n {
			return nil, fmt.Errorf("backend: provider returned %d of %d bytes: %w", w, n, io.ErrUnexpectedEOF)
		}
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			return nil, err
		}
		if err := os.Rename(tmp.Name(), name); err != nil {
			return nil, err
		}
		c.added(n)
		return nil, nil
	})
	return name, err
}

func (c *ContentCache) added(n int64) {
	c.mu.Lock()
	c.size += n
	start := c.size > c.max && !c.evicting
	if start {
		c.evicting = true
	}
	c.mu.Unlock()
	if start {
		go c.evict()
	}
}

// evict deletes the least recently read chunks until the cache is at 90%
// of its limit.
func (c *ContentCache) evict() {
	type file struct {
		path  string
		size  int64
		mtime time.Time
	}
	var files []file
	var total int64
	root := filepath.Join(c.dir, "m")
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			files = append(files, file{p, info.Size(), info.ModTime()})
			total += info.Size()
		}
		return nil
	})
	sort.Slice(files, func(i, j int) bool { return files[i].mtime.Before(files[j].mtime) })
	target := c.max / 10 * 9
	for _, f := range files {
		if total <= target {
			break
		}
		if os.Remove(f.path) == nil {
			total -= f.size
			removeEmptyParents(filepath.Dir(f.path), root)
		}
	}
	c.mu.Lock()
	c.size = total
	c.evicting = false
	c.mu.Unlock()
}

func removeEmptyParents(dir, stop string) {
	for dir != stop && strings.HasPrefix(dir, stop) {
		if os.Remove(dir) != nil { // not empty (or gone)
			return
		}
		dir = filepath.Dir(dir)
	}
}

func duTree(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}

// Drop forgets everything cached at or under p ("" drops the namespace).
func (c *ContentCache) Drop(ns, p string) {
	d := c.pathDir(ns, p)
	n := duTree(d)
	if n == 0 {
		return
	}
	_ = os.RemoveAll(d)
	c.mu.Lock()
	c.size = max(0, c.size-n)
	c.mu.Unlock()
}

// Move carries the cache for from (a file or folder) over to to. Moves keep
// content and versions, so the cached chunks stay valid.
func (c *ContentCache) Move(ns, from, to string) {
	c.Drop(ns, to)
	src, dst := c.pathDir(ns, from), c.pathDir(ns, to)
	if _, err := os.Stat(src); err != nil {
		return
	}
	if os.MkdirAll(filepath.Dir(dst), 0o700) != nil || os.Rename(src, dst) != nil {
		c.Drop(ns, from)
	}
}

// chunkReader serves [off, end) of an object from cached chunks, fetching
// each on demand and the next one ahead of time.
type chunkReader struct {
	ctx           context.Context
	c             *ContentCache
	b             Backend
	ns, p, ver    string
	size          int64
	off, end      int64
	f             *os.File
	fIdx          int64
	readAheadDone int64 // highest chunk index read ahead so far
}

func (r *chunkReader) Read(buf []byte) (int, error) {
	if r.off >= r.end {
		return 0, io.EOF
	}
	cs := r.c.chunkSize
	idx := r.off / cs
	if r.f == nil || r.fIdx != idx {
		if r.f != nil {
			r.f.Close()
			r.f = nil
		}
		f, err := r.openChunk(idx)
		if err != nil {
			return 0, err
		}
		r.f, r.fIdx = f, idx
		if next := idx + 1; next*cs < r.end && next > r.readAheadDone {
			r.readAheadDone = next
			go r.c.chunk(context.WithoutCancel(r.ctx), r.b, r.ns, r.p, r.ver, r.size, next) //nolint:errcheck // best-effort
		}
	}
	want := min(int64(len(buf)), r.end-r.off, (idx+1)*cs-r.off)
	n, err := r.f.ReadAt(buf[:want], r.off-idx*cs)
	r.off += int64(n)
	if errors.Is(err, io.EOF) {
		if n == 0 {
			return 0, io.ErrUnexpectedEOF // chunk shorter than it should be
		}
		err = nil
	}
	return n, err
}

func (r *chunkReader) openChunk(idx int64) (*os.File, error) {
	for attempt := 0; ; attempt++ {
		name, err := r.c.chunk(r.ctx, r.b, r.ns, r.p, r.ver, r.size, idx)
		if err != nil {
			return nil, err
		}
		f, err := os.Open(name)
		if err == nil || attempt == 1 || !errors.Is(err, fs.ErrNotExist) {
			return f, err
		}
		// Evicted between fetch and open; fetch again.
	}
}

func (r *chunkReader) Close() error {
	if r.f != nil {
		return r.f.Close()
	}
	return nil
}

// Dir returns the cache's directory.
func (c *ContentCache) Dir() string { return c.dir }
