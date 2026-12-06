package vfs

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"xzdrive/internal/backend"
	"xzdrive/internal/keys"
	"xzdrive/internal/store"
	"xzdrive/internal/xzcrypt"
)

var testArgon = xzcrypt.Argon2Params{Time: 1, MemKiB: 19 * 1024, Threads: 1}

type env struct {
	v    *VFS
	km   *keys.Manager
	st   *store.Store
	dir  string // local dir backing mount "d"
	raw  backend.Backend
	kdir string
}

func newEnv(t *testing.T, unlocked bool) *env {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	kdir := t.TempDir()
	km, err := keys.New(ctx, st, kdir, testArgon)
	if err != nil {
		t.Fatal(err)
	}
	if unlocked {
		if _, err := km.Setup(ctx, []byte("pw"), false); err != nil {
			t.Fatal(err)
		}
	}
	v := New(st, km)
	dir := t.TempDir()
	if _, err := v.CreateMount(ctx, MountConfig{Name: "d", Type: "local", Root: dir}); err != nil {
		t.Fatal(err)
	}
	raw, err := backend.NewRclone(ctx, "raw", "local", dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &env{v: v, km: km, st: st, dir: dir, raw: raw, kdir: kdir}
}

func ptr(b bool) *bool { return &b }

func rnd(t *testing.T, n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

func (e *env) put(t *testing.T, p string, data []byte, enc *bool) Entry {
	t.Helper()
	ent, err := e.v.Put(context.Background(), p, bytes.NewReader(data), int64(len(data)), PutOptions{Encrypt: enc})
	if err != nil {
		t.Fatalf("Put %s: %v", p, err)
	}
	return ent
}

func (e *env) read(t *testing.T, p string, off, n int64) []byte {
	t.Helper()
	rc, _, err := e.v.Open(context.Background(), p, off, n)
	if err != nil {
		t.Fatalf("Open %s: %v", p, err)
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return b
}

func (e *env) rawBytes(t *testing.T, rel string) []byte {
	t.Helper()
	rc, err := e.raw.Open(context.Background(), rel, 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	b, _ := io.ReadAll(rc)
	return b
}

func TestPlainAndEncryptedSameName(t *testing.T) {
	e := newEnv(t, true)
	data := rnd(t, 3*xzcrypt.ChunkSize+123)

	plain := e.put(t, "/d/pics/plain.png", data, ptr(false))
	enc := e.put(t, "/d/pics/image.png", data, ptr(true))
	if plain.Encrypted || !enc.Encrypted {
		t.Fatal("encrypted flags wrong")
	}
	if enc.Size != int64(len(data)) || plain.Size != int64(len(data)) {
		t.Fatal("plaintext sizes wrong")
	}

	// On the remote: same name, ciphertext content.
	if raw := e.rawBytes(t, "pics/image.png"); !xzcrypt.IsEncrypted(raw) || bytes.Contains(raw, data[:64]) {
		t.Fatal("remote file is not ciphertext")
	}
	if raw := e.rawBytes(t, "pics/plain.png"); !bytes.Equal(raw, data) {
		t.Fatal("plain file altered")
	}

	// Full and ranged reads decrypt transparently.
	if got := e.read(t, "/d/pics/image.png", 0, -1); !bytes.Equal(got, data) {
		t.Fatal("full read mismatch")
	}
	for _, r := range [][2]int64{{0, 1}, {xzcrypt.ChunkSize - 3, 10}, {2*xzcrypt.ChunkSize + 7, xzcrypt.ChunkSize}, {int64(len(data)) - 5, 100}} {
		want := data[r[0]:min(r[0]+r[1], int64(len(data)))]
		if got := e.read(t, "/d/pics/image.png", r[0], r[1]); !bytes.Equal(got, want) {
			t.Fatalf("range %v mismatch", r)
		}
	}

	// Listing detects encryption from content, with a cold cache too.
	check := func() {
		es, err := e.v.List(context.Background(), "/d/pics")
		if err != nil {
			t.Fatal(err)
		}
		if len(es) != 2 || es[0].Name != "image.png" || !es[0].Encrypted || es[1].Encrypted ||
			es[0].Size != int64(len(data)) {
			t.Fatalf("List = %+v", es)
		}
	}
	check()
	e.st.DeleteFiles(context.Background(), 1, "pics")
	check()
}

func TestEmptyAndSmallFiles(t *testing.T) {
	e := newEnv(t, true)
	for _, n := range []int{0, 1, 4, xzcrypt.HeaderSize + 20} {
		for _, enc := range []bool{false, true} {
			p := "/d/f" + strings.Repeat("x", n%7) + map[bool]string{true: "e", false: "p"}[enc]
			data := rnd(t, n)
			ent := e.put(t, p, data, ptr(enc))
			st, err := e.v.Stat(context.Background(), p)
			if err != nil || st.Encrypted != enc || st.Size != int64(n) || st.SHA256 != ent.SHA256 {
				t.Fatalf("n=%d enc=%v: %+v %v", n, enc, st, err)
			}
			if got := e.read(t, p, 0, -1); !bytes.Equal(got, data) {
				t.Fatalf("n=%d enc=%v: mismatch", n, enc)
			}
		}
	}
}

func TestPolicyResolution(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	isEnc := func(p string) bool {
		t.Helper()
		return e.put(t, p, []byte("x"), nil).Encrypted
	}
	if isEnc("/d/a.txt") {
		t.Fatal("default should be plain")
	}
	e.v.Mkdir(ctx, "/d/secret/sub/deeper")
	if err := e.v.SetDirPolicy(ctx, "/d/secret", ptr(true)); err != nil {
		t.Fatal(err)
	}
	if err := e.v.SetDirPolicy(ctx, "/d/secret/sub", ptr(false)); err != nil {
		t.Fatal(err)
	}
	if !isEnc("/d/secret/x") || isEnc("/d/secret/sub/x") || isEnc("/d/secret/sub/deeper/x") {
		t.Fatal("nearest folder should win")
	}
	if enc, src, from, _ := e.v.EffectivePolicy(ctx, "/d/secret/sub/deeper"); enc || src != SourceFolder || from != "/d/secret/sub" {
		t.Fatal(enc, src, from)
	}

	// Mount default applies where no folder decides.
	e.v.SetMountEncryptDefault(ctx, "d", true)
	if !isEnc("/d/b.txt") || isEnc("/d/secret/sub/y") {
		t.Fatal("mount default wrong")
	}
	// Explicit per-upload choice beats everything.
	if e.put(t, "/d/secret/z", []byte("x"), ptr(false)).Encrypted {
		t.Fatal("explicit choice ignored")
	}
	// Policy is reported on directory entries.
	es, _ := e.v.List(ctx, "/d")
	for _, en := range es {
		if en.Name == "secret" && (en.EncryptPolicy == nil || !*en.EncryptPolicy) {
			t.Fatal("dir policy missing from listing")
		}
	}
	// Policy on a file is refused.
	if err := e.v.SetDirPolicy(ctx, "/d/a.txt", ptr(true)); !errors.Is(err, backend.ErrNotDir) {
		t.Fatal(err)
	}
	// Clearing falls back to the parent.
	e.v.SetDirPolicy(ctx, "/d/secret/sub", nil)
	if !isEnc("/d/secret/sub/w") {
		t.Fatal("cleared policy should inherit")
	}
}

func TestConvertRoundTrip(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	data := rnd(t, 2*xzcrypt.ChunkSize+9)
	orig := e.put(t, "/d/doc.pdf", data, ptr(false))

	enc, err := e.v.Convert(ctx, "/d/doc.pdf", true)
	if err != nil {
		t.Fatal(err)
	}
	if !enc.Encrypted || enc.SHA256 != orig.SHA256 || enc.Size != orig.Size {
		t.Fatalf("after encrypt: %+v", enc)
	}
	if !xzcrypt.IsEncrypted(e.rawBytes(t, "doc.pdf")) {
		t.Fatal("remote not encrypted")
	}
	if got := e.read(t, "/d/doc.pdf", 0, -1); !bytes.Equal(got, data) {
		t.Fatal("content changed by encrypt")
	}
	// No temp files left behind.
	es, _ := e.raw.List(ctx, "")
	if len(es) != 1 {
		t.Fatalf("leftover files: %+v", es)
	}

	dec, err := e.v.Convert(ctx, "/d/doc.pdf", false)
	if err != nil {
		t.Fatal(err)
	}
	if dec.Encrypted || !bytes.Equal(e.rawBytes(t, "doc.pdf"), data) {
		t.Fatal("decrypt did not restore the original bytes")
	}
	// Converting to the current state is a no-op.
	if _, err := e.v.Convert(ctx, "/d/doc.pdf", false); err != nil {
		t.Fatal(err)
	}
}

func TestDecryptRefusesTamperedFile(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	data := rnd(t, 2*xzcrypt.ChunkSize)
	e.put(t, "/d/x", data, ptr(true))
	raw := e.rawBytes(t, "x")
	raw[len(raw)-3] ^= 1 // corrupt the final chunk
	if _, err := e.raw.Put(ctx, "x", bytes.NewReader(raw), int64(len(raw)), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.v.Convert(ctx, "/d/x", false); !errors.Is(err, xzcrypt.ErrCorrupt) {
		t.Fatalf("Convert of tampered file = %v", err)
	}
	// The (tampered) ciphertext is left as it was, not replaced by partial plaintext.
	if !bytes.Equal(e.rawBytes(t, "x"), raw) {
		t.Fatal("tampered file was overwritten")
	}
}

func TestLockedBehaviour(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	data := []byte("top secret")
	e.put(t, "/d/s", data, ptr(true))
	e.put(t, "/d/p", []byte("public"), ptr(false))
	e.km.Lock()

	// Listing and plain reads still work; sizes are known without the key.
	es, err := e.v.List(ctx, "/d")
	if err != nil || len(es) != 2 || es[1].Size != int64(len(data)) || !es[1].Encrypted {
		t.Fatalf("%+v %v", es, err)
	}
	if got := e.read(t, "/d/p", 0, -1); string(got) != "public" {
		t.Fatal(got)
	}
	if _, _, err := e.v.Open(ctx, "/d/s", 0, -1); !errors.Is(err, ErrLocked) {
		t.Fatal(err)
	}
	if _, err := e.v.Put(ctx, "/d/n", strings.NewReader("x"), 1, PutOptions{Encrypt: ptr(true)}); !errors.Is(err, ErrLocked) {
		t.Fatal(err)
	}
	if _, err := e.v.Convert(ctx, "/d/p", true); !errors.Is(err, ErrLocked) {
		t.Fatal(err)
	}
}

func TestExternalChangeInvalidatesCache(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	e.put(t, "/d/f", rnd(t, 500), ptr(true))
	// Someone overwrites it directly on the provider with plain content.
	newData := []byte("edited on the provider")
	if _, err := e.raw.Put(ctx, "f", bytes.NewReader(newData), int64(len(newData)), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	st, err := e.v.Stat(ctx, "/d/f")
	if err != nil || st.Encrypted || st.Size != int64(len(newData)) {
		t.Fatalf("stale cache: %+v %v", st, err)
	}
}

func TestSizeMismatchRejected(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	for _, enc := range []bool{false, true} {
		if _, err := e.v.Put(ctx, "/d/short", strings.NewReader("abc"), 10, PutOptions{Encrypt: ptr(enc)}); err == nil {
			t.Fatalf("enc=%v: short body accepted", enc)
		}
		if _, err := e.v.Put(ctx, "/d/long", strings.NewReader("abcdef"), 3, PutOptions{Encrypt: ptr(enc)}); err == nil {
			t.Fatalf("enc=%v: long body accepted", enc)
		}
	}
}

func TestMoveDeleteAndPaths(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	e.v.Mkdir(ctx, "/d/a/b")
	e.v.SetDirPolicy(ctx, "/d/a/b", ptr(true))
	e.put(t, "/d/a/b/f", []byte("hello"), nil)

	if err := e.v.Move(ctx, "/d/a", "/d/z"); err != nil {
		t.Fatal(err)
	}
	st, err := e.v.Stat(ctx, "/d/z/b/f")
	if err != nil || !st.Encrypted {
		t.Fatalf("moved file: %+v %v", st, err)
	}
	if enc, src, _, _ := e.v.EffectivePolicy(ctx, "/d/z/b"); !enc || src != SourceFolder {
		t.Fatal("policy did not follow the folder")
	}
	if err := e.v.Delete(ctx, "/d/z"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.v.Stat(ctx, "/d/z/b/f"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}

	// Root and mount listing; bad paths.
	ms, _ := e.v.List(ctx, "/")
	if len(ms) != 1 || ms[0].Path != "/d" || !ms[0].IsDir {
		t.Fatalf("%+v", ms)
	}
	for _, bad := range []string{"/d/../etc", "/d/a/../../x"} {
		if _, err := e.v.Stat(ctx, bad); !errors.Is(err, ErrBadPath) {
			t.Fatalf("%s: %v", bad, err)
		}
	}
	if _, err := e.v.Stat(ctx, "/nope/x"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if err := e.v.Delete(ctx, "/d"); !errors.Is(err, ErrIsRoot) {
		t.Fatal(err)
	}
	if _, err := e.v.Put(ctx, "/d/.xzd-tmp-abc", strings.NewReader("x"), 1, PutOptions{}); !errors.Is(err, ErrBadPath) {
		t.Fatal(err)
	}
}

func TestMountPersistenceAndValidation(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	if _, err := e.v.CreateMount(ctx, MountConfig{Name: "d", Type: "local", Root: t.TempDir()}); !errors.Is(err, ErrMountExists) {
		t.Fatal(err)
	}
	if _, err := e.v.CreateMount(ctx, MountConfig{Name: "bad/name", Type: "local", Root: t.TempDir()}); !errors.Is(err, ErrBadMountName) {
		t.Fatal(err)
	}
	e.put(t, "/d/f", []byte("persist"), ptr(true))

	// A fresh VFS over the same store and keys reloads the mount.
	km2, err := keys.New(ctx, e.st, e.kdir, testArgon)
	if err != nil {
		t.Fatal(err)
	}
	km2.Unlock(ctx, []byte("pw"))
	v2 := New(e.st, km2)
	if err := v2.LoadMounts(ctx); err != nil {
		t.Fatal(err)
	}
	if ms := v2.Mounts(); len(ms) != 1 || ms[0].Err != nil || ms[0].Root != e.dir {
		t.Fatalf("%+v", ms)
	}
	rc, _, err := v2.Open(ctx, "/d/f", 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(rc)
	rc.Close()
	if string(got) != "persist" {
		t.Fatal(string(got))
	}
	if err := v2.DeleteMount(ctx, "d"); err != nil {
		t.Fatal(err)
	}
	if len(v2.Mounts()) != 0 {
		t.Fatal("mount not removed")
	}
}

func TestSearchIndex(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	e.put(t, "/d/Photos/Beach.JPG", []byte("x"), nil)
	// Written behind xzdrive's back: found only after a re-index.
	if _, err := e.raw.Put(ctx, "Photos/beach-2.jpg", bytes.NewReader([]byte("y")), 1, time.Now()); err != nil {
		t.Fatal(err)
	}
	names := func(q string) []string {
		t.Helper()
		r, err := e.v.Search(ctx, q, 10)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, h := range r.Results {
			out = append(out, h.Path)
		}
		return out
	}
	if got := names("beach"); len(got) != 1 || got[0] != "/d/Photos/Beach.JPG" {
		t.Fatalf("before re-index: %v", got)
	}
	if got := names("photos"); len(got) != 1 || got[0] != "/d/Photos" {
		t.Fatalf("parent folder not indexed: %v", got)
	}
	if err := e.v.IndexMount(ctx, e.v.Mounts()[0]); err != nil {
		t.Fatal(err)
	}
	if got := names("BEACH"); len(got) != 2 {
		t.Fatalf("after re-index: %v", got)
	}
	if err := e.v.Move(ctx, "/d/Photos", "/d/Trips"); err != nil {
		t.Fatal(err)
	}
	if got := names("beach"); len(got) != 2 || !strings.HasPrefix(got[0], "/d/Trips/") {
		t.Fatalf("after move: %v", got)
	}
	ti, err := e.v.Trash(ctx, "/d/Trips")
	if err != nil {
		t.Fatal(err)
	}
	if got := names("beach"); len(got) != 0 {
		t.Fatalf("trashed items still found: %v", got)
	}
	if err := e.v.IndexMount(ctx, e.v.Mounts()[0]); err != nil {
		t.Fatal(err)
	}
	if got := names("beach"); len(got) != 0 {
		t.Fatalf("re-index walked into the trash: %v", got)
	}
	if _, err := e.v.RestoreTrash(ctx, ti.ID); err != nil {
		t.Fatal(err)
	}
	if got := names("beach"); len(got) != 2 {
		t.Fatalf("after restore: %v", got)
	}
	if r, _ := e.v.Search(ctx, "beach", 1); len(r.Results) != 1 || !r.Truncated {
		t.Fatalf("limit: %+v", r)
	}
}

func TestRemoteCache(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	cc, err := backend.NewContentCache(t.TempDir(), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	e.v.EnableCache(cc)
	dir := t.TempDir()
	e.v.newBackend = func(ctx context.Context, name, _, _ string, _ map[string]string) (backend.Backend, error) {
		return backend.NewRclone(ctx, name, "local", dir, nil)
	}
	// "webdav" so it's treated as remote; the bytes live in dir.
	if _, err := e.v.CreateMount(ctx, MountConfig{Name: "r", Type: "webdav"}); err != nil {
		t.Fatal(err)
	}
	raw, _ := backend.NewRclone(ctx, "raw", "local", dir, nil)
	secret := bytes.Repeat([]byte("top secret "), 100_000)
	e.put(t, "/r/docs/plain.txt", []byte("hello"), nil)
	e.put(t, "/r/docs/secret.txt", secret, ptr(true))
	list := func(p string) []string {
		t.Helper()
		es, err := e.v.List(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, x := range es {
			out = append(out, x.Name)
		}
		return out
	}
	found := func(q string) bool {
		t.Helper()
		r, err := e.v.Search(ctx, q, 10)
		if err != nil {
			t.Fatal(err)
		}
		return len(r.Results) > 0
	}
	list("/r/docs")

	// Written on the provider directly: hidden until the folder is refreshed,
	// and the refresh also updates the search index.
	raw.Put(ctx, "docs/outside.txt", bytes.NewReader([]byte("x")), 1, time.Now())
	if slices.Contains(list("/r/docs"), "outside.txt") || found("outside") {
		t.Fatal("cached listing changed by itself")
	}
	if err := e.v.Refresh("/r/docs"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(list("/r/docs"), "outside.txt") || !found("outside") {
		t.Fatal("refresh didn't pick up the new file")
	}

	// A folder moved in on the provider, reported by the change feed, gets
	// indexed all the way down.
	raw.Put(ctx, "moved/inner/deep.txt", bytes.NewReader([]byte("d")), 1, time.Now())
	m, _, _ := e.v.resolve("/r")
	e.v.providerChanged(m, []string{""})
	if !found("deep") || !slices.Contains(list("/r"), "moved") {
		t.Fatal("change feed didn't index the new folder")
	}

	// Reads go through the content cache; encrypted bytes stay encrypted.
	if got := e.read(t, "/r/docs/secret.txt", 0, -1); !bytes.Equal(got, secret) {
		t.Fatal("secret round trip")
	}
	if cc.Size() == 0 {
		t.Fatal("nothing cached")
	}
	filepath.WalkDir(cc.Dir(), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if b, _ := os.ReadFile(p); bytes.Contains(b, []byte("top secret")) {
				t.Fatalf("plaintext in content cache: %s", p)
			}
		}
		return nil
	})

	if err := e.v.DeleteMount(ctx, "r"); err != nil {
		t.Fatal(err)
	}
	if cc.Size() != 0 {
		t.Fatalf("detached mount still cached: %d bytes", cc.Size())
	}
}

// dupBackend makes a local folder look like a Drive folder holding two
// files named "a.txt".
type dupBackend struct {
	backend.Backend
	modes []backend.DedupeMode
}

func (d *dupBackend) List(ctx context.Context, dir string) ([]backend.Entry, error) {
	es, err := d.Backend.List(ctx, dir)
	if err == nil && dir == "" && len(d.modes) == 0 {
		for _, e := range es {
			if e.Name == "a.txt" {
				e.Version = "other"
				es = append(es, e)
				break
			}
		}
	}
	return es, err
}

func (d *dupBackend) Dedupe(_ context.Context, p string, mode backend.DedupeMode) error {
	d.modes = append(d.modes, mode)
	return nil
}

func TestDuplicates(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	dir := t.TempDir()
	dup := &dupBackend{}
	e.v.newBackend = func(ctx context.Context, name, _, _ string, _ map[string]string) (backend.Backend, error) {
		b, err := backend.NewRclone(ctx, name, "local", dir, nil)
		dup.Backend = b
		return dup, err
	}
	if _, err := e.v.CreateMount(ctx, MountConfig{Name: "g", Type: "drive"}); err != nil {
		t.Fatal(err)
	}
	e.put(t, "/g/a.txt", []byte("a"), nil)
	e.put(t, "/g/b.txt", []byte("b"), nil)
	es, err := e.v.List(ctx, "/g")
	if err != nil {
		t.Fatal(err)
	}
	var dups []string
	for _, x := range es {
		if x.Duplicate {
			dups = append(dups, x.Name)
		}
	}
	if len(dups) != 2 || dups[0] != "a.txt" || dups[1] != "a.txt" {
		t.Fatalf("duplicates = %v (entries %+v)", dups, es)
	}
	if err := e.v.Dedupe(ctx, "/g/a.txt", backend.DedupeRename); err != nil {
		t.Fatal(err)
	}
	if len(dup.modes) != 1 || dup.modes[0] != backend.DedupeRename {
		t.Fatalf("dedupe calls = %v", dup.modes)
	}
	if err := e.v.Dedupe(ctx, "/d/x", backend.DedupeRename); !errors.Is(err, backend.ErrUnsupported) {
		t.Fatalf("dedupe on a local drive: %v", err)
	}
}
