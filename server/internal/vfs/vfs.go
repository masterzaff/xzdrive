// Package vfs is xzdrive's unified file tree: "/<mount>/<path>" over all
// attached backends, with transparent per-file encryption under the same name.
package vfs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"xzdrive/internal/backend"
	"xzdrive/internal/keys"
	"xzdrive/internal/store"
	"xzdrive/internal/xzcrypt"
)

var (
	ErrNotFound     = backend.ErrNotFound
	ErrLocked       = keys.ErrLocked
	ErrBadPath      = errors.New("vfs: invalid path")
	ErrIsRoot       = errors.New("vfs: operation not allowed on a mount root")
	ErrCrossMount   = errors.New("vfs: moving between mounts is not supported yet")
	ErrMountExists  = errors.New("vfs: a mount with that name already exists")
	ErrMountBusy    = errors.New("vfs: the drive is in use")
	ErrBadMountName = errors.New("vfs: mount names may use letters, digits, '.', '_' and '-' (max 64)")
	ErrSizeMismatch = errors.New("vfs: upload size does not match the declared size")
)

// sniffConcurrency bounds parallel header reads when listing uncached files.
const sniffConcurrency = 8

var mountNameRE = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// Mount is an attached backend.
type Mount struct {
	ID             int64
	Name           string
	Type           string
	Root           string
	EncryptDefault bool
	B              backend.Backend
	Err            error // set if the backend failed to initialise
}

// Entry is the plaintext view of a file or directory.
type Entry struct {
	Path      string    `json:"path"` // "/mount/a/b.png"
	Name      string    `json:"name"`
	IsDir     bool      `json:"isDir"`
	Size      int64     `json:"size"` // plaintext size; -1 for directories
	ModTime   time.Time `json:"modTime"`
	Encrypted bool      `json:"encrypted"`
	SHA256    string    `json:"sha256,omitempty"` // plaintext hash, when known
	Version   string    `json:"version,omitempty"`
	// EncryptPolicy is the explicit policy on a directory (nil = inherit).
	EncryptPolicy *bool `json:"encryptPolicy,omitempty"`
	// Duplicate is set when the folder holds another file (or folder) with
	// this same name, which some providers allow; the path is ambiguous
	// until the user resolves it (see Dedupe).
	Duplicate bool `json:"duplicate,omitempty"`
}

type VFS struct {
	st   *store.Store
	keys *keys.Manager
	// newBackend is swappable in tests.
	newBackend func(ctx context.Context, name, typ, root string, opts map[string]string) (backend.Backend, error)

	mu     sync.RWMutex
	mounts map[string]*Mount

	indexOnce sync.Once
	index     *indexState

	cacheOn    bool
	content    *backend.ContentCache
	listingDir string
}

func New(st *store.Store, km *keys.Manager) *VFS {
	return &VFS{
		st:   st,
		keys: km,
		newBackend: func(ctx context.Context, name, typ, root string, opts map[string]string) (backend.Backend, error) {
			return backend.NewRclone(ctx, name, typ, root, opts)
		},
		mounts: map[string]*Mount{},
	}
}

// --- paths ---

// split turns "/mount/a/b" into ("mount", "a/b"). The root returns ("", "").
func split(p string) (string, string, error) {
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return "", "", ErrBadPath
		}
	}
	p = path.Clean(p)
	if p == "/" {
		return "", "", nil
	}
	mount, rel, _ := strings.Cut(strings.TrimPrefix(p, "/"), "/")
	return mount, rel, nil
}

func join(mount, rel string) string {
	if rel == "" {
		return "/" + mount
	}
	return "/" + mount + "/" + rel
}

func (v *VFS) resolve(p string) (*Mount, string, error) {
	name, rel, err := split(p)
	if err != nil {
		return nil, "", err
	}
	if name == "" {
		return nil, "", nil
	}
	v.mu.RLock()
	m, ok := v.mounts[name]
	v.mu.RUnlock()
	if !ok {
		return nil, "", fmt.Errorf("%w: mount %q", ErrNotFound, name)
	}
	if m.Err != nil {
		return nil, "", fmt.Errorf("vfs: mount %q is unavailable: %w", name, m.Err)
	}
	if inTrash(rel) {
		return nil, "", fmt.Errorf("%w: %s", ErrNotFound, p)
	}
	return m, rel, nil
}

// --- mounts ---

type MountConfig struct {
	Name           string
	Type           string
	Root           string
	Options        map[string]string // rclone options, plaintext (sealed at rest)
	EncryptDefault bool
}

type sealedConfig struct {
	Options map[string]string `json:"options"`
}

func configAAD(id int64) string { return fmt.Sprintf("mount-config:%d", id) }

// CheckMountName reports whether name is valid and not taken.
// OnMount reports whether p is a path inside a connected mount (the
// mount root counts).
func (v *VFS) OnMount(p string) bool {
	m, _, err := v.resolve(p)
	return err == nil && m != nil
}

func (v *VFS) CheckMountName(name string) error {
	if !mountNameRE.MatchString(name) {
		return ErrBadMountName
	}
	v.mu.RLock()
	_, exists := v.mounts[name]
	v.mu.RUnlock()
	if exists {
		return ErrMountExists
	}
	return nil
}

// CreateMount validates, connects and saves a new mount.
func (v *VFS) CreateMount(ctx context.Context, mc MountConfig) (*Mount, error) {
	if err := v.CheckMountName(mc.Name); err != nil {
		return nil, err
	}
	b, err := v.newBackend(ctx, mc.Name, mc.Type, mc.Root, mc.Options)
	if err != nil {
		return nil, err
	}
	if _, err := b.List(ctx, ""); err != nil {
		return nil, fmt.Errorf("vfs: can't list the new mount: %w", err)
	}
	sm := &store.Mount{Name: mc.Name, Type: mc.Type, Root: mc.Root, Config: []byte{}, EncryptDefault: mc.EncryptDefault}
	if err := v.st.CreateMount(ctx, sm); err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(sealedConfig{Options: mc.Options})
	if sm.Config, err = v.keys.SealSecret(raw, configAAD(sm.ID)); err != nil {
		v.st.DeleteMount(ctx, sm.ID)
		return nil, err
	}
	if err := v.st.UpdateMount(ctx, sm); err != nil {
		v.st.DeleteMount(ctx, sm.ID)
		return nil, err
	}
	m := &Mount{ID: sm.ID, Name: sm.Name, Type: sm.Type, Root: sm.Root, EncryptDefault: sm.EncryptDefault}
	if v.content != nil {
		v.content.Drop(m.Name, "") // left by an earlier mount of the same name
	}
	v.dropListings(m.ID)
	m.B = v.wrap(m, b)
	v.mu.Lock()
	v.mounts[m.Name] = m
	v.mu.Unlock()
	v.kickIndex(m.ID)
	return m, nil
}

// LoadMounts connects every saved mount. A mount that fails to connect is
// kept with Err set, so it shows up as unavailable instead of vanishing.
func (v *VFS) LoadMounts(ctx context.Context) error {
	sms, err := v.st.ListMounts(ctx)
	if err != nil {
		return err
	}
	loaded := map[string]*Mount{}
	for _, sm := range sms {
		m := &Mount{ID: sm.ID, Name: sm.Name, Type: sm.Type, Root: sm.Root, EncryptDefault: sm.EncryptDefault}
		raw, err := v.keys.OpenSecret(sm.Config, configAAD(sm.ID))
		var sc sealedConfig
		if err == nil {
			err = json.Unmarshal(raw, &sc)
		}
		if err == nil {
			var b backend.Backend
			b, err = v.newBackend(ctx, sm.Name, sm.Type, sm.Root, sc.Options)
			if err == nil {
				m.B = v.wrap(m, b)
			}
		}
		m.Err = err
		loaded[m.Name] = m
	}
	v.mu.Lock()
	v.mounts = loaded
	v.mu.Unlock()
	return nil
}

// Mounts returns all mounts sorted by name.
func (v *VFS) Mounts() []*Mount {
	v.mu.RLock()
	defer v.mu.RUnlock()
	out := make([]*Mount, 0, len(v.mounts))
	for _, m := range v.mounts {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// DeleteMount detaches a mount. Stored files are not touched.
func (v *VFS) DeleteMount(ctx context.Context, name string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	m, ok := v.mounts[name]
	if !ok {
		return fmt.Errorf("%w: mount %q", ErrNotFound, name)
	}
	if err := v.st.DeleteMount(ctx, m.ID); err != nil {
		return err
	}
	// Mount IDs can be reused; don't let a new mount inherit this index time.
	_ = v.st.DeleteMeta(ctx, indexMetaKey(m.ID))
	delete(v.mounts, name)
	v.closeBackend(m)
	return nil
}

// RenameMount gives a mount a new name, which is also the first part of
// every path in it. What the server keeps per mount (favorites, recent files,
// folder policies, trash, the search index) is tied to the mount's ID and
// moves along; the connection is reopened under the new name and its caches
// start fresh. Callers make sure nothing is using the old paths.
func (v *VFS) RenameMount(ctx context.Context, from, to string) (*Mount, error) {
	if from == to {
		return v.mountNamed(from)
	}
	if err := v.CheckMountName(to); err != nil {
		return nil, err
	}
	old, err := v.mountNamed(from)
	if err != nil {
		return nil, err
	}
	var sm *store.Mount
	sms, err := v.st.ListMounts(ctx)
	if err != nil {
		return nil, err
	}
	for i := range sms {
		if sms[i].ID == old.ID {
			sm = &sms[i]
		}
	}
	if sm == nil {
		return nil, fmt.Errorf("%w: mount %q", ErrNotFound, from)
	}
	// Connect under the new name first; a drive that can't connect keeps its error, as at start-up.
	nm := &Mount{ID: sm.ID, Name: to, Type: sm.Type, Root: sm.Root, EncryptDefault: sm.EncryptDefault}
	raw, err := v.keys.OpenSecret(sm.Config, configAAD(sm.ID))
	var sc sealedConfig
	if err == nil {
		err = json.Unmarshal(raw, &sc)
	}
	var b backend.Backend
	if err == nil {
		b, err = v.newBackend(ctx, to, sm.Type, sm.Root, sc.Options)
	}
	nm.Err = err

	v.mu.Lock()
	if v.mounts[from] != old {
		v.mu.Unlock()
		return nil, fmt.Errorf("%w: the drive changed meanwhile, try again", ErrMountBusy)
	}
	if _, taken := v.mounts[to]; taken {
		v.mu.Unlock()
		return nil, ErrMountExists
	}
	sm.Name = to
	if err := v.st.UpdateMount(ctx, sm); err != nil {
		v.mu.Unlock()
		if b != nil {
			if c, ok := b.(io.Closer); ok {
				_ = c.Close()
			}
		}
		return nil, err
	}
	if b != nil {
		nm.B = v.wrap(nm, b)
	}
	delete(v.mounts, from)
	v.mounts[to] = nm
	v.mu.Unlock()
	if old.B != nil {
		v.closeBackend(old) // also drops the old name's cached contents
	}
	if v.content != nil {
		v.content.Drop(to, "") // left by an earlier mount of the new name
	}
	return nm, nil
}

func (v *VFS) mountNamed(name string) (*Mount, error) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	m, ok := v.mounts[name]
	if !ok {
		return nil, fmt.Errorf("%w: mount %q", ErrNotFound, name)
	}
	return m, nil
}

// SetMountEncryptDefault changes the mount-wide default for new uploads.
func (v *VFS) SetMountEncryptDefault(ctx context.Context, name string, on bool) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	m, ok := v.mounts[name]
	if !ok {
		return fmt.Errorf("%w: mount %q", ErrNotFound, name)
	}
	sms, err := v.st.ListMounts(ctx)
	if err != nil {
		return err
	}
	for _, sm := range sms {
		if sm.ID == m.ID {
			sm.EncryptDefault = on
			if err := v.st.UpdateMount(ctx, &sm); err != nil {
				return err
			}
			m.EncryptDefault = on
			return nil
		}
	}
	return fmt.Errorf("%w: mount %q", ErrNotFound, name)
}

// --- encryption policy ---

func ancestors(rel string) []string {
	out := []string{""}
	if rel == "" {
		return out
	}
	parts := strings.Split(rel, "/")
	for i := range parts {
		out = append(out, strings.Join(parts[:i+1], "/"))
	}
	return out
}

// PolicySource says where an effective policy came from.
type PolicySource string

const (
	SourceFolder  PolicySource = "folder"
	SourceMount   PolicySource = "mount"
	SourceDefault PolicySource = "default"
)

// EffectivePolicy returns whether new uploads into dir are encrypted, and
// which setting decided it (nearest folder, then mount, then plain).
func (v *VFS) EffectivePolicy(ctx context.Context, dir string) (bool, PolicySource, string, error) {
	m, rel, err := v.resolve(dir)
	if err != nil {
		return false, "", "", err
	}
	if m == nil {
		return false, "", "", ErrIsRoot
	}
	anc := ancestors(rel)
	pols, err := v.st.DirPolicies(ctx, m.ID, anc)
	if err != nil {
		return false, "", "", err
	}
	for i := len(anc) - 1; i >= 0; i-- {
		if enc, ok := pols[anc[i]]; ok {
			return enc, SourceFolder, join(m.Name, anc[i]), nil
		}
	}
	if m.EncryptDefault {
		return true, SourceMount, join(m.Name, ""), nil
	}
	return false, SourceDefault, "", nil
}

// SetDirPolicy sets (or with nil, clears) a folder's encrypt-new-uploads
// property. Existing files are not converted.
func (v *VFS) SetDirPolicy(ctx context.Context, dir string, encrypt *bool) error {
	m, rel, err := v.resolve(dir)
	if err != nil {
		return err
	}
	if m == nil {
		return ErrIsRoot
	}
	if rel != "" {
		e, err := m.B.Stat(ctx, rel)
		if err != nil {
			return err
		}
		if !e.IsDir {
			return backend.ErrNotDir
		}
	}
	return v.st.SetDirPolicy(ctx, m.ID, rel, encrypt)
}

// --- detection ---

// sniff decides whether a stored object is encrypted, using the cache when
// its version still matches.
func (v *VFS) sniff(ctx context.Context, m *Mount, e backend.Entry, cached map[string]store.FileInfo) (store.FileInfo, error) {
	if fi, ok := cached[e.Path]; ok && fi.Version == e.Version && e.Version != "" {
		return fi, nil
	}
	fi := store.FileInfo{Version: e.Version, PlainSize: e.Size}
	if ps, err := xzcrypt.PlaintextSize(e.Size); err == nil {
		rc, err := m.B.Open(ctx, e.Path, 0, xzcrypt.MagicSize)
		if err != nil {
			return fi, err
		}
		var magic [xzcrypt.MagicSize]byte
		_, err = io.ReadFull(rc, magic[:])
		rc.Close()
		if err != nil {
			return fi, err
		}
		if xzcrypt.IsEncrypted(magic[:]) {
			fi.Encrypted, fi.PlainSize = true, ps
		}
	}
	if e.Version != "" {
		if err := v.st.PutFile(ctx, m.ID, e.Path, fi); err != nil {
			return fi, err
		}
	}
	return fi, nil
}

func (v *VFS) toEntry(m *Mount, e backend.Entry, fi store.FileInfo) Entry {
	out := Entry{
		Path:    join(m.Name, e.Path),
		Name:    e.Name,
		IsDir:   e.IsDir,
		Size:    e.Size,
		ModTime: e.ModTime,
		Version: e.Version,
	}
	if !e.IsDir {
		out.Size, out.Encrypted, out.SHA256 = fi.PlainSize, fi.Encrypted, fi.SHA256
	}
	return out
}

// --- reads ---

// List returns the children of dir. Listing "/" returns the mounts.
func (v *VFS) List(ctx context.Context, dir string) ([]Entry, error) {
	es, _, err := v.list(ctx, dir, false)
	return es, err
}

// ListView is List for showing a folder: on a remote mount it may return
// an older listing at once (stale set) while a new one is fetched in the
// background, so asking again shortly gets the new one.
func (v *VFS) ListView(ctx context.Context, dir string) ([]Entry, bool, error) {
	return v.list(ctx, dir, true)
}

func (v *VFS) list(ctx context.Context, dir string, allowStale bool) ([]Entry, bool, error) {
	m, rel, err := v.resolve(dir)
	if err != nil {
		return nil, false, err
	}
	if m == nil {
		var out []Entry
		for _, m := range v.Mounts() {
			out = append(out, Entry{Path: "/" + m.Name, Name: m.Name, IsDir: true, Size: -1})
		}
		return out, false, nil
	}
	var bes []backend.Entry
	stale := false
	if c, ok := m.B.(*backend.Cached); ok && allowStale {
		bes, stale, err = c.ListStale(ctx, rel)
	} else {
		bes, err = m.B.List(ctx, rel)
	}
	if err != nil {
		return nil, false, err
	}
	if rel == "" {
		bes = slices.DeleteFunc(bes, func(e backend.Entry) bool { return e.Path == TrashDir })
	}
	var files, dirs []string
	for _, e := range bes {
		if e.IsDir {
			dirs = append(dirs, e.Path)
		} else {
			files = append(files, e.Path)
		}
	}
	cached, err := v.st.GetFiles(ctx, m.ID, files)
	if err != nil {
		return nil, false, err
	}
	pols, err := v.st.DirPolicies(ctx, m.ID, dirs)
	if err != nil {
		return nil, false, err
	}

	out := make([]Entry, len(bes))
	errs := make([]error, len(bes))
	sem := make(chan struct{}, sniffConcurrency)
	var wg sync.WaitGroup
	for i, e := range bes {
		if e.IsDir {
			out[i] = v.toEntry(m, e, store.FileInfo{})
			if enc, ok := pols[e.Path]; ok {
				out[i].EncryptPolicy = &enc
			}
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			fi, err := v.sniff(ctx, m, e, cached)
			out[i], errs[i] = v.toEntry(m, e, fi), err
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, false, err
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return out[i].Name < out[j].Name
	})
	markDuplicates(out)
	return out, stale, nil
}

func markDuplicates(es []Entry) {
	type key struct {
		name  string
		isDir bool
	}
	n := map[key]int{}
	for _, e := range es {
		n[key{e.Name, e.IsDir}]++
	}
	for i, e := range es {
		es[i].Duplicate = n[key{e.Name, e.IsDir}] > 1
	}
}

// Dedupe resolves files or folders sharing the name at p (see
// backend.DedupeMode).
func (v *VFS) Dedupe(ctx context.Context, p string, mode backend.DedupeMode) error {
	m, rel, err := v.resolve(p)
	if err != nil {
		return err
	}
	if m == nil || rel == "" {
		return ErrIsRoot
	}
	d, ok := m.B.(backend.Deduper)
	if !ok {
		return backend.ErrUnsupported
	}
	if err := d.Dedupe(ctx, rel, mode); err != nil {
		return err
	}
	// Re-detect encryption for the path and refresh the folder in the index.
	if err := v.st.DeleteFiles(ctx, m.ID, rel); err != nil {
		return err
	}
	dir := path.Dir(rel)
	if dir == "." {
		dir = ""
	}
	if es, err := m.B.List(indexing(ctx), dir); err == nil {
		_, _ = v.st.SyncDirNames(ctx, m.ID, dir, indexRows(m, dir, es))
	}
	return nil
}

// Stat returns one entry.
func (v *VFS) Stat(ctx context.Context, p string) (Entry, error) {
	m, rel, err := v.resolve(p)
	if err != nil {
		return Entry{}, err
	}
	if m == nil {
		return Entry{Path: "/", Name: "", IsDir: true, Size: -1}, nil
	}
	e, err := m.B.Stat(ctx, rel)
	if err != nil {
		return Entry{}, err
	}
	if e.IsDir {
		out := v.toEntry(m, e, store.FileInfo{})
		if rel == "" {
			out.Path, out.Name = "/"+m.Name, m.Name
		}
		pols, err := v.st.DirPolicies(ctx, m.ID, []string{rel})
		if err != nil {
			return Entry{}, err
		}
		if enc, ok := pols[rel]; ok {
			out.EncryptPolicy = &enc
		}
		return out, nil
	}
	cached, err := v.st.GetFiles(ctx, m.ID, []string{rel})
	if err != nil {
		return Entry{}, err
	}
	fi, err := v.sniff(ctx, m, e, cached)
	if err != nil {
		return Entry{}, err
	}
	return v.toEntry(m, e, fi), nil
}

// remoteReaderAt serves ReadAt with one ranged backend read per call. It is
// used for small reads (headers); bulk data goes through one stream.
type remoteReaderAt struct {
	ctx context.Context
	b   backend.Backend
	p   string
}

func (r remoteReaderAt) ReadAt(p []byte, off int64) (int, error) {
	rc, err := r.b.Open(r.ctx, r.p, off, int64(len(p)))
	if err != nil {
		return 0, err
	}
	defer rc.Close()
	n, err := io.ReadFull(rc, p)
	if errors.Is(err, io.ErrUnexpectedEOF) {
		err = io.EOF
	}
	return n, err
}

// Open returns plaintext bytes [off, off+n) of a file (n < 0: to the end),
// decrypting transparently. The returned Entry describes the whole file.
func (v *VFS) Open(ctx context.Context, p string, off, n int64) (io.ReadCloser, Entry, error) {
	e, err := v.Stat(ctx, p)
	if err != nil {
		return nil, Entry{}, err
	}
	if e.IsDir {
		return nil, Entry{}, backend.ErrIsDir
	}
	if off < 0 || off > e.Size {
		return nil, Entry{}, fmt.Errorf("vfs: offset %d out of range", off)
	}
	if n < 0 || off+n > e.Size {
		n = e.Size - off
	}
	m, rel, _ := v.resolve(p)
	if !e.Encrypted {
		rc, err := m.B.Open(ctx, rel, off, n)
		return rc, e, err
	}
	kek, err := v.keys.KEK()
	if err != nil {
		return nil, Entry{}, err
	}
	cipherSize := xzcrypt.CiphertextSize(e.Size)
	r, err := xzcrypt.NewReader(remoteReaderAt{ctx, m.B, rel}, cipherSize, kek)
	if err != nil {
		return nil, Entry{}, err
	}
	if n == 0 {
		return io.NopCloser(strings.NewReader("")), e, nil
	}
	start, end := xzcrypt.CipherRange(off, n, e.Size)
	body, err := m.B.Open(ctx, rel, start, end-start)
	if err != nil {
		return nil, Entry{}, err
	}
	return struct {
		io.Reader
		io.Closer
	}{r.DecryptRange(body, off, n), body}, e, nil
}

// --- writes ---

// exactReader fails if r yields more or fewer than n bytes.
type exactReader struct {
	r    io.Reader
	left int64
}

func (e *exactReader) Read(p []byte) (int, error) {
	if e.left == 0 {
		var one [1]byte
		k, err := e.r.Read(one[:])
		if k > 0 {
			return 0, ErrSizeMismatch
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return 0, err // e.g. a decryption failure surfacing at the end
		}
		return 0, io.EOF
	}
	if int64(len(p)) > e.left {
		p = p[:e.left]
	}
	n, err := e.r.Read(p)
	e.left -= int64(n)
	if errors.Is(err, io.EOF) && e.left > 0 {
		return n, ErrSizeMismatch
	}
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return n, err
}

// encryptStream returns a reader of the ciphertext of plain, which must be
// exactly size bytes long.
func encryptStream(plain io.Reader, kek *xzcrypt.KEK) io.ReadCloser {
	pr, pw := io.Pipe()
	go func() {
		_, err := xzcrypt.Encrypt(pw, plain, kek)
		pw.CloseWithError(err)
	}()
	return pr
}

// PutOptions controls an upload.
type PutOptions struct {
	// Encrypt overrides the folder/mount policy when non-nil.
	Encrypt *bool
	ModTime time.Time
}

// Put uploads a file of exactly size bytes, creating parent folders.
// Without an explicit choice the effective folder policy decides encryption.
func (v *VFS) Put(ctx context.Context, p string, r io.Reader, size int64, o PutOptions) (Entry, error) {
	m, rel, err := v.resolve(p)
	if err != nil {
		return Entry{}, err
	}
	if m == nil || rel == "" {
		return Entry{}, ErrIsRoot
	}
	if backend.IsTemp(path.Base(rel)) {
		return Entry{}, ErrBadPath
	}
	encrypt := false
	if o.Encrypt != nil {
		encrypt = *o.Encrypt
	} else if encrypt, _, _, err = v.EffectivePolicy(ctx, path.Dir(join(m.Name, rel))); err != nil {
		return Entry{}, err
	}
	if o.ModTime.IsZero() {
		o.ModTime = time.Now()
	}

	h := sha256.New()
	plain := io.TeeReader(&exactReader{r: r, left: size}, h)
	var be backend.Entry
	if encrypt {
		kek, err := v.keys.KEK()
		if err != nil {
			return Entry{}, err
		}
		ct := encryptStream(plain, kek)
		be, err = m.B.Put(ctx, rel, ct, xzcrypt.CiphertextSize(size), o.ModTime)
		ct.Close()
		if err != nil {
			return Entry{}, err
		}
	} else if be, err = m.B.Put(ctx, rel, plain, size, o.ModTime); err != nil {
		return Entry{}, err
	}
	fi := store.FileInfo{Version: be.Version, Encrypted: encrypt, PlainSize: size, SHA256: hexSum(h)}
	if err := v.st.PutFile(ctx, m.ID, rel, fi); err != nil {
		return Entry{}, err
	}
	v.indexAdd(ctx, m, rel, false)
	return v.toEntry(m, be, fi), nil
}

func hexSum(h hash.Hash) string { return hex.EncodeToString(h.Sum(nil)) }

// Convert encrypts or decrypts a file in place, keeping its path. It fails
// with backend.ErrChanged if the file is modified elsewhere meanwhile.
func (v *VFS) Convert(ctx context.Context, p string, encrypt bool) (Entry, error) {
	return v.convert(ctx, p, encrypt, nil)
}

// convert is Convert, reporting the stored bytes it reads to onBytes.
func (v *VFS) convert(ctx context.Context, p string, encrypt bool, onBytes func(int64)) (Entry, error) {
	e, err := v.Stat(ctx, p)
	if err != nil {
		return Entry{}, err
	}
	if e.IsDir {
		return Entry{}, backend.ErrIsDir
	}
	if e.Encrypted == encrypt {
		return e, nil
	}
	kek, err := v.keys.KEK()
	if err != nil {
		return Entry{}, err
	}
	m, rel, _ := v.resolve(p)
	raw, err := m.B.Open(ctx, rel, 0, -1)
	if err != nil {
		return Entry{}, err
	}
	defer raw.Close()
	var src io.Reader = raw
	if onBytes != nil {
		src = &countingReader{r: raw, add: onBytes}
	}

	h := sha256.New()
	var body io.Reader
	var newSize int64
	if encrypt {
		ct := encryptStream(io.TeeReader(&exactReader{r: src, left: e.Size}, h), kek)
		defer ct.Close()
		body, newSize = ct, xzcrypt.CiphertextSize(e.Size)
	} else {
		body = io.TeeReader(&exactReader{r: xzcrypt.NewStreamReader(src, kek), left: e.Size}, h)
		newSize = e.Size
	}
	be, err := m.B.Replace(ctx, rel, body, newSize, e.ModTime, e.Version)
	if err != nil {
		return Entry{}, err
	}
	fi := store.FileInfo{Version: be.Version, Encrypted: encrypt, PlainSize: e.Size, SHA256: hexSum(h)}
	if err := v.st.PutFile(ctx, m.ID, rel, fi); err != nil {
		return Entry{}, err
	}
	return v.toEntry(m, be, fi), nil
}

// Mkdir creates a folder and its parents.
func (v *VFS) Mkdir(ctx context.Context, p string) error {
	m, rel, err := v.resolve(p)
	if err != nil {
		return err
	}
	if m == nil || rel == "" {
		return ErrIsRoot
	}
	if err := m.B.Mkdir(ctx, rel); err != nil {
		return err
	}
	v.indexAdd(ctx, m, rel, true)
	return nil
}

// Delete removes a file or a folder tree.
func (v *VFS) Delete(ctx context.Context, p string) error {
	m, rel, err := v.resolve(p)
	if err != nil {
		return err
	}
	if m == nil || rel == "" {
		return ErrIsRoot
	}
	if err := m.B.Delete(ctx, rel); err != nil {
		return err
	}
	v.pathGone(ctx, m, rel)
	if err := v.st.DeleteFiles(ctx, m.ID, rel); err != nil {
		return err
	}
	return v.st.DeleteDirPolicies(ctx, m.ID, rel)
}

// Move renames within one mount. Files keep their encryption state; folder
// policies move with their folders.
func (v *VFS) Move(ctx context.Context, from, to string) error {
	mf, relFrom, err := v.resolve(from)
	if err != nil {
		return err
	}
	mt, relTo, err := v.resolve(to)
	if err != nil {
		return err
	}
	if mf == nil || mt == nil || relFrom == "" || relTo == "" {
		return ErrIsRoot
	}
	if mf != mt {
		return ErrCrossMount
	}
	if backend.IsTemp(path.Base(relTo)) {
		return ErrBadPath
	}
	if err := mf.B.Move(ctx, relFrom, relTo); err != nil {
		return err
	}
	v.pathMoved(ctx, mf, relFrom, relTo)
	// Cached detection is keyed by path; let the new paths be re-detected.
	if err := v.st.DeleteFiles(ctx, mf.ID, relFrom); err != nil {
		return err
	}
	if err := v.st.DeleteFiles(ctx, mf.ID, relTo); err != nil {
		return err
	}
	return v.st.MoveDirPolicies(ctx, mf.ID, relFrom, relTo)
}
