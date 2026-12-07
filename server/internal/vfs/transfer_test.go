package vfs

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"xzdrive/internal/backend"
)

type testProgress struct {
	mu               sync.Mutex
	items, itemsDone int
	bytes, bytesDone int64
	done             map[string]bool
	skipped          []string
}

func newTestProgress() *testProgress { return &testProgress{done: map[string]bool{}} }

func (p *testProgress) SetTotal(items int, bytes int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.items, p.bytes, p.itemsDone, p.bytesDone = items, bytes, 0, 0
}
func (p *testProgress) Add(items int, bytes int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.itemsDone += items
	p.bytesDone += bytes
}
func (p *testProgress) SetCurrent(string, int64) {}
func (p *testProgress) Done(k string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.done[k]
}
func (p *testProgress) MarkDone(_ context.Context, k string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.done[k] = true
	return nil
}
func (p *testProgress) Skip(ctx context.Context, k, path, why string) error {
	p.mu.Lock()
	p.skipped = append(p.skipped, why+":"+path)
	p.mu.Unlock()
	return p.MarkDone(ctx, k)
}

func TestTransfer(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	if _, err := e.v.CreateMount(ctx, MountConfig{Name: "e", Type: "local", Root: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	a, b := rnd(t, 3000), rnd(t, 70_000)
	e.put(t, "/d/src/a.txt", a, ptr(false))
	if err := e.v.SetDirPolicy(ctx, "/d/src/sub", ptr(true)); err == nil {
		t.Fatal("policy on a missing folder should fail")
	}
	if err := e.v.Mkdir(ctx, "/d/src/sub"); err != nil {
		t.Fatal(err)
	}
	if err := e.v.SetDirPolicy(ctx, "/d/src/sub", ptr(true)); err != nil {
		t.Fatal(err)
	}
	e.put(t, "/d/src/sub/b.bin", b, nil)

	check := func(dir string) {
		t.Helper()
		if got := e.read(t, dir+"/a.txt", 0, -1); !bytes.Equal(got, a) {
			t.Fatalf("%s/a.txt differs", dir)
		}
		if got := e.read(t, dir+"/sub/b.bin", 0, -1); !bytes.Equal(got, b) {
			t.Fatalf("%s/sub/b.bin differs", dir)
		}
		st, err := e.v.Stat(ctx, dir+"/sub/b.bin")
		if err != nil || !st.Encrypted {
			t.Fatalf("%s/sub/b.bin should stay encrypted: %+v %v", dir, st, err)
		}
		enc, src, _, err := e.v.EffectivePolicy(ctx, dir+"/sub")
		if err != nil || !enc || src != SourceFolder {
			t.Fatalf("policy of %s/sub = %v %v %v", dir, enc, src, err)
		}
	}

	// Copy a folder to another drive.
	p := newTestProgress()
	if err := e.v.Transfer(ctx, []TransferItem{{From: "/d/src", To: "/e/dst"}}, false, p); err != nil {
		t.Fatal(err)
	}
	check("/e/dst")
	check("/d/src")
	if p.items != 2 || p.itemsDone != 2 || p.bytesDone != p.bytes {
		t.Fatalf("progress %+v", p)
	}

	// Same drive copy (server-side copier path).
	if err := e.v.Transfer(ctx, []TransferItem{{From: "/d/src", To: "/d/copy"}}, false, newTestProgress()); err != nil {
		t.Fatal(err)
	}
	check("/d/copy")

	// A taken target fails unless replace is set.
	err := e.v.Transfer(ctx, []TransferItem{{From: "/d/src/a.txt", To: "/e/dst/a.txt"}}, false, newTestProgress())
	if !errors.Is(err, backend.ErrExists) {
		t.Fatalf("want ErrExists, got %v", err)
	}
	e.put(t, "/d/src/a2.txt", []byte("new"), ptr(false))
	if err := e.v.Transfer(ctx, []TransferItem{{From: "/d/src/a2.txt", To: "/e/dst/a.txt", Replace: true}}, false, newTestProgress()); err != nil {
		t.Fatal(err)
	}
	if got := e.read(t, "/e/dst/a.txt", 0, -1); string(got) != "new" {
		t.Fatalf("replace: got %q", got)
	}
	if err := e.v.Delete(ctx, "/d/src/a2.txt"); err != nil {
		t.Fatal(err)
	}

	// A folder can't go inside itself.
	err = e.v.Transfer(ctx, []TransferItem{{From: "/d/src", To: "/d/src/sub/x"}}, false, newTestProgress())
	if !errors.Is(err, ErrBadPath) {
		t.Fatalf("want ErrBadPath, got %v", err)
	}

	// Move between drives: sources go once copied.
	if err := e.v.Transfer(ctx, []TransferItem{{From: "/d/copy", To: "/e/moved"}}, true, newTestProgress()); err != nil {
		t.Fatal(err)
	}
	check("/e/moved")
	if _, err := e.v.Stat(ctx, "/d/copy"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("source should be gone: %v", err)
	}
	if res, _ := e.v.Search(ctx, "copy", 10); len(res.Results) != 0 {
		t.Fatalf("index still has the moved source: %+v", res.Results)
	}

	// A resumed transfer skips files an earlier attempt finished.
	p = newTestProgress()
	p.done[claimKey(0)] = true
	p.done[fileKey(e.v.mounts["d"], "src/a.txt")] = true
	if err := e.v.Transfer(ctx, []TransferItem{{From: "/d/src", To: "/e/resumed"}}, false, p); err != nil {
		t.Fatal(err)
	}
	if _, err := e.v.Stat(ctx, "/e/resumed/a.txt"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a.txt was marked done and shouldn't be copied again: %v", err)
	}
	if got := e.read(t, "/e/resumed/sub/b.bin", 0, -1); !bytes.Equal(got, b) {
		t.Fatal("resumed copy differs")
	}
	if p.itemsDone != 2 {
		t.Fatalf("resumed progress %+v", p)
	}

	// A resumed move whose source is already gone is finished.
	p = newTestProgress()
	p.done[claimKey(0)] = true
	if err := e.v.Transfer(ctx, []TransferItem{{From: "/d/copy", To: "/e/moved"}}, true, p); err != nil {
		t.Fatalf("resumed finished move: %v", err)
	}

	// Encrypted files copy without the key.
	e.km.Lock()
	if err := e.v.Transfer(ctx, []TransferItem{{From: "/d/src/sub/b.bin", To: "/e/locked.bin"}}, false, newTestProgress()); err != nil {
		t.Fatalf("copy while locked: %v", err)
	}
}

func TestConvertMany(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	a, b, c := rnd(t, 100), rnd(t, 5000), rnd(t, 10)
	e.put(t, "/d/f/a", a, ptr(false))
	e.put(t, "/d/f/sub/b", b, ptr(true))
	e.put(t, "/d/c", c, ptr(false))
	p := newTestProgress()
	if err := e.v.ConvertMany(ctx, []string{"/d/f", "/d/c"}, true, true, p); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string][]byte{"/d/f/a": a, "/d/f/sub/b": b, "/d/c": c} {
		st, err := e.v.Stat(ctx, path)
		if err != nil || !st.Encrypted {
			t.Fatalf("%s not encrypted: %+v %v", path, st, err)
		}
		if got := e.read(t, path, 0, -1); !bytes.Equal(got, want) {
			t.Fatalf("%s differs", path)
		}
	}
	if enc, src, _, _ := e.v.EffectivePolicy(ctx, "/d/f/sub"); !enc || src != SourceFolder {
		t.Fatalf("policy not set: %v %v", enc, src)
	}
	if p.itemsDone != 3 {
		t.Fatalf("progress %+v", p)
	}
	if err := e.v.ConvertMany(ctx, []string{"/d/f"}, false, false, newTestProgress()); err != nil {
		t.Fatal(err)
	}
	if st, _ := e.v.Stat(ctx, "/d/f/sub/b"); st.Encrypted {
		t.Fatal("decrypt left b encrypted")
	}
	if enc, _, _, _ := e.v.EffectivePolicy(ctx, "/d/f"); !enc {
		t.Fatal("setPolicy=false shouldn't change the policy")
	}
	e.km.Lock()
	if err := e.v.ConvertMany(ctx, []string{"/d/c"}, false, false, newTestProgress()); !errors.Is(err, ErrLocked) {
		t.Fatalf("want ErrLocked, got %v", err)
	}
}

func TestSkipGoneAndDamaged(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	x, y := rnd(t, 5000), rnd(t, 200_000)
	e.put(t, "/d/g/x", x, ptr(true))
	e.put(t, "/d/g/y", y, ptr(true))
	// Damage y's stored bytes past the header.
	var stored string
	des, _ := os.ReadDir(filepath.Join(e.dir, "g"))
	for _, de := range des {
		if strings.HasPrefix(de.Name(), "y") {
			stored = filepath.Join(e.dir, "g", de.Name())
		}
	}
	raw, err := os.ReadFile(stored)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)/2] ^= 0xff
	if err := os.WriteFile(stored, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	p := newTestProgress()
	if err := e.v.ConvertMany(ctx, []string{"/d/g", "/d/missing"}, false, false, p); err != nil {
		t.Fatal(err)
	}
	slices.Sort(p.skipped)
	if want := []string{"damaged:/d/g/y", "gone:/d/missing"}; !slices.Equal(p.skipped, want) {
		t.Fatalf("skipped %v, want %v", p.skipped, want)
	}
	if st, _ := e.v.Stat(ctx, "/d/g/x"); st.Encrypted || !bytes.Equal(e.read(t, "/d/g/x", 0, -1), x) {
		t.Fatal("x wasn't decrypted")
	}
	if p.itemsDone != p.items || p.items != 2 {
		t.Fatalf("progress %+v", p)
	}

	if _, err := e.v.CreateMount(ctx, MountConfig{Name: "e", Type: "local", Root: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	p = newTestProgress()
	items := []TransferItem{{From: "/d/nope", To: "/e/nope"}, {From: "/d/g/x", To: "/e/x"}}
	if err := e.v.Transfer(ctx, items, false, p); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.skipped, []string{"gone:/d/nope"}) {
		t.Fatalf("skipped %v", p.skipped)
	}
	if !bytes.Equal(e.read(t, "/e/x", 0, -1), x) {
		t.Fatal("x wasn't copied")
	}
}
