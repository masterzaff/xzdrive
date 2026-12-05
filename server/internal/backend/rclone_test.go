package backend

import (
	"github.com/rclone/rclone/fs"

	"bytes"
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"sort"
	"strings"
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
