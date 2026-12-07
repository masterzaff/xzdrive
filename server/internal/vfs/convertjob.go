package vfs

import (
	"context"
	"errors"
	"fmt"

	"xzdrive/internal/backend"
)

// ConvertMany encrypts or decrypts files in place: each path is a file or a
// folder (everything under it). Files already in the wanted state are left
// alone. With setPolicy, each folder also gets that policy, so new uploads
// there follow. Finished files are recorded in prog, so a retry resumes.
func (v *VFS) ConvertMany(ctx context.Context, paths []string, encrypt, setPolicy bool, prog Progress) error {
	type target struct {
		m     *Mount
		files []backend.Entry
	}
	var targets []target
	var n int
	var bytes int64
	for _, p := range paths {
		it, err := v.resolveItem(p)
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		e, err := it.m.B.Stat(ctx, it.rel)
		if errors.Is(err, backend.ErrNotFound) {
			// Deleted or moved since the job was made.
			if !prog.Done("path:" + p) {
				if err := prog.Skip(ctx, "path:"+p, p, SkipGone); err != nil {
					return err
				}
			}
			continue
		}
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		t := target{m: it.m}
		if e.IsDir {
			if setPolicy {
				if err := v.SetDirPolicy(ctx, p, &encrypt); err != nil {
					return err
				}
			}
			if _, t.files, err = walkTree(ctx, it.m, it.rel); err != nil {
				return err
			}
		} else {
			t.files = []backend.Entry{e}
		}
		for _, f := range t.files {
			n++
			bytes += f.Size
		}
		targets = append(targets, t)
	}
	prog.SetTotal(n, bytes)
	var failed fileFailures
	for _, t := range targets {
		for _, f := range t.files {
			if prog.Done(fileKey(t.m, f.Path)) {
				prog.Add(1, f.Size)
			}
		}
	}
	for _, t := range targets {
		for _, f := range t.files {
			if err := ctx.Err(); err != nil {
				return err
			}
			key := fileKey(t.m, f.Path)
			if prog.Done(key) {
				continue
			}
			p := join(t.m.Name, f.Path)
			prog.SetCurrent(p, f.Size)
			var read int64
			if _, err := v.convert(ctx, p, encrypt, func(n int64) {
				read += n
				prog.Add(0, n)
			}); err != nil {
				prog.Add(0, -read)
				if why := skipReason(ctx, t.m, f.Path, err); why != "" {
					if err := prog.Skip(ctx, key, p, why); err != nil {
						return err
					}
					prog.Add(1, f.Size)
					continue
				}
				if failed.add(p, err) {
					continue
				}
				return errors.Join(fmt.Errorf("%s: %w", p, err), failed.err())
			}
			if err := prog.MarkDone(ctx, key); err != nil {
				return err
			}
			// Files already in the wanted state aren't read at all.
			prog.Add(1, f.Size-read)
		}
	}
	prog.SetCurrent("", 0)
	return failed.err()
}
