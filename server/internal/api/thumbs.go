package api

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"xzdrive/internal/thumb"
)

// Thumbnails are made on demand (at most thumbConcurrency at once, to bound
// CPU and memory on small servers). Previews of plain files are cached on
// disk; previews of encrypted files never touch the disk, so they stay
// private when the server is locked or its disk is read.

const thumbConcurrency = 3

var thumbSizes = map[int]bool{128: true, 256: true, 512: true}

func (s *Server) thumbPath(m string, version string, size int) string {
	h := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%d", m, version, size)))
	k := hex.EncodeToString(h[:])
	return filepath.Join(s.cfg.ThumbDir, k[:2], k+".jpg")
}

func (s *Server) thumbnail(w http.ResponseWriter, r *http.Request) {
	p, err := queryPath(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	size := 256
	if v := r.URL.Query().Get("size"); v != "" {
		if size, err = strconv.Atoi(v); err != nil || !thumbSizes[size] {
			s.fail(w, r, badRequest("size must be 128, 256 or 512"))
			return
		}
	}
	e, err := s.vfs.Stat(r.Context(), p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if e.IsDir || !thumb.Supported(e.Name) || e.Size > thumb.MaxInput {
		s.fail(w, r, thumb.ErrUnsupported)
		return
	}
	cache := ""
	if s.cfg.ThumbDir != "" && !e.Encrypted && e.Version != "" {
		cache = s.thumbPath(e.Path, e.Version, size)
		if b, err := os.ReadFile(cache); err == nil {
			writeThumb(w, b)
			return
		}
	}

	select {
	case s.thumbSem <- struct{}{}:
		defer func() { <-s.thumbSem }()
	case <-r.Context().Done():
		return
	}
	rc, _, err := s.vfs.Open(r.Context(), p, 0, -1)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	b, err := thumb.Make(rc, size)
	rc.Close()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if cache != "" {
		if err := writeFileAtomic(cache, b); err != nil {
			s.log.Warn("caching thumbnail", "err", err)
		}
	}
	writeThumb(w, b)
}

func writeThumb(w http.ResponseWriter, b []byte) {
	h := w.Header()
	h.Set("Content-Type", "image/jpeg")
	// The URL carries the file's version, so a cached copy never goes stale.
	h.Set("Cache-Control", "private, max-age=604800")
	h.Set("Content-Length", strconv.Itoa(len(b)))
	w.Write(b)
}

func writeFileAtomic(name string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(name), ".tmp-*")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(b)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), name)
}
