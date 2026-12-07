package backup

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"

	"xzdrive/internal/vfs"
)

// target is a place backups are written to.
type target interface {
	// put writes size bytes of src as name, appearing only once complete.
	put(ctx context.Context, name string, src io.ReaderAt, size int64) error
	list(ctx context.Context) ([]string, error)
	remove(ctx context.Context, name string) error
	open(ctx context.Context, name string) (io.ReadCloser, error)
}

func (s *Service) target(t string) target {
	if t == ServerTarget {
		return dirTarget(s.serverDir)
	}
	return driveTarget{v: s.vfs, dir: t}
}

// dirTarget is a folder on the server.
type dirTarget string

func (d dirTarget) put(_ context.Context, name string, src io.ReaderAt, size int64) (err error) {
	if err := os.MkdirAll(string(d), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(string(d), "."+name+".*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(f.Name())
		}
	}()
	_, err = io.Copy(f, io.NewSectionReader(src, 0, size))
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(string(d), name))
}

func (d dirTarget) list(context.Context) ([]string, error) {
	es, err := os.ReadDir(string(d))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range es {
		if e.Type().IsRegular() {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

func (d dirTarget) remove(_ context.Context, name string) error {
	return os.Remove(filepath.Join(string(d), name))
}

func (d dirTarget) open(_ context.Context, name string) (io.ReadCloser, error) {
	return os.Open(filepath.Join(string(d), name))
}

// driveTarget is a folder on a drive. Backups are stored as they are (they
// are encrypted already), never with the drive's encryption on top.
type driveTarget struct {
	v   *vfs.VFS
	dir string
}

func (d driveTarget) put(ctx context.Context, name string, src io.ReaderAt, size int64) error {
	tmp := path.Join(d.dir, "."+name+".partial")
	off := false
	if _, err := d.v.Put(ctx, tmp, io.NewSectionReader(src, 0, size), size, vfs.PutOptions{Encrypt: &off}); err != nil {
		return err
	}
	if err := d.v.Move(ctx, tmp, path.Join(d.dir, name)); err != nil {
		_ = d.v.Delete(context.WithoutCancel(ctx), tmp)
		return err
	}
	return nil
}

func (d driveTarget) list(ctx context.Context) ([]string, error) {
	es, err := d.v.List(ctx, d.dir)
	if errors.Is(err, vfs.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range es {
		if !e.IsDir {
			out = append(out, e.Name)
		}
	}
	return out, nil
}

func (d driveTarget) remove(ctx context.Context, name string) error {
	return d.v.Delete(ctx, path.Join(d.dir, name))
}

func (d driveTarget) open(ctx context.Context, name string) (io.ReadCloser, error) {
	rc, _, err := d.v.Open(ctx, path.Join(d.dir, name), 0, -1)
	return rc, err
}
