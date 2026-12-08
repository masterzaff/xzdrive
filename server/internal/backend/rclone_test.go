package backend

import (
	"github.com/rclone/rclone/fs"

	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/webdav"
)

func newLocal(t *testing.T) *Rclone {
	t.Helper()
	b, err := NewRclone(context.Background(), "test-local", "local", t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func newWebDAV(t *testing.T) *Rclone {
	t.Helper()
	h := &webdav.Handler{
		FileSystem: webdav.Dir(t.TempDir()),
		LockSystem: webdav.NewMemLS(),
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	b, err := NewRclone(context.Background(), "test-webdav", "webdav", "", map[string]string{
		"url":    srv.URL,
		"vendor": "other",
		"user":   "u",
		"pass":   "p", // obscured by NewRclone; x/net/webdav ignores auth
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestConformance(t *testing.T) {
	for name, mk := range map[string]func(*testing.T) *Rclone{"local": newLocal, "webdav": newWebDAV} {
		t.Run(name, func(t *testing.T) { conformance(t, mk(t)) })
	}
}

func put(t *testing.T, b Backend, p, content string) Entry {
	t.Helper()
	e, err := b.Put(context.Background(), p, strings.NewReader(content), int64(len(content)), time.Now())
	if err != nil {
		t.Fatalf("Put %s: %v", p, err)
	}
	return e
}

func read(t *testing.T, b Backend, p string, off, n int64) string {
	t.Helper()
	rc, err := b.Open(context.Background(), p, off, n)
	if err != nil {
		t.Fatalf("Open %s: %v", p, err)
	}
	defer rc.Close()
	got, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	return string(got)
}

func names(es []Entry) []string {
	var out []string
	for _, e := range es {
		n := e.Name
		if e.IsDir {
			n += "/"
		}
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func conformance(t *testing.T, b Backend) {
	ctx := context.Background()

	// Put creates parents; Stat and ranged Open.
	e := put(t, b, "a/b/hello.txt", "hello world")
	if e.Size != 11 || e.Name != "hello.txt" || e.Version == "" {
		t.Fatalf("Put entry = %+v", e)
	}
	if got := read(t, b, "a/b/hello.txt", 0, -1); got != "hello world" {
		t.Fatalf("full read = %q", got)
	}
	if got := read(t, b, "a/b/hello.txt", 6, 5); got != "world" {
		t.Fatalf("range read = %q", got)
	}
	if got := read(t, b, "a/b/hello.txt", 6, -1); got != "world" {
		t.Fatalf("tail read = %q", got)
	}
	if got := read(t, b, "/a/b/hello.txt", 0, 1); got != "h" {
		t.Fatalf("leading slash path = %q", got)
	}
	st, err := b.Stat(ctx, "a/b/hello.txt")
	if err != nil || st.Size != 11 || st.IsDir || st.Version != e.Version {
		t.Fatalf("Stat file = %+v, %v (put version %q)", st, err, e.Version)
	}
	if st, err := b.Stat(ctx, "a/b"); err != nil || !st.IsDir {
		t.Fatalf("Stat dir = %+v, %v", st, err)
	}
	if _, err := b.Stat(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Stat missing = %v", err)
	}
	if _, err := b.Open(ctx, "nope", 0, -1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Open missing = %v", err)
	}

	// List.
	put(t, b, "a/top.txt", "x")
	if err := b.Mkdir(ctx, "a/empty"); err != nil {
		t.Fatal(err)
	}
	if err := b.Mkdir(ctx, "a/empty"); err != nil {
		t.Fatal("Mkdir of existing dir should succeed:", err)
	}
	es, err := b.List(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names(es), ","); got != "b/,empty/,top.txt" {
		t.Fatalf("List = %s", got)
	}
	if _, err := b.List(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("List missing = %v", err)
	}

	// Replace: version check, content swap, no temp files left behind.
	if _, err := b.Replace(ctx, "a/b/hello.txt", strings.NewReader("zz"), 2, time.Now(), "stale"); !errors.Is(err, ErrChanged) {
		t.Fatalf("Replace with stale version = %v", err)
	}
	ne, err := b.Replace(ctx, "a/b/hello.txt", strings.NewReader("replaced!"), 9, time.Now().Add(time.Second), e.Version)
	if err != nil {
		t.Fatal("Replace:", err)
	}
	if got := read(t, b, "a/b/hello.txt", 0, -1); got != "replaced!" {
		t.Fatalf("after Replace = %q", got)
	}
	if ne.Version == e.Version {
		t.Fatal("version did not change after Replace")
	}
	es, _ = b.List(ctx, "a/b")
	if got := strings.Join(names(es), ","); got != "hello.txt" {
		t.Fatalf("after Replace, dir = %s (temp file leaked?)", got)
	}

	// Move file (overwriting) and directory.
	put(t, b, "a/other.txt", "other")
	if err := b.Move(ctx, "a/other.txt", "a/top.txt"); err != nil {
		t.Fatal("Move overwrite:", err)
	}
	if got := read(t, b, "a/top.txt", 0, -1); got != "other" {
		t.Fatalf("after overwrite move = %q", got)
	}
	if _, err := b.Stat(ctx, "a/other.txt"); !errors.Is(err, ErrNotFound) {
		t.Fatal("source still exists after Move")
	}
	if err := b.Move(ctx, "a/b", "c/moved"); err != nil {
		t.Fatal("Move dir:", err)
	}
	if got := read(t, b, "c/moved/hello.txt", 0, -1); got != "replaced!" {
		t.Fatalf("after dir move = %q", got)
	}
	if err := b.Move(ctx, "c", "c/inside"); err == nil {
		t.Fatal("moving a dir into itself should fail")
	}

	// Delete file and directory tree.
	if err := b.Delete(ctx, "a/top.txt"); err != nil {
		t.Fatal(err)
	}
	if err := b.Delete(ctx, "c"); err != nil {
		t.Fatal("Delete dir:", err)
	}
	if _, err := b.Stat(ctx, "c/moved/hello.txt"); !errors.Is(err, ErrNotFound) {
		t.Fatal("file survived dir delete")
	}
	if err := b.Delete(ctx, ""); err == nil {
		t.Fatal("deleting the root should be refused")
	}

	// Binary content and empty files round-trip.
	bin := bytes.Repeat([]byte{0, 1, 2, 255}, 50000)
	if _, err := b.Put(ctx, "bin", bytes.NewReader(bin), int64(len(bin)), time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := read(t, b, "bin", 0, -1); got != string(bin) {
		t.Fatal("binary mismatch")
	}
	put(t, b, "empty", "")
	if got := read(t, b, "empty", 0, -1); got != "" {
		t.Fatal("empty file not empty")
	}
}

func TestUnsupportedType(t *testing.T) {
	if _, err := NewRclone(context.Background(), "x", "s3", "", nil); err == nil {
		t.Fatal("unsupported type accepted")
	}
}

func TestWithDefaults(t *testing.T) {
	info, err := fs.Find("drive")
	if err != nil {
		t.Fatal(err)
	}
	m := withDefaults(info, map[string]string{"scope": "drive", "skip_gdocs": "true"})
	if m["chunk_size"] != "8Mi" || m["scope"] != "drive" || m["skip_gdocs"] != "true" {
		t.Fatalf("chunk_size=%q scope=%q skip_gdocs=%q", m["chunk_size"], m["scope"], m["skip_gdocs"])
	}
}

// failingReader hands out some bytes, then fails the way a decrypting reader
// does on a file it can't open.
type failingReader struct {
	left int
	err  error
}

func (f *failingReader) Read(p []byte) (int, error) {
	if f.left == 0 {
		return 0, f.err
	}
	n := min(len(p), f.left)
	for i := range p[:n] {
		p[i] = 'x'
	}
	f.left -= n
	return n, nil
}

// A failure reading the source must come back as itself, not as the
// provider's upload error, so callers can tell a bad file from a bad network.
func TestPutKeepsReadError(t *testing.T) {
	b := newWebDAV(t)
	ctx := context.Background()
	cause := errors.New("source can't be read")
	_, err := b.Put(ctx, "a.bin", &failingReader{left: 1000, err: cause}, 5000, time.Now())
	if !errors.Is(err, cause) {
		t.Fatalf("Put error = %v, want the read error", err)
	}
	if _, err := b.Put(ctx, "b.bin", strings.NewReader("ok"), 2, time.Now()); err != nil {
		t.Fatal(err)
	}
	_, err = b.Replace(ctx, "b.bin", &failingReader{left: 1, err: cause}, 10, time.Now(), mustVersion(t, b, "b.bin"))
	if !errors.Is(err, cause) {
		t.Fatalf("Replace error = %v, want the read error", err)
	}
}

func mustVersion(t *testing.T, b *Rclone, p string) string {
	t.Helper()
	e, err := b.Stat(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	return e.Version
}

// Google's client turns a read error into plain text ("googleapi: Copy
// failed: …"); the read error must still be what comes back.
func TestReadErrsOverFlattenedError(t *testing.T) {
	cause := errors.New("xzcrypt: file was encrypted with an unknown KEK")
	src := &readErrs{r: &failingReader{left: 3, err: cause}}
	_, err := io.ReadAll(src)
	flat := errors.New("googleapi: Copy failed: " + err.Error()) // no %w, like the real client
	if got := src.or(flat); !errors.Is(got, cause) {
		t.Fatalf("got %v", got)
	}
	clean := &readErrs{r: strings.NewReader("fine")}
	io.ReadAll(clean)
	if got := clean.or(flat); got != flat {
		t.Fatalf("no read error: got %v", got)
	}
}

// feedFs is a local Fs whose "change feed" is driven by the test and which
// counts folder-ID cache flushes.
type feedFs struct {
	fs.Fs
	feat    *fs.Features
	send    func(string, fs.EntryType)
	flushes int
}

func (f *feedFs) Features() *fs.Features { return f.feat }

func TestWatchFlushesMovedFolders(t *testing.T) {
	ctx := context.Background()
	b := newLocal(t)
	f := &feedFs{Fs: b.f}
	feat := *b.f.Features()
	feat.ChangeNotify = func(_ context.Context, fn func(string, fs.EntryType), _ <-chan time.Duration) { f.send = fn }
	feat.DirCacheFlush = func() { f.flushes++ }
	f.feat = &feat
	b.f = f
	for _, d := range []string{"keep", "new"} {
		if err := b.Mkdir(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	var flushesAtNotify []int
	if !b.Watch(ctx, time.Minute, func(p string, isDir bool) {
		got = append(got, p)
		flushesAtNotify = append(flushesAtNotify, f.flushes)
	}) {
		t.Fatal("Watch not started")
	}

	// A folder created where it's reported: nothing to flush.
	f.send("new", fs.EntryDirectory)
	// A file change never flushes.
	f.send("keep/a.txt", fs.EntryObject)
	if f.flushes != 0 {
		t.Fatalf("flushed %d times for changes that moved nothing", f.flushes)
	}
	// Renamed old → keep/moved: the old path is gone, so flush before notifying.
	f.send("old", fs.EntryDirectory)
	f.send("keep", fs.EntryDirectory)
	if f.flushes != 1 || flushesAtNotify[2] != 1 {
		t.Fatalf("flushes = %d, at notify %v; want one flush before the old path's notification", f.flushes, flushesAtNotify)
	}
	// Trashed: reported twice right away (as its old and new path), checked once.
	f.send("trashed", fs.EntryDirectory)
	f.send("trashed", fs.EntryDirectory)
	if f.flushes != 2 {
		t.Fatalf("flushes = %d, want 2", f.flushes)
	}
	if want := "new keep/a.txt old keep trashed trashed"; strings.Join(got, " ") != want {
		t.Fatalf("notified %q, want %q", strings.Join(got, " "), want)
	}
}

// A mount must keep refreshing its OAuth token after the context it was
// created with (usually a request's) is cancelled.
func TestTokenRefreshOutlivesCreateContext(t *testing.T) {
	var refreshes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		refreshes.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":"invalid_grant"}`)
	}))
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithCancel(context.Background())
	b, err := NewRclone(ctx, "test-drive", "drive", "", map[string]string{
		"client_id":      "id",
		"client_secret":  "secret",
		"token_url":      srv.URL,
		"root_folder_id": "root-id", // skips the root lookup on create
		"token":          `{"access_token":"a","token_type":"Bearer","refresh_token":"r","expiry":"2000-01-01T00:00:00Z"}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	cancel()

	_, err = b.List(context.Background(), "")
	if err == nil {
		t.Fatal("List succeeded against a token endpoint that refuses")
	}
	if errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "context canceled") {
		t.Fatalf("token refresh used the cancelled create context: %v", err)
	}
	if refreshes.Load() == 0 {
		t.Fatalf("token endpoint never called: %v", err)
	}
}
