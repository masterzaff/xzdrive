package api

// WebDAV re-export: /dav/ shows the same unified tree as the web app, with
// decryption and the encryption policy applied, so file managers and phone
// apps see plain files. Clients sign in with HTTP Basic auth using an app
// password (any user name). Deletes go to the trash.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/webdav"

	"xzdrive/internal/backend"
	"xzdrive/internal/keys"
	"xzdrive/internal/store"
	"xzdrive/internal/vfs"
)

const davPrefix = "/dav"

func (s *Server) davHandler() http.Handler {
	h := &webdav.Handler{
		Prefix:     davPrefix,
		FileSystem: &davFS{s: s, junk: &junkStore{dir: filepath.Join(s.cfg.StagingDir, "dav-junk")}},
		LockSystem: webdav.NewMemLS(),
		Logger: func(r *http.Request, err error) {
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				s.log.Warn("webdav", "method", r.Method, "path", r.URL.Path, "err", err)
			}
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// App passwords are 160-bit random, so a right one is never held
		// back; the limit only slows clients sending wrong ones, and has its
		// own counter so a misconfigured file manager can't lock the web
		// sign-in.
		ip := s.clientIP(r)
		_, pass, ok := r.BasicAuth()
		if ok {
			sum := sha256.Sum256([]byte(pass))
			valid, err := s.st.UseAppPassword(r.Context(), sum[:])
			if err != nil {
				s.fail(w, r, err)
				return
			}
			ok = valid
		}
		if !ok {
			if pass != "" {
				if !s.davLimiter.Allow(ip) {
					w.Header().Set("Retry-After", strconv.Itoa(int(s.davLimiter.window.Seconds())))
					http.Error(w, "too many wrong app passwords from this address; wait 15 minutes, or use the right one", http.StatusTooManyRequests)
					return
				}
				s.davLimiter.Fail(ip)
			}
			w.Header().Set("WWW-Authenticate", `Basic realm="xzdrive", charset="UTF-8"`)
			http.Error(w, "use an xzdrive app password (not your login password)", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// davErr maps VFS errors onto the os errors x/net/webdav understands.
func davErr(op, name string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, vfs.ErrNotFound), errors.Is(err, store.ErrNotFound):
		return &fs.PathError{Op: op, Path: name, Err: fs.ErrNotExist}
	case errors.Is(err, backend.ErrExists), errors.Is(err, vfs.ErrMountExists):
		return &fs.PathError{Op: op, Path: name, Err: fs.ErrExist}
	case errors.Is(err, vfs.ErrIsRoot), errors.Is(err, vfs.ErrBadPath), errors.Is(err, vfs.ErrCrossMount),
		errors.Is(err, keys.ErrLocked), errors.Is(err, backend.ErrIsDir), errors.Is(err, backend.ErrNotDir):
		return &fs.PathError{Op: op, Path: name, Err: fs.ErrPermission}
	}
	// Anything else (a drive that's unavailable, a provider error) is still
	// reported as a path error: in a PROPFIND listing, x/net/webdav skips
	// such an item, while any other error aborts the whole multistatus
	// mid-stream and clients see a broken folder ("does not exist").
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return err
	}
	return &fs.PathError{Op: op, Path: name, Err: err}
}

type davFS struct {
	s    *Server
	junk *junkStore
}

func (d *davFS) Mkdir(ctx context.Context, name string, _ os.FileMode) error {
	if isJunk(name) {
		return &fs.PathError{Op: "mkdir", Path: name, Err: fs.ErrPermission}
	}
	if _, err := d.s.vfs.Stat(ctx, name); err == nil {
		return &fs.PathError{Op: "mkdir", Path: name, Err: fs.ErrExist}
	}
	return davErr("mkdir", name, d.s.vfs.Mkdir(ctx, name))
}

func (d *davFS) RemoveAll(ctx context.Context, name string) error {
	if isJunk(name) {
		if err := d.junk.remove(name); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		// Not ours: an older one stored on the drive is removed as usual.
	}
	_, err := d.s.vfs.Trash(ctx, name)
	return davErr("remove", name, err)
}

func (d *davFS) Rename(ctx context.Context, from, to string) error {
	if isJunk(from) && isJunk(to) {
		if err := d.junk.rename(from, to); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return davErr("rename", from, d.s.vfs.Move(ctx, from, to))
}

func (d *davFS) Stat(ctx context.Context, name string) (os.FileInfo, error) {
	if isJunk(name) {
		if fi, err := d.junk.stat(name); err == nil {
			return fi, nil
		}
	}
	e, err := d.s.vfs.Stat(ctx, name)
	if err != nil {
		return nil, davErr("stat", name, err)
	}
	return davInfo{e}, nil
}

func (d *davFS) OpenFile(ctx context.Context, name string, flag int, _ os.FileMode) (webdav.File, error) {
	if isJunk(name) {
		f, err := d.junk.open(name, flag)
		// Reads fall through to the drive for junk stored there before.
		if !errors.Is(err, fs.ErrNotExist) || flag&os.O_CREATE != 0 {
			return f, err
		}
	}
	e, err := d.s.vfs.Stat(ctx, name)
	exists := err == nil
	if err != nil && !errors.Is(err, vfs.ErrNotFound) {
		return nil, davErr("open", name, err)
	}
	if flag&(os.O_WRONLY|os.O_RDWR|os.O_CREATE|os.O_TRUNC) == 0 {
		if !exists {
			return nil, davErr("open", name, vfs.ErrNotFound)
		}
		return &davReader{ctx: ctx, v: d.s.vfs, e: e}, nil
	}
	if exists && e.IsDir {
		return nil, davErr("open", name, backend.ErrIsDir)
	}
	if !exists && flag&os.O_CREATE == 0 {
		return nil, davErr("open", name, vfs.ErrNotFound)
	}
	if exists && flag&os.O_EXCL != 0 {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrExist}
	}
	tmp, err := os.CreateTemp(d.s.cfg.StagingDir, "dav-*")
	if err != nil {
		return nil, err
	}
	// Writing replaces the whole file (WebDAV PUT always does); an existing
	// file opened without O_TRUNC and never written is left alone.
	return &davWriter{ctx: ctx, v: d.s.vfs, name: name, tmp: tmp, dirty: !exists || flag&os.O_TRUNC != 0}, nil
}

// --- file info ---

type davInfo struct{ e vfs.Entry }

func (i davInfo) Name() string {
	if i.e.Name == "" {
		return "/"
	}
	return i.e.Name
}
func (i davInfo) Size() int64 {
	if i.e.IsDir || i.e.Size < 0 {
		return 0
	}
	return i.e.Size
}
func (i davInfo) Mode() os.FileMode {
	if i.e.IsDir {
		return fs.ModeDir | 0o755
	}
	return 0o644
}
func (i davInfo) ModTime() time.Time { return i.e.ModTime }
func (i davInfo) IsDir() bool        { return i.e.IsDir }
func (i davInfo) Sys() any           { return nil }

// ContentType avoids webdav opening (and decrypting) every file in a listing.
func (i davInfo) ContentType(context.Context) (string, error) {
	if t := mime.TypeByExtension(path.Ext(i.e.Name)); t != "" {
		return t, nil
	}
	return "application/octet-stream", nil
}

func (i davInfo) ETag(context.Context) (string, error) {
	if i.e.Version == "" {
		return "", webdav.ErrNotImplemented
	}
	sum := sha256.Sum256([]byte(i.e.Version))
	return `"` + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:15]) + `"`, nil
}

// --- reading ---

type davReader struct {
	ctx context.Context
	v   *vfs.VFS
	e   vfs.Entry
	pos int64
	rc  io.ReadCloser
}

func (f *davReader) Read(p []byte) (int, error) {
	if f.e.IsDir {
		return 0, &fs.PathError{Op: "read", Path: f.e.Path, Err: errors.New("is a directory")}
	}
	if f.pos >= f.e.Size {
		return 0, io.EOF
	}
	if f.rc == nil {
		rc, _, err := f.v.Open(f.ctx, f.e.Path, f.pos, -1)
		if err != nil {
			return 0, davErr("read", f.e.Path, err)
		}
		f.rc = rc
	}
	n, err := f.rc.Read(p)
	f.pos += int64(n)
	return n, err
}

func (f *davReader) Seek(off int64, whence int) (int64, error) {
	var abs int64
	switch whence {
	case io.SeekStart:
		abs = off
	case io.SeekCurrent:
		abs = f.pos + off
	case io.SeekEnd:
		abs = f.e.Size + off
	}
	if abs < 0 {
		return 0, errors.New("negative position")
	}
	if abs != f.pos && f.rc != nil {
		f.rc.Close()
		f.rc = nil
	}
	f.pos = abs
	return abs, nil
}

func (f *davReader) Readdir(count int) ([]fs.FileInfo, error) {
	if !f.e.IsDir {
		return nil, &fs.PathError{Op: "readdir", Path: f.e.Path, Err: errors.New("not a directory")}
	}
	es, err := f.v.List(f.ctx, f.e.Path)
	if err != nil {
		return nil, davErr("readdir", f.e.Path, err)
	}
	out := make([]fs.FileInfo, 0, len(es))
	for _, e := range es {
		out = append(out, davInfo{e})
	}
	if count > 0 && len(out) > count {
		out = out[:count]
	}
	return out, nil
}

func (f *davReader) Stat() (fs.FileInfo, error) { return davInfo{f.e}, nil }
func (f *davReader) Write([]byte) (int, error) {
	return 0, &fs.PathError{Op: "write", Path: f.e.Path, Err: fs.ErrPermission}
}
func (f *davReader) Close() error {
	if f.rc != nil {
		return f.rc.Close()
	}
	return nil
}

// --- writing: spooled to the staging dir, stored on Close ---

type davWriter struct {
	ctx   context.Context
	v     *vfs.VFS
	name  string
	tmp   *os.File
	size  int64
	dirty bool
}

func (f *davWriter) Write(p []byte) (int, error) {
	n, err := f.tmp.Write(p)
	f.size += int64(n)
	f.dirty = true
	return n, err
}

func (f *davWriter) Close() error {
	defer os.Remove(f.tmp.Name())
	defer f.tmp.Close()
	if !f.dirty {
		return nil
	}
	if _, err := f.tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	_, err := f.v.Put(f.ctx, f.name, f.tmp, f.size, vfs.PutOptions{})
	return davErr("write", f.name, err)
}

func (f *davWriter) Read([]byte) (int, error)           { return 0, errors.New("file is open for writing") }
func (f *davWriter) Seek(int64, int) (int64, error)     { return 0, errors.New("file is open for writing") }
func (f *davWriter) Readdir(int) ([]fs.FileInfo, error) { return nil, errors.New("not a directory") }
func (f *davWriter) Stat() (fs.FileInfo, error) {
	return davInfo{vfs.Entry{Path: f.name, Name: path.Base(f.name), Size: f.size, ModTime: time.Now()}}, nil
}

// --- app passwords (web app manages them) ---

type appPasswordJSON struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
	// Password is only returned when it's created.
	Password string `json:"password,omitempty"`
}

func toAppPasswordJSON(a store.AppPassword) appPasswordJSON {
	j := appPasswordJSON{ID: a.ID, Name: a.Name, CreatedAt: a.CreatedAt}
	if !a.LastUsedAt.IsZero() {
		j.LastUsedAt = &a.LastUsedAt
	}
	return j
}

func (s *Server) listAppPasswords(w http.ResponseWriter, r *http.Request) {
	as, err := s.st.ListAppPasswords(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]appPasswordJSON, 0, len(as))
	for _, a := range as {
		out = append(out, toAppPasswordJSON(a))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createAppPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if err := decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 100 {
		s.fail(w, r, badRequest("name must be 1-100 characters"))
		return
	}
	enc := base32.StdEncoding.WithPadding(base32.NoPadding)
	var raw [20]byte
	var id [10]byte
	rand.Read(raw[:])
	rand.Read(id[:])
	// Groups of four characters are easier to type on a phone.
	pw := strings.ToLower(enc.EncodeToString(raw[:]))
	var groups []string
	for i := 0; i < len(pw); i += 4 {
		groups = append(groups, pw[i:min(i+4, len(pw))])
	}
	pw = strings.Join(groups, "-")
	sum := sha256.Sum256([]byte(pw))
	a, err := s.st.CreateAppPassword(r.Context(), strings.ToLower(enc.EncodeToString(id[:])), req.Name, sum[:])
	if err != nil {
		s.fail(w, r, err)
		return
	}
	j := toAppPasswordJSON(a)
	j.Password = pw
	writeJSON(w, http.StatusCreated, j)
}

func (s *Server) deleteAppPassword(w http.ResponseWriter, r *http.Request) {
	if err := s.st.DeleteAppPassword(r.Context(), r.PathValue("id")); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
