package api

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/webdav"

	"xzdrive/internal/vfs"
)

// macOS and Windows write housekeeping files through WebDAV (AppleDouble
// "._name" companions, .DS_Store folder settings, Thumbs.db, desktop.ini).
// Refusing them breaks Finder copies (error -36), so they are kept here on
// the server for a day, enough for the client that wrote them, and never
// reach the drives or show up in listings.
const junkTTL = 24 * time.Hour

func isJunk(name string) bool {
	b := path.Base(name)
	return strings.HasPrefix(b, "._") || b == ".DS_Store" ||
		strings.EqualFold(b, "Thumbs.db") || strings.EqualFold(b, "desktop.ini")
}

type junkStore struct {
	dir string

	mu        sync.Mutex
	lastPrune time.Time
}

func (j *junkStore) file(name string) string {
	sum := sha256.Sum256([]byte(path.Clean("/" + name)))
	return filepath.Join(j.dir, hex.EncodeToString(sum[:16]))
}

func (j *junkStore) info(name string, fi fs.FileInfo) davInfo {
	return davInfo{vfs.Entry{Path: name, Name: path.Base(name), Size: fi.Size(), ModTime: fi.ModTime()}}
}

func (j *junkStore) stat(name string) (fs.FileInfo, error) {
	fi, err := os.Stat(j.file(name))
	if err != nil {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrNotExist}
	}
	if time.Since(fi.ModTime()) > junkTTL {
		_ = os.Remove(j.file(name))
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrNotExist}
	}
	return j.info(name, fi), nil
}

func (j *junkStore) open(name string, flag int) (webdav.File, error) {
	if flag&(os.O_WRONLY|os.O_RDWR|os.O_CREATE|os.O_TRUNC) != 0 {
		if err := os.MkdirAll(j.dir, 0o700); err != nil {
			return nil, err
		}
		j.prune()
	} else if _, err := j.stat(name); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(j.file(name), flag, 0o600)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	if err != nil {
		return nil, err
	}
	return &junkFile{File: f, j: j, name: name}, nil
}

func (j *junkStore) remove(name string) error {
	err := os.Remove(j.file(name))
	if errors.Is(err, fs.ErrNotExist) {
		return &fs.PathError{Op: "remove", Path: name, Err: fs.ErrNotExist}
	}
	return err
}

func (j *junkStore) rename(from, to string) error {
	if err := os.Rename(j.file(from), j.file(to)); errors.Is(err, fs.ErrNotExist) {
		return &fs.PathError{Op: "rename", Path: from, Err: fs.ErrNotExist}
	} else {
		return err
	}
}

// prune drops expired files, at most hourly.
func (j *junkStore) prune() {
	j.mu.Lock()
	if time.Since(j.lastPrune) < time.Hour {
		j.mu.Unlock()
		return
	}
	j.lastPrune = time.Now()
	j.mu.Unlock()
	des, _ := os.ReadDir(j.dir)
	for _, de := range des {
		if fi, err := de.Info(); err == nil && time.Since(fi.ModTime()) > junkTTL {
			_ = os.Remove(filepath.Join(j.dir, de.Name()))
		}
	}
}

type junkFile struct {
	*os.File
	j    *junkStore
	name string
}

func (f *junkFile) Readdir(int) ([]fs.FileInfo, error) { return nil, errors.New("not a directory") }

func (f *junkFile) Stat() (fs.FileInfo, error) {
	fi, err := f.File.Stat()
	if err != nil {
		return nil, err
	}
	return f.j.info(f.name, fi), nil
}
