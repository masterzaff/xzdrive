package backend

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/config/configmap"
	"github.com/rclone/rclone/fs/config/obscure"
	"github.com/rclone/rclone/fs/hash"
	"github.com/rclone/rclone/fs/object"
	"github.com/rclone/rclone/fs/operations"

	// Registered rclone backends. Add more here as they're supported.
	_ "github.com/rclone/rclone/backend/drive"
	_ "github.com/rclone/rclone/backend/local"
	_ "github.com/rclone/rclone/backend/webdav"
)

// SupportedTypes lists the rclone backend types xzdrive allows as mounts.
var SupportedTypes = []string{"local", "webdav", "drive"}

// replaceByUpdate lists backends where overwriting an object in place is
// atomic for readers (the new content appears all at once) and keeps the
// object's identity, e.g. Drive keeps the file ID and sharing.
var replaceByUpdate = map[string]bool{"drive": true}

// slowHash lists backends whose hashes are computed by reading the whole
// file; their Version uses size+modtime instead.
var slowHash = map[string]bool{"local": true}

const tempPrefix = ".xzd-tmp-"

// IsTemp reports whether name is an xzdrive temporary upload.
func IsTemp(name string) bool { return strings.HasPrefix(name, tempPrefix) }

// Rclone adapts an rclone fs.Fs to Backend.
type Rclone struct {
	typ string
	f   fs.Fs
}

var _ Backend = (*Rclone)(nil)

// NewRclone creates a backend of the given rclone type rooted at root.
// config holds rclone option values in plaintext; password options are
// obscured here as rclone expects.
func NewRclone(ctx context.Context, name, typ, root string, config map[string]string) (*Rclone, error) {
	supported := false
	for _, t := range SupportedTypes {
		supported = supported || t == typ
	}
	if !supported {
		return nil, fmt.Errorf("backend: unsupported type %q", typ)
	}
	info, err := fs.Find(typ)
	if err != nil {
		return nil, err
	}
	// The Fs outlives ctx (often a request's): rclone keeps the context
	// for later OAuth token refreshes, so a cancelled one breaks the mount
	// about an hour on ("couldn't fetch token: ... context canceled").
	ctx = context.WithoutCancel(ctx)
	m := withDefaults(info, config)
	for _, opt := range info.Options {
		if v, ok := m[opt.Name]; ok && opt.IsPassword && v != "" {
			if m[opt.Name], err = obscure.Obscure(v); err != nil {
				return nil, err
			}
		}
	}
	f, err := info.NewFs(ctx, name, root, m)
	if errors.Is(err, fs.ErrorIsFile) {
		return nil, fmt.Errorf("backend: root %q is a file", root)
	}
	if err != nil {
		return nil, err
	}
	return &Rclone{typ: typ, f: f}, nil
}

// withDefaults copies config and fills every option it leaves out with
// rclone's default (e.g. Drive's chunk_size), which rclone otherwise only
// applies through its global config layers (env vars, config file) that
// xzdrive deliberately doesn't use.
func withDefaults(info *fs.RegInfo, config map[string]string) configmap.Simple {
	m := configmap.Simple{}
	for _, opt := range info.Options {
		if _, ok := config[opt.Name]; !ok && opt.Default != nil {
			m[opt.Name] = opt.String()
		}
	}
	for k, v := range config {
		m[k] = v
	}
	return m
}

// Type returns the rclone backend type.
func (r *Rclone) Type() string { return r.typ }

func mapErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrorObjectNotFound), errors.Is(err, fs.ErrorDirNotFound):
		return fmt.Errorf("%w: %v", ErrNotFound, err)
	case errors.Is(err, fs.ErrorIsDir):
		return fmt.Errorf("%w: %v", ErrIsDir, err)
	case errors.Is(err, fs.ErrorDirExists):
		return fmt.Errorf("%w: %v", ErrExists, err)
	}
	return err
}

func clean(p string) string {
	p = path.Clean("/" + p)
	return strings.TrimPrefix(p, "/")
}

func (r *Rclone) version(ctx context.Context, o fs.ObjectInfo) string {
	for _, ht := range []hash.Type{hash.SHA256, hash.SHA1, hash.MD5} {
		if slowHash[r.typ] {
			break
		}
		if r.f.Hashes().Contains(ht) {
			if h, err := o.Hash(ctx, ht); err == nil && h != "" {
				return ht.String() + ":" + h
			}
		}
	}
	return "s" + strconv.FormatInt(o.Size(), 10) + "m" + strconv.FormatInt(o.ModTime(ctx).UnixNano(), 10)
}

func (r *Rclone) objEntry(ctx context.Context, o fs.Object) Entry {
	return Entry{
		Path:    o.Remote(),
		Name:    path.Base(o.Remote()),
		Size:    o.Size(),
		ModTime: o.ModTime(ctx),
		Version: r.version(ctx, o),
	}
}

func (r *Rclone) List(ctx context.Context, dir string) ([]Entry, error) {
	entries, err := r.f.List(ctx, clean(dir))
	if err != nil {
		if errors.Is(err, fs.ErrorDirNotFound) {
			// Distinguish "dir missing" from "path is a file".
			if _, serr := r.f.NewObject(ctx, clean(dir)); serr == nil {
				return nil, ErrNotDir
			}
		}
		return nil, mapErr(err)
	}
	out := make([]Entry, 0, len(entries))
	for _, e := range entries {
		switch v := e.(type) {
		case fs.Object:
			if IsTemp(path.Base(v.Remote())) {
				continue
			}
			out = append(out, r.objEntry(ctx, v))
		case fs.Directory:
			out = append(out, Entry{
				Path:    v.Remote(),
				Name:    path.Base(v.Remote()),
				IsDir:   true,
				Size:    -1,
				ModTime: v.ModTime(ctx),
			})
		}
	}
	return out, nil
}

func (r *Rclone) Stat(ctx context.Context, p string) (Entry, error) {
	p = clean(p)
	if p == "" {
		return Entry{IsDir: true, Size: -1}, nil
	}
	o, err := r.f.NewObject(ctx, p)
	if err == nil {
		return r.objEntry(ctx, o), nil
	}
	if !errors.Is(err, fs.ErrorObjectNotFound) && !errors.Is(err, fs.ErrorIsDir) {
		return Entry{}, mapErr(err)
	}
	// Maybe a directory: list the parent and look for it.
	parent, name := path.Split(p)
	entries, lerr := r.f.List(ctx, strings.TrimSuffix(parent, "/"))
	if lerr != nil {
		return Entry{}, fmt.Errorf("%w: %s", ErrNotFound, p)
	}
	for _, e := range entries {
		if d, ok := e.(fs.Directory); ok && path.Base(d.Remote()) == name {
			return Entry{Path: p, Name: name, IsDir: true, Size: -1, ModTime: d.ModTime(ctx)}, nil
		}
	}
	return Entry{}, fmt.Errorf("%w: %s", ErrNotFound, p)
}

func (r *Rclone) Open(ctx context.Context, p string, off, length int64) (io.ReadCloser, error) {
	o, err := r.f.NewObject(ctx, clean(p))
	if err != nil {
		return nil, mapErr(err)
	}
	var opts []fs.OpenOption
	switch {
	case length == 0:
		return io.NopCloser(strings.NewReader("")), nil
	case length > 0:
		opts = append(opts, &fs.RangeOption{Start: off, End: off + length - 1})
	case off > 0:
		opts = append(opts, &fs.RangeOption{Start: off, End: -1})
	}
	rc, err := o.Open(ctx, opts...)
	if err != nil {
		return nil, mapErr(err)
	}
	if length > 0 {
		// Some servers ignore Range; never hand back more than asked for.
		return struct {
			io.Reader
			io.Closer
		}{io.LimitReader(rc, length), rc}, nil
	}
	return rc, nil
}

func (r *Rclone) Put(ctx context.Context, p string, rd io.Reader, size int64, modTime time.Time) (Entry, error) {
	p = clean(p)
	if p == "" {
		return Entry{}, ErrIsDir
	}
	if dir := path.Dir(p); dir != "." {
		if err := r.f.Mkdir(ctx, dir); err != nil {
			return Entry{}, mapErr(err)
		}
	}
	info := object.NewStaticObjectInfo(p, modTime, size, true, nil, r.f)
	src := &readErrs{r: rd}
	o, err := r.f.Put(ctx, src, info)
	if err != nil {
		return Entry{}, src.or(mapErr(err))
	}
	if o.Size() != size && size >= 0 {
		return Entry{}, fmt.Errorf("backend: short upload of %s: stored %d of %d bytes", p, o.Size(), size)
	}
	return r.objEntry(ctx, o), nil
}

func (r *Rclone) Replace(ctx context.Context, p string, rd io.Reader, size int64, modTime time.Time, ifVersion string) (Entry, error) {
	p = clean(p)
	o, err := r.f.NewObject(ctx, p)
	if err != nil {
		return Entry{}, mapErr(err)
	}
	if r.version(ctx, o) != ifVersion {
		return Entry{}, ErrChanged
	}
	move := r.f.Features().Move
	if replaceByUpdate[r.typ] || move == nil {
		info := object.NewStaticObjectInfo(p, modTime, size, true, nil, r.f)
		src := &readErrs{r: rd}
		if err := o.Update(ctx, src, info); err != nil {
			return Entry{}, src.or(mapErr(err))
		}
		return r.objEntry(ctx, o), nil
	}

	// Upload next to the target, then server-side move over it.
	var rnd [8]byte
	_, _ = rand.Read(rnd[:])
	tmp := path.Join(path.Dir(p), tempPrefix+hex.EncodeToString(rnd[:]))
	if _, err := r.Put(ctx, tmp, rd, size, modTime); err != nil {
		r.removeQuiet(ctx, tmp)
		return Entry{}, err
	}
	tmpObj, err := r.f.NewObject(ctx, tmp)
	if err != nil {
		r.removeQuiet(ctx, tmp)
		return Entry{}, mapErr(err)
	}
	// Re-check right before the swap to narrow the race window.
	if cur, err := r.f.NewObject(ctx, p); err != nil || r.version(ctx, cur) != ifVersion {
		r.removeQuiet(ctx, tmp)
		return Entry{}, ErrChanged
	}
	newObj, err := move(ctx, tmpObj, p)
	if err != nil {
		r.removeQuiet(ctx, tmp)
		return Entry{}, mapErr(err)
	}
	return r.objEntry(ctx, newObj), nil
}

func (r *Rclone) removeQuiet(ctx context.Context, p string) {
	if o, err := r.f.NewObject(ctx, p); err == nil {
		_ = o.Remove(ctx)
	}
}

func (r *Rclone) Delete(ctx context.Context, p string) error {
	p = clean(p)
	if p == "" {
		return errors.New("backend: refusing to delete the mount root")
	}
	o, err := r.f.NewObject(ctx, p)
	if err == nil {
		return mapErr(o.Remove(ctx))
	}
	if !errors.Is(err, fs.ErrorObjectNotFound) && !errors.Is(err, fs.ErrorIsDir) {
		return mapErr(err)
	}
	if _, err := r.Stat(ctx, p); err != nil {
		return err
	}
	return mapErr(operations.Purge(ctx, r.f, p))
}

func (r *Rclone) Move(ctx context.Context, from, to string) error {
	from, to = clean(from), clean(to)
	if from == "" || to == "" {
		return errors.New("backend: cannot move the mount root")
	}
	if from == to {
		return nil
	}
	if strings.HasPrefix(to+"/", from+"/") {
		return errors.New("backend: cannot move a directory into itself")
	}
	if dir := path.Dir(to); dir != "." {
		if err := r.f.Mkdir(ctx, dir); err != nil {
			return mapErr(err)
		}
	}
	src, err := r.f.NewObject(ctx, from)
	if err == nil {
		var dst fs.Object
		if d, err := r.f.NewObject(ctx, to); err == nil {
			dst = d
		}
		_, err = operations.Move(ctx, r.f, dst, to, src)
		return mapErr(err)
	}
	if !errors.Is(err, fs.ErrorObjectNotFound) && !errors.Is(err, fs.ErrorIsDir) {
		return mapErr(err)
	}
	e, err := r.Stat(ctx, from)
	if err != nil {
		return err
	}
	if !e.IsDir {
		return fmt.Errorf("%w: %s", ErrNotFound, from)
	}
	if dirMove := r.f.Features().DirMove; dirMove != nil {
		err := dirMove(ctx, r.f, from, to)
		if !errors.Is(err, fs.ErrorCantDirMove) {
			return mapErr(err)
		}
	}
	return errors.New("backend: directory move not supported by this backend yet")
}

func (r *Rclone) Mkdir(ctx context.Context, dir string) error {
	return mapErr(r.f.Mkdir(ctx, clean(dir)))
}

var _ Abouter = (*Rclone)(nil)

// About reports the provider's space: the account quota for Drive, the
// file system for a local folder. ErrUnsupported when it can't tell.
func (r *Rclone) About(ctx context.Context) (Usage, error) {
	about := r.f.Features().About
	if about == nil {
		return Usage{}, errors.ErrUnsupported
	}
	u, err := about(ctx)
	if err != nil {
		return Usage{}, mapErr(err)
	}
	return Usage{Total: u.Total, Used: u.Used, Free: u.Free}, nil
}

var _ Watcher = (*Rclone)(nil)

// Watch relays the provider's change notifications (Drive's change feed).
// Paths are relative to the mount root, like everywhere else here.
func (r *Rclone) Watch(ctx context.Context, every time.Duration, fn func(p string, isDir bool)) bool {
	notify := r.f.Features().ChangeNotify
	if notify == nil {
		return false
	}
	flush := r.f.Features().DirCacheFlush
	checked := map[string]time.Time{}
	interval := make(chan time.Duration, 1)
	interval <- every
	notify(ctx, func(p string, t fs.EntryType) {
		if IsTemp(path.Base(p)) {
			return
		}
		if t == fs.EntryDirectory && flush != nil {
			// Before anyone re-lists it: a stale path → ID mapping would
			// make the old listing come back and be cached again.
			r.recheckDir(ctx, p, checked, flush)
		}
		fn(p, t == fs.EntryDirectory)
	}, interval)
	go func() {
		<-ctx.Done()
		close(interval) // stops rclone's poller
	}()
	return true
}

// recheckDir drops the backend's path → folder ID cache when a folder the
// change feed mentioned isn't at that path any more. Drive resolves a path
// one folder at a time and remembers each ID until restart, so a folder
// renamed, moved or trashed in Drive itself would otherwise keep answering
// to its old path: listing it shows the folder, and uploads there land in
// the moved (or trashed) folder. Only real moves flush, since a flush also
// costs the feed the paths of folders not looked up again since.
// checked skips paths seen in the last two seconds (one change is often
// reported twice, as its old and new path); it is used from the feed's
// single goroutine only.
func (r *Rclone) recheckDir(ctx context.Context, p string, checked map[string]time.Time, flush func()) {
	now := time.Now()
	for k, at := range checked {
		if now.Sub(at) > 2*time.Second {
			delete(checked, k)
		}
	}
	if _, seen := checked[p]; seen {
		return
	}
	checked[p] = now
	if e, err := r.Stat(ctx, p); err == nil && e.IsDir {
		return
	}
	flush()
}

// readErrs remembers why reading the data to upload failed. Providers'
// clients wrap such an error into their own (often as plain text), which
// would make a damaged or undecryptable file look like a network problem
// and be retried for ever; the reader's own error is the real cause.
type readErrs struct {
	r   io.Reader
	err error
}

func (e *readErrs) Read(p []byte) (int, error) {
	n, err := e.r.Read(p)
	if err != nil && err != io.EOF && e.err == nil {
		e.err = err
	}
	return n, err
}

// or returns the read error if there was one, else the upload's error.
func (e *readErrs) or(upload error) error {
	if e.err != nil && !errors.Is(e.err, context.Canceled) {
		return fmt.Errorf("%w (upload: %v)", e.err, upload)
	}
	return upload
}
