package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"xzdrive/internal/backend"
	"xzdrive/internal/vfs"
)

// Upload sessions spool bytes to StagingDir (<id>.part, with <id>.json for
// the session) and upload to the backend once complete, because backends
// can't append. The committed offset is the size of the .part file, synced
// after every chunk, so sessions survive restarts.
//
// Finalising (encrypt + upload to the provider) can outlast proxy timeouts,
// so it runs in the background: the session moves to "finalizing", then to
// "done" (with the entry) or "failed" (retry by sending an empty chunk at
// offset == size).

type uploadState string

const (
	stateReceiving  uploadState = "receiving"
	stateFinalizing uploadState = "finalizing"
	stateDone       uploadState = "done"
	stateFailed     uploadState = "failed"
)

var (
	errBusy      = errors.New("upload is busy")
	errTooLarge  = errors.New("chunk is larger than allowed")
	uploadIDRE   = regexp.MustCompile(`^[0-9a-f]{32}$`)
	sha256HexRE  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	doneUploadTT = time.Hour // how long a finished session stays queryable
)

type uploadMeta struct {
	ID        string      `json:"id"`
	Path      string      `json:"path"`
	Size      int64       `json:"size"`
	Encrypt   bool        `json:"encrypt"`
	ModTime   time.Time   `json:"modTime"`
	SHA256    string      `json:"sha256,omitempty"`
	ExpiresAt time.Time   `json:"expiresAt"`
	State     uploadState `json:"state"`
	Error     string      `json:"error,omitempty"`
	Entry     *vfs.Entry  `json:"entry,omitempty"`
}

type upload struct {
	mu       sync.Mutex
	meta     uploadMeta
	offset   int64
	busy     bool          // a PATCH or WebSocket currently owns the .part file
	finished chan struct{} // closed when the current finalisation ends
}

type uploads struct {
	s   *Server
	dir string
	ctx context.Context // server lifetime; finalisation runs under it

	mu sync.Mutex
	m  map[string]*upload
}

func newUploads(ctx context.Context, s *Server) (*uploads, error) {
	u := &uploads{s: s, dir: s.cfg.StagingDir, ctx: ctx, m: map[string]*upload{}}
	if err := os.MkdirAll(u.dir, 0o700); err != nil {
		return nil, err
	}
	if err := u.load(); err != nil {
		return nil, err
	}
	go u.cleanupLoop()
	return u, nil
}

func (m *uploads) partPath(id string) string { return filepath.Join(m.dir, id+".part") }
func (m *uploads) metaPath(id string) string { return filepath.Join(m.dir, id+".json") }

// load restores sessions after a restart.
func (m *uploads) load() error {
	names, err := filepath.Glob(filepath.Join(m.dir, "*.json"))
	if err != nil {
		return err
	}
	for _, name := range names {
		raw, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		var meta uploadMeta
		if json.Unmarshal(raw, &meta) != nil || !uploadIDRE.MatchString(meta.ID) {
			m.s.log.Warn("skipping unreadable upload session", "file", name)
			continue
		}
		u := &upload{meta: meta}
		if meta.State != stateDone {
			fi, err := os.Stat(m.partPath(meta.ID))
			if err != nil {
				m.remove(meta.ID)
				continue
			}
			u.offset = fi.Size()
		}
		if meta.State == stateFinalizing {
			u.meta.State, u.meta.Error = stateFailed, "interrupted by a server restart; retry to finish"
		}
		m.m[meta.ID] = u
	}
	return nil
}

func (m *uploads) cleanupLoop() {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-t.C:
			m.cleanup(time.Now())
		}
	}
}

func (m *uploads) cleanup(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, u := range m.m {
		u.mu.Lock()
		expired := now.After(u.meta.ExpiresAt) && !u.busy && u.meta.State != stateFinalizing
		u.mu.Unlock()
		if expired {
			delete(m.m, id)
			m.remove(id)
		}
	}
}

func (m *uploads) remove(id string) {
	os.Remove(m.partPath(id))
	os.Remove(m.metaPath(id))
}

// persist writes the session file. Callers hold u.mu.
func (m *uploads) persist(u *upload) error {
	raw, err := json.Marshal(u.meta)
	if err != nil {
		return err
	}
	tmp := m.metaPath(u.meta.ID) + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, m.metaPath(u.meta.ID))
}

// activeUnder reports whether an unfinished upload targets dir or a path in it.
func (m *uploads) activeUnder(dir string) bool {
	m.mu.Lock()
	list := make([]*upload, 0, len(m.m))
	for _, u := range m.m {
		list = append(list, u)
	}
	m.mu.Unlock()
	for _, u := range list {
		u.mu.Lock()
		p, st := u.meta.Path, u.meta.State
		u.mu.Unlock()
		if st != stateDone && (p == dir || strings.HasPrefix(p, dir+"/")) {
			return true
		}
	}
	return false
}

func (m *uploads) get(id string) (*upload, error) {
	if !uploadIDRE.MatchString(id) {
		return nil, fmt.Errorf("%w: upload %q", vfs.ErrNotFound, id)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.m[id]
	if !ok {
		return nil, fmt.Errorf("%w: upload %q", vfs.ErrNotFound, id)
	}
	return u, nil
}

// view is the API representation. Callers hold u.mu.
func (m *uploads) view(u *upload) map[string]any {
	v := map[string]any{
		"id": u.meta.ID, "path": u.meta.Path, "size": u.meta.Size, "offset": u.offset,
		"chunkMax": m.s.cfg.ChunkMax, "encrypt": u.meta.Encrypt, "expiresAt": u.meta.ExpiresAt.UTC(),
		"state": u.meta.State,
	}
	if u.meta.Error != "" {
		v["error"] = u.meta.Error
	}
	if u.meta.Entry != nil {
		v["entry"] = u.meta.Entry
	}
	return v
}

type createUploadReq struct {
	Path    string    `json:"path"`
	Size    int64     `json:"size"`
	Encrypt *bool     `json:"encrypt"`
	ModTime time.Time `json:"modTime"`
	SHA256  string    `json:"sha256"`
}

func (m *uploads) create(ctx context.Context, req createUploadReq) (*upload, error) {
	p := req.Path
	if !strings.HasPrefix(p, "/") || path.Clean(p) != p || backend.IsTemp(path.Base(p)) {
		return nil, badRequest("invalid path %q", p)
	}
	if req.Size < 0 {
		return nil, badRequest("size must not be negative")
	}
	req.SHA256 = strings.ToLower(req.SHA256)
	if req.SHA256 != "" && !sha256HexRE.MatchString(req.SHA256) {
		return nil, badRequest("sha256 must be 64 hex characters")
	}
	// Resolving the policy also validates the destination folder's mount.
	enc, _, _, err := m.s.vfs.EffectivePolicy(ctx, path.Dir(p))
	if err != nil {
		return nil, err
	}
	if req.Encrypt != nil {
		enc = *req.Encrypt
	}
	if enc {
		if _, err := m.s.keys.KEK(); err != nil {
			return nil, err
		}
	}
	if req.ModTime.IsZero() {
		req.ModTime = time.Now()
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	id := hex.EncodeToString(raw)
	if err := os.WriteFile(m.partPath(id), nil, 0o600); err != nil {
		return nil, err
	}
	u := &upload{meta: uploadMeta{
		ID: id, Path: p, Size: req.Size, Encrypt: enc, ModTime: req.ModTime.UTC(), SHA256: req.SHA256,
		ExpiresAt: time.Now().Add(m.s.cfg.UploadTTL), State: stateReceiving,
	}}
	u.mu.Lock()
	defer u.mu.Unlock()
	if err := m.persist(u); err != nil {
		m.remove(id)
		return nil, err
	}
	m.mu.Lock()
	m.m[id] = u
	m.mu.Unlock()
	if req.Size == 0 {
		m.startFinalize(u)
	}
	return u, nil
}

// claim gives the caller exclusive write access while receiving.
func (u *upload) claim() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.busy {
		return fmt.Errorf("%w: another transfer is writing to this upload", errBusy)
	}
	if u.meta.State != stateReceiving {
		return fmt.Errorf("%w: upload is %s", errBusy, u.meta.State)
	}
	u.busy = true
	return nil
}

func (u *upload) release() {
	u.mu.Lock()
	u.busy = false
	u.mu.Unlock()
}

// retryIfFailed restarts finalisation of a complete, failed upload.
func (m *uploads) retryIfFailed(u *upload) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.meta.State == stateFailed && u.offset == u.meta.Size {
		m.startFinalize(u)
		return true
	}
	return false
}

// write appends up to max bytes from r. Bytes that arrived before an error
// are kept (and synced), so the client resumes after them. The caller must
// hold the claim.
func (m *uploads) write(u *upload, r io.Reader, max int64) (int64, error) {
	f, err := os.OpenFile(m.partPath(u.meta.ID), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(f, io.LimitReader(r, max))
	if err == nil {
		var probe [1]byte
		if k, _ := io.ReadFull(r, probe[:]); k > 0 {
			err = errTooLarge
		}
	}
	if serr := f.Sync(); serr != nil && err == nil {
		err = serr
	}
	if cerr := f.Close(); cerr != nil && err == nil {
		err = cerr
	}
	if fi, serr := os.Stat(m.partPath(u.meta.ID)); serr == nil {
		n = fi.Size() - u.currentOffset()
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.offset += n
	u.meta.ExpiresAt = time.Now().Add(m.s.cfg.UploadTTL)
	if u.offset == u.meta.Size {
		m.startFinalize(u)
	} else if perr := m.persist(u); perr != nil && err == nil {
		err = perr
	}
	return n, err
}

func (u *upload) currentOffset() int64 {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.offset
}

// startFinalize moves a complete upload to the backend in the background.
// Callers hold u.mu.
func (m *uploads) startFinalize(u *upload) {
	u.meta.State, u.meta.Error = stateFinalizing, ""
	u.finished = make(chan struct{})
	if err := m.persist(u); err != nil {
		m.s.log.Warn("saving upload session", "id", u.meta.ID, "err", err)
	}
	go m.finalize(u, u.meta, u.finished)
}

func (m *uploads) finalize(u *upload, meta uploadMeta, finished chan struct{}) {
	defer close(finished)
	entry, err := m.put(meta)

	u.mu.Lock()
	defer u.mu.Unlock()
	switch {
	case errors.Is(err, errHashMismatch):
		os.Truncate(m.partPath(meta.ID), 0)
		u.offset = 0
		u.meta.State, u.meta.Error = stateReceiving, err.Error()
	case err != nil:
		u.meta.State, u.meta.Error = stateFailed, err.Error()
		m.s.log.Warn("upload finalisation failed", "id", meta.ID, "path", meta.Path, "err", err)
	default:
		os.Remove(m.partPath(meta.ID))
		u.meta.State, u.meta.Entry = stateDone, &entry
		u.meta.ExpiresAt = time.Now().Add(doneUploadTT)
	}
	if err := m.persist(u); err != nil {
		m.s.log.Warn("saving upload session", "id", meta.ID, "err", err)
	}
}

var errHashMismatch = errors.New("the received data doesn't match the declared sha256; upload again from offset 0")

func (m *uploads) put(meta uploadMeta) (vfs.Entry, error) {
	f, err := os.Open(m.partPath(meta.ID))
	if err != nil {
		return vfs.Entry{}, err
	}
	defer f.Close()
	if meta.SHA256 != "" {
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return vfs.Entry{}, err
		}
		if hex.EncodeToString(h.Sum(nil)) != meta.SHA256 {
			return vfs.Entry{}, errHashMismatch
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return vfs.Entry{}, err
		}
	}
	enc := meta.Encrypt
	e, err := m.s.vfs.Put(m.ctx, meta.Path, f, meta.Size, vfs.PutOptions{Encrypt: &enc, ModTime: meta.ModTime})
	if err == nil {
		m.s.vfs.NoteRecent(m.ctx, e.Path, vfs.RecentUploaded)
	}
	return e, err
}

func (m *uploads) cancel(u *upload) error {
	u.mu.Lock()
	if u.busy || u.meta.State == stateFinalizing {
		u.mu.Unlock()
		return fmt.Errorf("%w: upload is in progress", errBusy)
	}
	id := u.meta.ID
	u.mu.Unlock()
	m.mu.Lock()
	delete(m.m, id)
	m.mu.Unlock()
	m.remove(id)
	return nil
}

// --- handlers ---

func (s *Server) createUpload(w http.ResponseWriter, r *http.Request) {
	var req createUploadReq
	if err := decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	u, err := s.uploads.create(r.Context(), req)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	writeJSON(w, http.StatusCreated, s.uploads.view(u))
}

func (s *Server) getUpload(w http.ResponseWriter, r *http.Request) {
	u, err := s.uploads.get(r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	writeJSON(w, http.StatusOK, s.uploads.view(u))
}

func (s *Server) writeUpload(w http.ResponseWriter, status int, u *upload) {
	u.mu.Lock()
	defer u.mu.Unlock()
	w.Header().Set("Upload-Offset", strconv.FormatInt(u.offset, 10))
	writeJSON(w, status, s.uploads.view(u))
}

func (s *Server) appendUpload(w http.ResponseWriter, r *http.Request) {
	u, err := s.uploads.get(r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// A non-simple content type forces a CORS preflight for browsers.
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/offset+octet-stream" {
		s.fail(w, r, badRequest("Content-Type must be application/offset+octet-stream"))
		return
	}
	off, err := strconv.ParseInt(r.Header.Get("Upload-Offset"), 10, 64)
	if err != nil {
		s.fail(w, r, badRequest("missing or invalid Upload-Offset"))
		return
	}
	if off == u.currentOffset() && s.uploads.retryIfFailed(u) {
		s.writeUpload(w, http.StatusOK, u)
		return
	}
	if err := u.claim(); err != nil {
		s.fail(w, r, err)
		return
	}
	defer u.release()
	cur := u.currentOffset()
	if off != cur {
		s.writeUpload(w, http.StatusConflict, u)
		return
	}
	max := min(s.cfg.ChunkMax, u.meta.Size-cur)
	if r.ContentLength > max {
		s.fail(w, r, fmt.Errorf("%w: at most %d bytes", errTooLarge, max))
		return
	}
	if _, err := s.uploads.write(u, r.Body, max); err != nil {
		if r.Context().Err() != nil {
			return // client went away; it resumes from GET /v1/uploads/{id}
		}
		if errors.Is(err, errTooLarge) {
			err = fmt.Errorf("%w: at most %d bytes", errBadRequest, max)
		}
		s.fail(w, r, err)
		return
	}
	s.writeUpload(w, http.StatusOK, u)
}

func (s *Server) cancelUpload(w http.ResponseWriter, r *http.Request) {
	u, err := s.uploads.get(r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.uploads.cancel(u); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type wsMsg struct {
	Offset *int64     `json:"offset,omitempty"`
	State  string     `json:"state,omitempty"`
	Done   bool       `json:"done,omitempty"`
	Entry  *vfs.Entry `json:"entry,omitempty"`
	Error  string     `json:"error,omitempty"`
}

// uploadWS receives file data as binary frames (see the createUpload docs).
// Origin is checked by originGuard before the upgrade.
func (s *Server) uploadWS(w http.ResponseWriter, r *http.Request) {
	u, err := s.uploads.get(r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.uploads.retryIfFailed(u)
	// Not claimable means either another transfer is writing (refuse) or the
	// upload is past receiving (just report how finalisation ends).
	claimErr := u.claim()
	receiving := claimErr == nil
	if !receiving {
		u.mu.Lock()
		writing := u.meta.State == stateReceiving
		u.mu.Unlock()
		if writing {
			s.fail(w, r, claimErr)
			return
		}
	}
	defer func() {
		if receiving {
			u.release()
		}
	}()

	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(s.cfg.ChunkMax)
	ctx := r.Context()
	send := func(m wsMsg) error {
		raw, _ := json.Marshal(m)
		wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return c.Write(wctx, websocket.MessageText, raw)
	}
	sendOffset := func() error {
		off := u.currentOffset()
		return send(wsMsg{Offset: &off})
	}

	if receiving {
		if err := sendOffset(); err != nil {
			return
		}
		for {
			u.mu.Lock()
			left := u.meta.Size - u.offset
			state := u.meta.State
			u.mu.Unlock()
			if state != stateReceiving || left == 0 {
				break
			}
			typ, rd, err := c.Reader(ctx)
			if err != nil {
				return // disconnected; the client resumes from the last ack
			}
			if typ != websocket.MessageBinary {
				c.Close(websocket.StatusUnsupportedData, "expected binary frames")
				return
			}
			_, werr := s.uploads.write(u, rd, left)
			if werr != nil {
				send(wsMsg{Error: werr.Error()})
				c.Close(websocket.StatusPolicyViolation, "upload error")
				return
			}
			if err := sendOffset(); err != nil {
				return
			}
		}
		u.release()
		receiving = false
	}

	// Wait for finalisation, keeping the socket alive through proxies.
	ctx = c.CloseRead(ctx)
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	for {
		u.mu.Lock()
		state, finished := u.meta.State, u.finished
		msg := wsMsg{Error: u.meta.Error, Entry: u.meta.Entry, Done: state == stateDone}
		u.mu.Unlock()
		if state != stateFinalizing {
			if state == stateReceiving && msg.Error == "" {
				msg.Error = "upload incomplete"
			}
			if !msg.Done && msg.Error == "" {
				msg.Error = "upload " + string(state)
			}
			send(msg)
			c.Close(websocket.StatusNormalClosure, "")
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-finished:
		case <-tick.C:
			if err := send(wsMsg{State: string(stateFinalizing)}); err != nil {
				return
			}
		}
	}
}
