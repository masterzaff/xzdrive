package backend

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"path"

	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/operations"
)

// Copier is implemented by backends that copy a file within themselves,
// server side where the provider allows it.
type Copier interface {
	// Copy copies the file at from to to, replacing a file already there.
	Copy(ctx context.Context, from, to string) (Entry, error)
}

var _ Copier = (*Rclone)(nil)

// Copy uses the provider's own copy when it has one (Drive does), otherwise
// rclone streams the bytes through this process. Either way rclone checks
// size and hash. Over an existing file it copies next to it first, then
// moves over it, so the old file stays whole if the copy fails (and Drive
// doesn't end up with two files of the same name).
func (r *Rclone) Copy(ctx context.Context, from, to string) (Entry, error) {
	from, to = clean(from), clean(to)
	if from == "" || to == "" {
		return Entry{}, ErrIsDir
	}
	src, err := r.f.NewObject(ctx, from)
	if err != nil {
		return Entry{}, mapErr(err)
	}
	if dir := path.Dir(to); dir != "." {
		if err := r.f.Mkdir(ctx, dir); err != nil {
			return Entry{}, mapErr(err)
		}
	}
	_, err = r.f.NewObject(ctx, to)
	switch {
	case errors.Is(err, fs.ErrorObjectNotFound):
		o, err := operations.Copy(ctx, r.f, nil, to, src)
		if err != nil {
			return Entry{}, mapErr(err)
		}
		return r.objEntry(ctx, o), nil
	case err != nil:
		return Entry{}, mapErr(err)
	}
	var rnd [8]byte
	_, _ = rand.Read(rnd[:])
	tmp := path.Join(path.Dir(to), tempPrefix+hex.EncodeToString(rnd[:]))
	if _, err := operations.Copy(ctx, r.f, nil, tmp, src); err != nil {
		r.removeQuiet(ctx, tmp)
		return Entry{}, mapErr(err)
	}
	if err := r.Move(ctx, tmp, to); err != nil {
		r.removeQuiet(ctx, tmp)
		return Entry{}, err
	}
	return r.Stat(ctx, to)
}

var _ Copier = (*Cached)(nil)

func (c *Cached) Copy(ctx context.Context, from, to string) (Entry, error) {
	cp, ok := c.b.(Copier)
	if !ok {
		return Entry{}, ErrUnsupported
	}
	e, err := cp.Copy(ctx, from, to)
	c.wrote(to, e, err)
	return e, err
}
