package backend

import (
	"context"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// counting records calls that reach the provider, and can act as a Watcher.
type counting struct {
	Backend
	lists, opens atomic.Int64
	watch        func(p string, isDir bool)
}

func (c *counting) List(ctx context.Context, dir string) ([]Entry, error) {
	c.lists.Add(1)
	return c.Backend.List(ctx, dir)
}

func (c *counting) Open(ctx context.Context, p string, off, n int64) (io.ReadCloser, error) {
	c.opens.Add(1)
	return c.Backend.Open(ctx, p, off, n)
}

type watching struct{ *counting }

func (w watching) Watch(_ context.Context, _ time.Duration, fn func(string, bool)) bool {
	w.watch = fn
	return true
}

func newContent(t *testing.T, max, chunk int64) *ContentCache {
	t.Helper()
	cc, err := NewContentCache(t.TempDir(), max)
	if err != nil {
		t.Fatal(err)
	}
	cc.chunkSize, cc.smallRead = chunk, 4
	return cc
}

func TestCachedConformance(t *testing.T) {
	for name, mk := range map[string]func(*testing.T) *Rclone{"local": newLocal, "webdav": newWebDAV} {
		t.Run(name, func(t *testing.T) {
			c := NewCached(mk(t), CacheOptions{Namespace: "m", Content: newContent(t, 1<<20, 4096), ListTTL: time.Hour})
			defer c.Close()
			conformance(t, c)
		})
	}
}

func TestCachedListing(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	inner, err := NewRclone(ctx, "t", "local", dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	b := &counting{Backend: inner}
	var listed []string
	c := NewCached(b, CacheOptions{ListTTL: time.Hour, OnListed: func(_ context.Context, d string, _ []Entry) {
		listed = append(listed, d)
	}})
	defer c.Close()

	put(t, c, "docs/a.txt", "a")
	list := func(d string) []string {
		t.Helper()
		es, err := c.List(ctx, d)
		if err != nil {
			t.Fatal(err)
		}
		return names(es)
	}
	if got := list(""); !slices.Equal(got, []string{"docs/"}) {
		t.Fatalf("root = %v", got)
	}
	list("docs")
	calls := b.lists.Load()

	// Own writes update cached listings without asking the provider.
	put(t, c, "docs/b.txt", "b")
	put(t, c, "docs/new/deep/c.txt", "c")
	if err := c.Mkdir(ctx, "empty"); err != nil {
		t.Fatal(err)
	}
	if err := c.Move(ctx, "docs/a.txt", "docs/z.txt"); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, "docs/b.txt"); err != nil {
		t.Fatal(err)
	}
	if got := list(""); !slices.Equal(got, []string{"docs/", "empty/"}) {
		t.Fatalf("root = %v", got)
	}
	if got := list("docs"); !slices.Equal(got, []string{"new/", "z.txt"}) {
		t.Fatalf("docs = %v", got)
	}
	if e, err := c.Stat(ctx, "docs/z.txt"); err != nil || e.Size != 1 {
		t.Fatalf("stat moved file: %+v, %v", e, err)
	}
	if n := b.lists.Load(); n != calls {
		t.Fatalf("provider listed %d more times", n-calls)
	}

	// Changes made elsewhere show up once the listing is refreshed.
	if err := os.WriteFile(filepath.Join(dir, "docs", "outside.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := list("docs"); slices.Contains(got, "outside.txt") {
		t.Fatal("cached listing changed by itself")
	}
	c.Invalidate("docs")
	if got := list("docs"); !slices.Contains(got, "outside.txt") {
		t.Fatalf("after refresh = %v", got)
	}
	// Stat falls through to the provider for names a listing doesn't have.
	if err := os.WriteFile(filepath.Join(dir, "docs", "later.txt"), []byte("y"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Stat(ctx, "docs/later.txt"); err != nil {
		t.Fatalf("stat of uncached name: %v", err)
	}
	if !slices.Contains(listed, "docs") {
		t.Fatalf("OnListed calls = %v", listed)
	}

	// An expired listing is fetched again.
	c.mu.Lock()
	c.ttl = 0
	c.mu.Unlock()
	before := b.lists.Load()
	list("docs")
	if b.lists.Load() != before+1 {
		t.Fatal("expired listing served from cache")
	}
}

func TestCachedContent(t *testing.T) {
	ctx := context.Background()
	inner, err := NewRclone(ctx, "t", "local", t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	b := &counting{Backend: inner}
	cc := newContent(t, 1<<20, 7)
	c := NewCached(b, CacheOptions{Namespace: "m", Content: cc, ListTTL: time.Hour})
	defer c.Close()

	var sb strings.Builder
	for i := range 100 {
		sb.WriteByte(byte('a' + i%26))
	}
	data := sb.String()
	put(t, c, "f.bin", data)
	c.List(ctx, "") // so Stat comes from the listing

	rng := rand.New(rand.NewPCG(1, 2))
	for range 200 {
		off := rng.Int64N(int64(len(data)))
		n := rng.Int64N(int64(len(data))-off+1) + 1
		want := data[off:min(int64(len(data)), off+n)]
		if got := read(t, c, "f.bin", off, n); got != want {
			t.Fatalf("read(%d,%d) = %q, want %q", off, n, got, want)
		}
	}
	if got := read(t, c, "f.bin", 0, -1); got != data {
		t.Fatalf("full read = %q", got)
	}
	opens := b.opens.Load()
	read(t, c, "f.bin", 3, 90)
	if b.opens.Load() != opens {
		t.Fatal("cached range read from the provider")
	}
	if cc.Size() != int64(len(data)) {
		t.Fatalf("cache size = %d", cc.Size())
	}

	// Small uncached reads (header sniffing) skip the cache.
	put(t, c, "g.bin", data)
	read(t, c, "g.bin", 0, 3)
	if cc.Size() != int64(len(data)) {
		t.Fatalf("small read was cached; size = %d", cc.Size())
	}

	// Overwriting drops the old bytes; moving keeps them.
	read(t, c, "g.bin", 0, -1)
	put(t, c, "g.bin", strings.ToUpper(data))
	if got := read(t, c, "g.bin", 10, 20); got != strings.ToUpper(data)[10:30] {
		t.Fatalf("after overwrite = %q", got)
	}
	if err := c.Move(ctx, "f.bin", "sub/f2.bin"); err != nil {
		t.Fatal(err)
	}
	opens = b.opens.Load()
	if got := read(t, c, "sub/f2.bin", 0, -1); got != data || b.opens.Load() != opens {
		t.Fatalf("moved file: %q, %d provider reads", got, b.opens.Load()-opens)
	}
	if err := c.Delete(ctx, "sub"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cc.pathDir("m", "sub")); !os.IsNotExist(err) {
		t.Fatalf("deleted folder still cached: %v", err)
	}

	// Eviction keeps the cache under its limit, oldest chunks first.
	cc.max = 50
	cc.evict()
	if s := cc.Size(); s > 45 || s != duTree(filepath.Join(cc.dir, "m")) {
		t.Fatalf("after evict: size %d, on disk %d", s, duTree(filepath.Join(cc.dir, "m")))
	}
	if got := read(t, c, "g.bin", 0, -1); got != strings.ToUpper(data) {
		t.Fatalf("read after evict = %q", got)
	}
}

func TestCachedWatch(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	inner, err := NewRclone(ctx, "t", "local", dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	b := watching{&counting{Backend: inner}}
	var mu sync.Mutex
	var changed [][]string
	done := make(chan struct{}, 1)
	c := NewCached(b, CacheOptions{ListTTL: time.Second, WatchedTTL: time.Hour, WatchEvery: time.Minute,
		OnChanged: func(dirs []string) {
			mu.Lock()
			changed = append(changed, dirs)
			mu.Unlock()
			done <- struct{}{}
		}})
	defer c.Close()
	c.changeDelay = 10 * time.Millisecond
	if c.ttl != time.Hour {
		t.Fatalf("ttl with a change feed = %v", c.ttl)
	}

	put(t, c, "a/x.txt", "x")
	c.List(ctx, "a")
	c.List(ctx, "a/sub")
	os.WriteFile(filepath.Join(dir, "a", "y.txt"), []byte("y"), 0o600)
	b.watch("a/y.txt", false)
	b.watch("a/z.txt", false)
	<-done
	es, _ := c.List(ctx, "a")
	if got := names(es); !slices.Equal(got, []string{"x.txt", "y.txt"}) {
		t.Fatalf("after change = %v", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(changed) != 1 || !slices.Equal(changed[0], []string{"a"}) {
		t.Fatalf("OnChanged = %v", changed)
	}
}

func TestUniqueName(t *testing.T) {
	taken := map[string]bool{"a.txt": true, "a (1).txt": true, ".env": true, "notes": true}
	for in, want := range map[string]string{"a.txt": "a (2).txt", ".env": ".env (1)", "notes": "notes (1)", "b.txt": "b.txt"} {
		if got := UniqueName(in, taken); got != want {
			t.Errorf("UniqueName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCachedStaleAndSaved(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	inner, err := NewRclone(ctx, "t", "local", dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	b := &counting{Backend: inner}
	state := filepath.Join(t.TempDir(), "listings", "1.json.gz")
	opt := CacheOptions{ListTTL: time.Hour, StateFile: state, StateKey: "local:x"}
	c := NewCached(b, opt)
	put(t, c, "docs/a.txt", "a")
	if _, err := c.List(ctx, "docs"); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(state); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("saved listings: %v, %v", fi, err)
	}

	// After a restart the saved listing is shown at once, marked stale, and
	// a new one is fetched in the background.
	if err := os.WriteFile(filepath.Join(dir, "docs", "outside.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	c = NewCached(b, opt)
	defer c.Close()
	es, stale, err := c.ListStale(ctx, "docs")
	if err != nil || !stale || !slices.Equal(names(es), []string{"a.txt"}) {
		t.Fatalf("after restart: %v, stale=%v, %v", names(es), stale, err)
	}
	// Plain List doesn't trust it.
	if es, err := c.List(ctx, "docs"); err != nil || !slices.Contains(names(es), "outside.txt") {
		t.Fatalf("List after restart: %v, %v", names(es), err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		es, stale, err = c.ListStale(ctx, "docs")
		if err != nil {
			t.Fatal(err)
		}
		if !stale {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("still stale")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !slices.Contains(names(es), "outside.txt") {
		t.Fatalf("refreshed = %v", names(es))
	}

	// An expired listing is served stale too, and refreshed behind it.
	if err := os.WriteFile(filepath.Join(dir, "docs", "later.txt"), []byte("y"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	c.ttl = 0
	c.mu.Unlock()
	es, stale, _ = c.ListStale(ctx, "docs")
	if !stale || slices.Contains(names(es), "later.txt") {
		t.Fatalf("expired: %v, stale=%v", names(es), stale)
	}
	// Keep asking, as the web app does: a refresh still finishing from the
	// previous step can delay this one's start.
	for deadline = time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		c.ListStale(ctx, "docs")
		c.mu.Lock()
		got := names(c.dirs["docs"].entries)
		c.mu.Unlock()
		if slices.Contains(got, "later.txt") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not refreshed after expiry: %v", got)
		}
	}

	// A file saved for something else is ignored; Discard deletes it.
	c2 := NewCached(b, CacheOptions{ListTTL: time.Hour, StateFile: state, StateKey: "other"})
	if _, stale, _ := c2.ListStale(ctx, "docs"); stale {
		t.Fatal("loaded listings saved under another key")
	}
	c2.Discard()
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatalf("after Discard: %v", err)
	}
}
