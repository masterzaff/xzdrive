// Package backend defines xzdrive's storage interface. Paths are slash-separated
// and relative to the mount root, without a leading slash ("" is the root).
// Backends store raw bytes; encryption happens above this layer.
package backend

import (
	"context"
	"errors"
	"io"
	"time"
)

var (
	ErrNotFound = errors.New("backend: not found")
	ErrIsDir    = errors.New("backend: is a directory")
	ErrNotDir   = errors.New("backend: not a directory")
	ErrExists   = errors.New("backend: already exists")
	// ErrChanged is returned by Replace when the object no longer matches the
	// expected version (it was modified elsewhere).
	ErrChanged = errors.New("backend: object changed since it was read")
)

// Entry describes a stored object or directory.
type Entry struct {
	Path    string // relative to the mount root
	Name    string
	IsDir   bool
	Size    int64 // stored (raw) size; -1 if unknown
	ModTime time.Time
	// Version is an opaque token that changes when the content changes
	// (a hash when the backend has one, otherwise size+modtime).
	Version string
}

// Backend is a storage provider attached as a mount.
type Backend interface {
	// List returns the direct children of dir.
	List(ctx context.Context, dir string) ([]Entry, error)
	// Stat returns the entry at p.
	Stat(ctx context.Context, p string) (Entry, error)
	// Open reads raw bytes [off, off+length). length < 0 reads to the end.
	Open(ctx context.Context, p string, off, length int64) (io.ReadCloser, error)
	// Put creates or overwrites p with size bytes from r. Parent directories
	// are created as needed.
	Put(ctx context.Context, p string, r io.Reader, size int64, modTime time.Time) (Entry, error)
	// Replace overwrites an existing object as atomically as the backend
	// allows, failing with ErrChanged if its current Version != ifVersion.
	// Readers never observe a partially written object where the backend
	// supports server-side moves.
	Replace(ctx context.Context, p string, r io.Reader, size int64, modTime time.Time, ifVersion string) (Entry, error)
	// Delete removes a file, or a directory and everything in it.
	Delete(ctx context.Context, p string) error
	// Move renames a file or directory within this backend, overwriting a
	// destination file.
	Move(ctx context.Context, from, to string) error
	// Mkdir creates dir and its parents. It is not an error if it exists.
	Mkdir(ctx context.Context, dir string) error
}

// Usage is a drive's space in bytes; a field is nil when the provider
// doesn't say (e.g. Total for an unlimited account).
type Usage struct {
	Total *int64
	Used  *int64
	Free  *int64
}

// Abouter is implemented by backends that can report their space.
type Abouter interface {
	About(ctx context.Context) (Usage, error)
}
