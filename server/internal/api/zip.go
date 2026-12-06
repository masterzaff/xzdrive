package api

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"xzdrive/internal/backend"
	"xzdrive/internal/vfs"
)

const maxZipItems = 10000

// zipRequests remembers what each zip link contains (paths can be many, too
// many for a URL). They live as long as their links, in memory: a restart
// ends them.
type zipRequests struct {
	mu sync.Mutex
	m  map[string]zipRequest
}

type zipRequest struct {
	paths   []string
	name    string
	expires time.Time
}

func (z *zipRequests) add(r zipRequest) string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	id := hex.EncodeToString(b[:])
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.m == nil {
		z.m = map[string]zipRequest{}
	}
	now := time.Now()
	for k, v := range z.m {
		if now.After(v.expires) {
			delete(z.m, k)
		}
	}
	z.m[id] = r
	return id
}

func (z *zipRequests) get(id string) (zipRequest, bool) {
	z.mu.Lock()
	defer z.mu.Unlock()
	r, ok := z.m[id]
	if ok && time.Now().After(r.expires) {
		delete(z.m, id)
		return r, false
	}
	return r, ok
}

// zipName picks the download's file name: the folder's name for one
// folder, else the parent folder's.
func zipName(paths []string, first vfs.Entry) string {
	if len(paths) == 1 {
		return first.Name + ".zip"
	}
	parent := path.Base(path.Dir(paths[0]))
	if parent == "/" || parent == "." || parent == "" {
		parent = "xzdrive"
	}
	return parent + ".zip"
}

func (s *Server) createZip(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Paths []string `json:"paths"`
	}
	if err := decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	if len(req.Paths) == 0 || len(req.Paths) > maxZipItems {
		s.fail(w, r, badRequest("paths must hold 1 to 10000 entries"))
		return
	}
	var first vfs.Entry
	for i, p := range req.Paths {
		e, err := s.vfs.Stat(r.Context(), p)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if e.Path == "/" || strings.Count(e.Path, "/") < 2 {
			s.fail(w, r, badRequest("a whole drive can't be zipped"))
			return
		}
		if i == 0 {
			first = e
		}
	}
	exp := time.Now().Add(s.cfg.LinkTTL).Truncate(time.Second)
	name := zipName(req.Paths, first)
	id := s.zips.add(zipRequest{paths: req.Paths, name: name, expires: exp})
	tok := s.signLink(linkClaims{Zip: id, Download: true, Expires: exp.Unix()})
	writeJSON(w, http.StatusOK, map[string]any{"url": s.cfg.PublicURL + "/dl/" + tok, "name": name, "expiresAt": exp.UTC()})
}

// serveZip streams the items as one zip, files stored as is (most content
// is already compressed, and storing keeps it fast). Folders are walked.
// Files that can't be read (e.g. encrypted while locked) are skipped and
// listed in a note inside the zip.
func (s *Server) serveZip(w http.ResponseWriter, r *http.Request, id string) {
	req, ok := s.zips.get(id)
	if !ok {
		writeErr(w, http.StatusNotFound, "not_found", "this download has expired; start it again")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/zip")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": req.name}))
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		return
	}
	zw := zip.NewWriter(w)
	z := &zipper{s: s, ctx: r.Context(), zw: zw, taken: map[string]bool{}}
	for _, p := range req.paths {
		e, err := s.vfs.Stat(z.ctx, p)
		if err != nil {
			z.skip(p, err)
			continue
		}
		name := backend.UniqueName(e.Name, z.taken)
		z.taken[name] = true
		if err := z.add(e, name); err != nil {
			// Mid-stream: the client gets a broken zip, which beats a silent gap.
			s.log.Warn("zip download interrupted", "path", p, "err", err)
			return
		}
	}
	if len(z.skipped) > 0 {
		if fw, err := zw.CreateHeader(&zip.FileHeader{Name: "xzdrive-skipped.txt", Method: zip.Store, Modified: time.Now()}); err == nil {
			fmt.Fprintf(fw, "These items couldn't be read and are not in this zip:\n\n%s\n", strings.Join(z.skipped, "\n"))
		}
	}
	if err := zw.Close(); err != nil && z.ctx.Err() == nil {
		s.log.Warn("zip download: finishing", "err", err)
	}
}

type zipper struct {
	s       *Server
	ctx     context.Context
	zw      *zip.Writer
	taken   map[string]bool
	skipped []string
}

func (z *zipper) skip(p string, err error) {
	reason := err.Error()
	if errors.Is(err, vfs.ErrLocked) {
		reason = "encrypted, and encryption is locked"
	}
	z.skipped = append(z.skipped, p+": "+reason)
}

// add writes e (a file, or a folder and everything in it) under name.
func (z *zipper) add(e vfs.Entry, name string) error {
	if err := z.ctx.Err(); err != nil {
		return err
	}
	if e.IsDir {
		if _, err := z.zw.CreateHeader(&zip.FileHeader{Name: name + "/", Modified: e.ModTime}); err != nil {
			return err
		}
		children, err := z.s.vfs.List(z.ctx, e.Path)
		if err != nil {
			z.skip(e.Path, err)
			return nil
		}
		seen := map[string]bool{}
		for _, c := range children {
			// Same-named duplicates (Drive) can't both live in a zip folder.
			n := backend.UniqueName(c.Name, seen)
			seen[n] = true
			if err := z.add(c, name+"/"+n); err != nil {
				return err
			}
		}
		return nil
	}
	rc, _, err := z.s.vfs.Open(z.ctx, e.Path, 0, -1)
	if err != nil {
		z.skip(e.Path, err)
		return nil
	}
	defer rc.Close()
	fw, err := z.zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store, Modified: e.ModTime})
	if err != nil {
		return err
	}
	_, err = io.Copy(fw, rc)
	return err
}
