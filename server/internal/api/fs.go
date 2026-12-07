package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"xzdrive/internal/backend"
	"xzdrive/internal/vfs"
)

// --- mounts ---

type mountJSON struct {
	Name           string `json:"name"`
	Type           string `json:"type"`
	Root           string `json:"root"`
	EncryptDefault bool   `json:"encryptDefault"`
	Available      bool   `json:"available"`
	Error          string `json:"error,omitempty"`
	// Usage is the drive's space, when the provider reports it.
	Usage *usageJSON `json:"usage,omitempty"`
}

func toMountJSON(m *vfs.Mount) mountJSON {
	j := mountJSON{Name: m.Name, Type: m.Type, Root: m.Root, EncryptDefault: m.EncryptDefault, Available: m.Err == nil}
	if m.Err != nil {
		j.Error = m.Err.Error()
	}
	return j
}

func (s *Server) findMount(name string) (*vfs.Mount, error) {
	for _, m := range s.vfs.Mounts() {
		if m.Name == name {
			return m, nil
		}
	}
	return nil, fmt.Errorf("%w: mount %q", vfs.ErrNotFound, name)
}

func (s *Server) listMounts(w http.ResponseWriter, r *http.Request) {
	ms := s.vfs.Mounts()
	out := make([]mountJSON, len(ms))
	var wg sync.WaitGroup
	for i, m := range ms {
		out[i] = toMountJSON(m)
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i].Usage = toUsageJSON(s.usage.get(r.Context(), m, usageWait))
		}()
	}
	wg.Wait()
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createMount(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name           string            `json:"name"`
		Type           string            `json:"type"`
		Root           string            `json:"root"`
		Options        map[string]string `json:"options"`
		EncryptDefault bool              `json:"encryptDefault"`
	}
	if err := decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	m, err := s.vfs.CreateMount(r.Context(), vfs.MountConfig{
		Name: req.Name, Type: req.Type, Root: req.Root, Options: req.Options, EncryptDefault: req.EncryptDefault,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, toMountJSON(m))
}

func (s *Server) updateMount(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name           *string `json:"name"`
		EncryptDefault *bool   `json:"encryptDefault"`
	}
	if err := decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	name := r.PathValue("name")
	if req.Name != nil && *req.Name != name {
		if err := s.renameMount(r.Context(), name, *req.Name); err != nil {
			s.fail(w, r, err)
			return
		}
		name = *req.Name
	}
	if req.EncryptDefault != nil {
		if err := s.vfs.SetMountEncryptDefault(r.Context(), name, *req.EncryptDefault); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	m, err := s.findMount(name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toMountJSON(m))
}

func (s *Server) deleteMount(w http.ResponseWriter, r *http.Request) {
	if err := s.vfs.DeleteMount(r.Context(), r.PathValue("name")); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- fs ---

func queryPath(r *http.Request) (string, error) {
	p := r.URL.Query().Get("path")
	if p == "" {
		return "", badRequest("missing path")
	}
	return p, nil
}

func (s *Server) listDir(w http.ResponseWriter, r *http.Request) {
	p, err := queryPath(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if r.URL.Query().Get("refresh") == "true" {
		if err := s.vfs.Refresh(p); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	entries, stale, err := s.vfs.ListView(r.Context(), p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if entries == nil {
		entries = []vfs.Entry{}
	}
	// stale: an older listing, shown while a new one is fetched; ask again.
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries, "stale": stale})
}

func (s *Server) stat(w http.ResponseWriter, r *http.Request) {
	p, err := queryPath(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	e, err := s.vfs.Stat(r.Context(), p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, e)
}

type pathReq struct {
	Path string `json:"path"`
}

// pathOp handles the {path}-only POST endpoints.
func (s *Server) pathOp(w http.ResponseWriter, r *http.Request, op func(p string) error) {
	var req pathReq
	if err := decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	if req.Path == "" {
		s.fail(w, r, badRequest("missing path"))
		return
	}
	if err := op(req.Path); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) mkdir(w http.ResponseWriter, r *http.Request) {
	s.pathOp(w, r, func(p string) error { return s.vfs.Mkdir(r.Context(), p) })
}

// deletePath moves to the trash, or deletes for good with permanent.
func (s *Server) deletePath(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path      string `json:"path"`
		Permanent bool   `json:"permanent"`
	}
	if err := decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	if req.Path == "" {
		s.fail(w, r, badRequest("missing path"))
		return
	}
	if req.Permanent {
		if err := s.vfs.Delete(r.Context(), req.Path); err != nil {
			s.fail(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	t, err := s.vfs.Trash(r.Context(), req.Path)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

// dedupe resolves several files or folders sharing one name.
func (s *Server) dedupe(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string             `json:"path"`
		Mode backend.DedupeMode `json:"mode"`
	}
	if err := decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	switch req.Mode {
	case backend.DedupeRename, backend.DedupeNewest, backend.DedupeMerge:
	default:
		s.fail(w, r, badRequest("mode must be rename, newest or merge"))
		return
	}
	if err := s.vfs.Dedupe(r.Context(), req.Path, req.Mode); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- search ---

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		s.fail(w, r, badRequest("missing q"))
		return
	}
	res, err := s.vfs.Search(r.Context(), q, 200)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// --- trash ---

func (s *Server) listTrash(w http.ResponseWriter, r *http.Request) {
	ts, err := s.vfs.ListTrash(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ts)
}

func (s *Server) restoreTrash(w http.ResponseWriter, r *http.Request) {
	e, err := s.vfs.RestoreTrash(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, e)
}

func (s *Server) purgeTrash(w http.ResponseWriter, r *http.Request) {
	if err := s.vfs.PurgeTrash(r.Context(), r.PathValue("id")); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) emptyTrash(w http.ResponseWriter, r *http.Request) {
	n, err := s.vfs.EmptyTrash(r.Context(), time.Time{})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"purged": n})
}

func (s *Server) move(w http.ResponseWriter, r *http.Request) {
	var req struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if err := decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	if req.From == "" || req.To == "" {
		s.fail(w, r, badRequest("from and to are required"))
		return
	}
	if err := s.vfs.Move(r.Context(), req.From, req.To); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) getPolicy(w http.ResponseWriter, r *http.Request) {
	p, err := queryPath(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	enc, src, from, err := s.vfs.EffectivePolicy(r.Context(), p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := map[string]any{"encrypt": enc, "source": src}
	if from != "" {
		out["from"] = from
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) setPolicy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path    string `json:"path"`
		Encrypt *bool  `json:"encrypt"` // null clears
	}
	if err := decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.vfs.SetDirPolicy(r.Context(), req.Path, req.Encrypt); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) convert(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path    string `json:"path"`
		Encrypt bool   `json:"encrypt"`
	}
	if err := decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	e, err := s.vfs.Convert(r.Context(), req.Path, req.Encrypt)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, e)
}

// --- signed links ---

type linkClaims struct {
	Path     string `json:"p"`
	Zip      string `json:"z,omitempty"` // a zip request, instead of Path
	Download bool   `json:"d,omitempty"`
	Expires  int64  `json:"e"`
}

func (s *Server) signLink(c linkClaims) string {
	payload, _ := json.Marshal(c)
	mac := hmac.New(sha256.New, s.keys.MACKey("download links"))
	mac.Write(payload)
	return base64.RawURLEncoding.EncodeToString(payload) + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *Server) verifyLink(tok string) (linkClaims, bool) {
	var c linkClaims
	p64, m64, ok := strings.Cut(tok, ".")
	if !ok {
		return c, false
	}
	payload, err1 := base64.RawURLEncoding.DecodeString(p64)
	sig, err2 := base64.RawURLEncoding.DecodeString(m64)
	if err1 != nil || err2 != nil {
		return c, false
	}
	mac := hmac.New(sha256.New, s.keys.MACKey("download links"))
	mac.Write(payload)
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return c, false
	}
	if json.Unmarshal(payload, &c) != nil || time.Now().Unix() > c.Expires {
		return c, false
	}
	return c, true
}

func (s *Server) createLink(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path     string `json:"path"`
		Download bool   `json:"download"`
	}
	if err := decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	e, err := s.vfs.Stat(r.Context(), req.Path)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if e.IsDir {
		s.fail(w, r, badRequest("folders can't be downloaded"))
		return
	}
	s.vfs.NoteRecent(r.Context(), e.Path, vfs.RecentOpened)
	exp := time.Now().Add(s.cfg.LinkTTL).Truncate(time.Second)
	tok := s.signLink(linkClaims{Path: e.Path, Download: req.Download, Expires: exp.Unix()})
	writeJSON(w, http.StatusOK, map[string]any{"url": s.cfg.PublicURL + "/dl/" + tok, "expiresAt": exp.UTC()})
}

// Types a browser could execute or render as a page are never shown inline.
var activeTypes = []string{"text/html", "image/svg+xml", "text/xml", "application/xml",
	"application/xhtml+xml", "text/javascript", "application/javascript"}

func (s *Server) download(w http.ResponseWriter, r *http.Request) {
	c, ok := s.verifyLink(r.PathValue("token"))
	if !ok {
		writeErr(w, http.StatusForbidden, "unauthorized", "link is invalid or expired")
		return
	}
	if c.Zip != "" {
		s.serveZip(w, r, c.Zip)
		return
	}
	ctx := r.Context()
	e, err := s.vfs.Stat(ctx, c.Path)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if e.IsDir {
		s.fail(w, r, badRequest("not a file"))
		return
	}

	ctype := mime.TypeByExtension(path.Ext(e.Name))
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	base, _, _ := mime.ParseMediaType(ctype)
	disp := "inline"
	if c.Download {
		disp = "attachment"
	}
	for _, t := range activeTypes {
		if base == t {
			disp, ctype = "attachment", "application/octet-stream"
		}
	}
	h := w.Header()
	h.Set("Content-Type", ctype)
	h.Set("Content-Disposition", mime.FormatMediaType(disp, map[string]string{"filename": e.Name}))
	// Only the web app may frame a file (for in-app preview). PDFs can't be
	// sandboxed (Chrome refuses to render them), and their viewer runs no
	// page scripts, so they get just the framing rule.
	ancestors := "frame-ancestors " + strings.Join(append(slices.Clone(s.cfg.AllowedOrigins), "'self'"), " ")
	if base == "application/pdf" && disp == "inline" {
		h.Set("Content-Security-Policy", ancestors)
	} else {
		h.Set("Content-Security-Policy", "sandbox; default-src 'none'; "+ancestors)
	}
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "private, max-age=3600")
	h.Set("Accept-Ranges", "bytes")
	h.Set("Last-Modified", e.ModTime.UTC().Format(http.TimeFormat))

	off, n, partial, ok := parseRange(r.Header.Get("Range"), e.Size)
	if !ok {
		h.Set("Content-Range", fmt.Sprintf("bytes */%d", e.Size))
		writeErr(w, http.StatusRequestedRangeNotSatisfiable, "bad_request", "unsatisfiable range")
		return
	}
	status := http.StatusOK
	if partial {
		status = http.StatusPartialContent
		h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", off, off+n-1, e.Size))
	}
	h.Set("Content-Length", strconv.FormatInt(n, 10))
	if r.Method == http.MethodHead || n == 0 {
		w.WriteHeader(status)
		return
	}
	rc, _, err := s.vfs.Open(ctx, c.Path, off, n)
	if err != nil {
		h.Del("Content-Range")
		h.Del("Content-Length")
		h.Set("Content-Type", "application/json")
		h.Del("Content-Disposition")
		s.fail(w, r, err)
		return
	}
	defer rc.Close()
	w.WriteHeader(status)
	if _, err := io.Copy(w, rc); err != nil && ctx.Err() == nil {
		// Headers are gone; the client sees a short body.
		s.log.Warn("download interrupted", "path", c.Path, "err", err)
	}
}

// parseRange handles a single "bytes=" range. Multiple ranges or malformed
// headers fall back to the whole file, as RFC 9110 allows.
func parseRange(hdr string, size int64) (off, n int64, partial, ok bool) {
	spec, found := strings.CutPrefix(hdr, "bytes=")
	if !found || strings.Contains(spec, ",") || size == 0 {
		return 0, size, false, true
	}
	a, b, found := strings.Cut(strings.TrimSpace(spec), "-")
	if !found {
		return 0, size, false, true
	}
	if a == "" { // suffix: last b bytes
		k, err := strconv.ParseInt(b, 10, 64)
		if err != nil || k < 0 {
			return 0, size, false, true
		}
		if k == 0 {
			return 0, 0, false, false
		}
		k = min(k, size)
		return size - k, k, true, true
	}
	start, err := strconv.ParseInt(a, 10, 64)
	if err != nil || start < 0 {
		return 0, size, false, true
	}
	if start >= size {
		return 0, 0, false, false
	}
	end := size - 1
	if b != "" {
		e, err := strconv.ParseInt(b, 10, 64)
		if err != nil || e < start {
			return 0, size, false, true
		}
		end = min(e, size-1)
	}
	return start, end - start + 1, true, true
}

// renameMount renames a drive once nothing is working on its paths: jobs
// and uploads remember full paths, which would point nowhere afterwards.
// Backup destinations on the drive follow the new name.
func (s *Server) renameMount(ctx context.Context, from, to string) error {
	if err := s.vfs.CheckMountName(to); err != nil {
		return err
	}
	if _, err := s.findMount(from); err != nil {
		return err
	}
	if s.uploads != nil && s.uploads.activeUnder("/"+from) {
		return fmt.Errorf("%w: uploads to %s are still running; rename it once they finish", vfs.ErrMountBusy, from)
	}
	js, err := s.st.ListJobs(ctx, 0)
	if err != nil {
		return err
	}
	for _, j := range js {
		if (j.State == "queued" || j.State == "running") && mentionsMount(j.Params, from) {
			return fmt.Errorf("%w: a job in Activity is still working on %s; rename it once it finishes or is canceled", vfs.ErrMountBusy, from)
		}
	}
	if _, err := s.vfs.RenameMount(ctx, from, to); err != nil {
		return err
	}
	if s.backups != nil {
		set, err := s.backups.Settings(ctx)
		if err == nil {
			changed := false
			for i, d := range set.Drives {
				if d == "/"+from || strings.HasPrefix(d, "/"+from+"/") {
					set.Drives[i] = "/" + to + strings.TrimPrefix(d, "/"+from)
					changed = true
				}
			}
			if changed {
				_, err = s.backups.SetSettings(ctx, set)
			}
		}
		if err != nil {
			s.log.Warn("rename: backup destinations not updated", "from", from, "to", to, "err", err)
		}
	}
	return nil
}

// mentionsMount reports whether a job's JSON parameters hold a path on the mount.
func mentionsMount(params, name string) bool {
	return strings.Contains(params, `"/`+name+`"`) || strings.Contains(params, `"/`+name+`/`)
}
