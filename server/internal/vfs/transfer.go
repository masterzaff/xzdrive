package vfs

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"path"
	"sort"
	"strings"
	"sync"

	"xzdrive/internal/backend"
	"xzdrive/internal/xzcrypt"
)

// ErrVerify means a copy didn't read back as the original. The original is
// kept; trying again usually works.
var ErrVerify = errors.New("vfs: the copy does not match the original")

// TransferItem is one top-level file or folder to copy or move.
type TransferItem struct {
	From string `json:"from"`
	To   string `json:"to"`
	// Replace allows To to exist already: a file is overwritten, a folder is
	// merged into. Otherwise an existing To fails the item.
	Replace bool `json:"replace,omitempty"`
}

// Progress receives a transfer's progress and remembers finished pieces, so
// a retried transfer picks up where the last attempt stopped.
type Progress interface {
	SetTotal(items int, bytes int64)
	Add(items int, bytes int64)
	// SetCurrent names the file being worked on and its stored size ("": none).
	SetCurrent(p string, size int64)
	Done(key string) bool
	MarkDone(ctx context.Context, key string) error
	// Skip gives up on one piece for good, marking key done and listing
	// path with why ("gone" or "damaged").
	Skip(ctx context.Context, key, path, why string) error
}

// Why a file was skipped.
const (
	SkipGone    = "gone"
	SkipDamaged = "damaged"
)

// skipReason says whether err is about the file at rel alone and won't
// change by trying again: it's gone (checked, since a missing destination
// folder reads the same) or it can't be read.
func skipReason(ctx context.Context, m *Mount, rel string, err error) string {
	switch {
	case errors.Is(err, backend.ErrNotFound):
		if _, serr := m.B.Stat(ctx, rel); errors.Is(serr, backend.ErrNotFound) {
			return SkipGone
		}
	case errors.Is(err, xzcrypt.ErrCorrupt), errors.Is(err, xzcrypt.ErrBadSize), errors.Is(err, xzcrypt.ErrUnknownKEK):
		return SkipDamaged
	}
	return ""
}

// fileFailures collects files that failed in a way worth retrying but
// specific to them (a copy that didn't verify), so the rest go on.
type fileFailures []error

// maxFileFailures stops an attempt that fails file after file: the cause
// is probably not the files.
const maxFileFailures = 20

// add records err for file p if it is about that file; it reports false
// for errors that should stop the attempt.
func (f *fileFailures) add(p string, err error) bool {
	if !errors.Is(err, ErrVerify) || len(*f) >= maxFileFailures {
		return false
	}
	*f = append(*f, fmt.Errorf("%s: %w", p, err))
	return true
}

func (f fileFailures) err() error {
	if len(f) == 0 {
		return nil
	}
	return fmt.Errorf("%d files failed and will be tried again: %w", len(f), errors.Join(f...))
}

type transferMount struct {
	m   *Mount
	rel string
}

func (v *VFS) resolveItem(p string) (transferMount, error) {
	m, rel, err := v.resolve(p)
	if err != nil {
		return transferMount{}, err
	}
	if m == nil || rel == "" {
		return transferMount{}, ErrIsRoot
	}
	return transferMount{m, rel}, nil
}

// under reports whether p is root or inside it.
func under(p, root string) bool { return p == root || strings.HasPrefix(p, root+"/") }

type plannedItem struct {
	i        int
	src, dst transferMount
	isDir    bool
	dirs     []string        // folders under src (relative to the mount), parents first
	files    []backend.Entry // files under src, or src itself
	skip     bool            // already finished by an earlier attempt
}

// Transfer copies items, or moves them (move: each file is deleted from its
// source once its copy is verified). Within one mount a move is a rename.
// Files keep their encryption state and the raw bytes are copied as stored,
// so encrypted files never need the key. Folder encryption policies are
// copied with their folders.
func (v *VFS) Transfer(ctx context.Context, items []TransferItem, move bool, prog Progress) error {
	var plan []plannedItem
	var totalItems int
	var totalBytes int64
	for i, it := range items {
		pi, err := v.planItem(ctx, i, it, move, prog)
		if err != nil {
			return fmt.Errorf("%s: %w", it.From, err)
		}
		plan = append(plan, pi)
		for _, f := range pi.files {
			totalItems++
			totalBytes += f.Size
		}
	}
	prog.SetTotal(totalItems, totalBytes)
	for _, pi := range plan {
		for _, f := range pi.files {
			if prog.Done(fileKey(pi.src.m, f.Path)) || pi.skip {
				prog.Add(1, f.Size)
			}
		}
	}
	var failed fileFailures
	for _, pi := range plan {
		if pi.skip {
			continue
		}
		n := len(failed)
		if err := v.runItem(ctx, pi, move, prog, &failed); err != nil {
			return errors.Join(err, failed.err())
		}
		if len(failed) > n {
			continue // not finished: the next attempt redoes its failed files
		}
		if err := prog.MarkDone(ctx, itemKey(pi.i)); err != nil {
			return err
		}
	}
	prog.SetCurrent("", 0)
	return failed.err()
}

func itemKey(i int) string                { return fmt.Sprintf("item:%d", i) }
func claimKey(i int) string               { return fmt.Sprintf("claim:%d", i) }
func fileKey(m *Mount, rel string) string { return "file:" + join(m.Name, rel) }

func (v *VFS) planItem(ctx context.Context, i int, it TransferItem, move bool, prog Progress) (plannedItem, error) {
	pi := plannedItem{i: i}
	var err error
	if pi.src, err = v.resolveItem(it.From); err != nil {
		return pi, err
	}
	if pi.dst, err = v.resolveItem(it.To); err != nil {
		return pi, err
	}
	if backend.IsTemp(path.Base(pi.dst.rel)) {
		return pi, ErrBadPath
	}
	if pi.src.m == pi.dst.m && under(pi.dst.rel, pi.src.rel) {
		if pi.dst.rel == pi.src.rel {
			return pi, fmt.Errorf("%w: source and destination are the same", ErrBadPath)
		}
		return pi, fmt.Errorf("%w: can't put a folder inside itself", ErrBadPath)
	}
	if prog.Done(itemKey(i)) {
		pi.skip = true
		return pi, nil
	}
	src, err := pi.src.m.B.Stat(ctx, pi.src.rel)
	if errors.Is(err, backend.ErrNotFound) && move && prog.Done(claimKey(i)) {
		// An earlier attempt moved everything but stopped before noting it.
		pi.skip = true
		return pi, nil
	}
	if errors.Is(err, backend.ErrNotFound) {
		// Deleted or moved since the job was made: nothing to do for it.
		pi.skip = true
		return pi, prog.Skip(ctx, itemKey(i), it.From, SkipGone)
	}
	if err != nil {
		return pi, err
	}
	pi.isDir = src.IsDir
	if !prog.Done(claimKey(i)) {
		// The target must be free unless the user chose to replace it. This
		// is checked once: later attempts find their own partial copy there.
		if _, err := pi.dst.m.B.Stat(ctx, pi.dst.rel); err == nil && !it.Replace {
			return pi, fmt.Errorf("%w: %s", backend.ErrExists, it.To)
		} else if err != nil && !errors.Is(err, backend.ErrNotFound) {
			return pi, err
		}
		if err := prog.MarkDone(ctx, claimKey(i)); err != nil {
			return pi, err
		}
	}
	if pi.src.m == pi.dst.m && move {
		return pi, nil // a rename; nothing to walk
	}
	if !src.IsDir {
		pi.files = []backend.Entry{src}
		return pi, nil
	}
	pi.dirs, pi.files, err = walkTree(ctx, pi.src.m, pi.src.rel)
	return pi, err
}

// walkTree lists the folders and files under rel (rel excluded), folders
// sorted parents first.
func walkTree(ctx context.Context, m *Mount, rel string) ([]string, []backend.Entry, error) {
	var (
		mu    sync.Mutex
		dirs  []string
		files []backend.Entry
		errs  []error
		wg    sync.WaitGroup
		sem   = make(chan struct{}, indexWorkers)
		visit func(dir string)
	)
	visit = func(dir string) {
		defer wg.Done()
		sem <- struct{}{}
		es, err := m.B.List(ctx, dir)
		<-sem
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			errs = append(errs, fmt.Errorf("listing %q: %w", dir, err))
			return
		}
		for _, e := range es {
			switch {
			case backend.IsTemp(e.Name):
			case e.IsDir:
				dirs = append(dirs, e.Path)
				wg.Add(1)
				go visit(e.Path)
			default:
				files = append(files, e)
			}
		}
	}
	wg.Add(1)
	go visit(rel)
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, nil, err
	}
	sort.Strings(dirs)
	sort.Slice(files, func(a, b int) bool { return files[a].Path < files[b].Path })
	return dirs, files, nil
}

// rebase maps a path under src.rel to the same place under dst.rel.
func rebase(p string, src, dst transferMount) string {
	return dst.rel + strings.TrimPrefix(p, src.rel)
}

func (v *VFS) runItem(ctx context.Context, pi plannedItem, move bool, prog Progress, failed *fileFailures) error {
	if pi.src.m == pi.dst.m && move {
		prog.SetCurrent(join(pi.src.m.Name, pi.src.rel), 0)
		return v.Move(ctx, join(pi.src.m.Name, pi.src.rel), join(pi.dst.m.Name, pi.dst.rel))
	}
	if pi.isDir {
		if err := v.copyFolders(ctx, pi); err != nil {
			return err
		}
	}
	for _, f := range pi.files {
		if err := ctx.Err(); err != nil {
			return err
		}
		key := fileKey(pi.src.m, f.Path)
		if prog.Done(key) {
			continue
		}
		prog.SetCurrent(join(pi.src.m.Name, f.Path), f.Size)
		to := pi.dst.rel
		if pi.isDir {
			to = rebase(f.Path, pi.src, pi.dst)
		}
		if err := v.copyFile(ctx, pi.src.m, f, pi.dst.m, to, prog); err != nil {
			p := join(pi.src.m.Name, f.Path)
			if why := skipReason(ctx, pi.src.m, f.Path, err); why != "" {
				if err := prog.Skip(ctx, key, p, why); err != nil {
					return err
				}
				prog.Add(1, f.Size)
				continue
			}
			if failed.add(p, err) {
				continue
			}
			return err
		}
		if move {
			if err := v.deleteIn(ctx, pi.src.m, f.Path); err != nil {
				return err
			}
		}
		if err := prog.MarkDone(ctx, key); err != nil {
			return err
		}
		prog.Add(1, 0)
	}
	if move && pi.isDir && len(*failed) == 0 {
		return v.removeEmptyDirs(ctx, pi.src.m, append([]string{pi.src.rel}, pi.dirs...))
	}
	return nil
}

// copyFolders creates the destination folders and copies their policies.
func (v *VFS) copyFolders(ctx context.Context, pi plannedItem) error {
	src := append([]string{pi.src.rel}, pi.dirs...)
	for _, d := range src {
		to := rebase(d, pi.src, pi.dst)
		if err := pi.dst.m.B.Mkdir(ctx, to); err != nil {
			return err
		}
		v.indexAdd(ctx, pi.dst.m, to, true)
	}
	pols, err := v.st.DirPolicies(ctx, pi.src.m.ID, src)
	if err != nil {
		return err
	}
	for d, enc := range pols {
		if err := v.st.SetDirPolicy(ctx, pi.dst.m.ID, rebase(d, pi.src, pi.dst), &enc); err != nil {
			return err
		}
	}
	return nil
}

// removeEmptyDirs deletes the moved folders, deepest first, if nothing new
// appeared in them meanwhile.
func (v *VFS) removeEmptyDirs(ctx context.Context, m *Mount, dirs []string) error {
	sort.Sort(sort.Reverse(sort.StringSlice(dirs)))
	for _, d := range dirs {
		es, err := m.B.List(ctx, d)
		if errors.Is(err, backend.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if len(es) > 0 {
			continue
		}
		if err := v.deleteIn(ctx, m, d); err != nil && !errors.Is(err, backend.ErrNotFound) {
			return err
		}
	}
	return nil
}

func (v *VFS) deleteIn(ctx context.Context, m *Mount, rel string) error {
	return v.Delete(ctx, join(m.Name, rel))
}

// copyFile copies one stored file as is (ciphertext stays ciphertext) and
// records what's known about it at the destination.
func (v *VFS) copyFile(ctx context.Context, ms *Mount, src backend.Entry, md *Mount, to string, prog Progress) error {
	cached, err := v.st.GetFiles(ctx, ms.ID, []string{src.Path})
	if err != nil {
		return err
	}
	fi, err := v.sniff(ctx, ms, src, cached)
	if err != nil {
		return err
	}
	var be backend.Entry
	copied := false
	if ms == md {
		if cp, ok := md.B.(backend.Copier); ok {
			be, err = cp.Copy(ctx, src.Path, to)
			switch {
			case err == nil:
				copied = true
				prog.Add(0, src.Size)
			case !errors.Is(err, backend.ErrUnsupported):
				return err
			}
		}
	}
	if !copied {
		if be, err = streamCopy(ctx, ms, src, md, to, prog); err != nil {
			return err
		}
	}
	fi.Version = be.Version
	if err := v.st.PutFile(ctx, md.ID, to, fi); err != nil {
		return err
	}
	v.indexAdd(ctx, md, to, false)
	return nil
}

// countingReader reports bytes read.
type countingReader struct {
	r   io.Reader
	n   int64
	add func(int64)
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	if n > 0 {
		c.add(int64(n))
	}
	return n, err
}

// streamCopy reads the file from one backend and writes it to another,
// hashing on the way, then checks the hashes either side reports.
func streamCopy(ctx context.Context, ms *Mount, src backend.Entry, md *Mount, to string, prog Progress) (backend.Entry, error) {
	rc, err := ms.B.Open(ctx, src.Path, 0, -1)
	if err != nil {
		return backend.Entry{}, err
	}
	defer rc.Close()
	sums := map[string]hash.Hash{"md5": md5.New(), "sha1": sha1.New(), "sha256": sha256.New()}
	ws := make([]io.Writer, 0, len(sums))
	for _, h := range sums {
		ws = append(ws, h)
	}
	cr := &countingReader{r: io.TeeReader(rc, io.MultiWriter(ws...)), add: func(n int64) { prog.Add(0, n) }}
	be, err := md.B.Put(ctx, to, &exactReader{r: cr, left: src.Size}, src.Size, src.ModTime)
	if err != nil {
		prog.Add(0, -cr.n)
		return backend.Entry{}, err
	}
	// Versions are "<hash>:<hex>" when the provider has hashes.
	for _, v := range []string{be.Version, src.Version} {
		algo, want, ok := strings.Cut(v, ":")
		if h := sums[algo]; ok && h != nil && !strings.EqualFold(hexSum(h), want) {
			prog.Add(0, -cr.n)
			return backend.Entry{}, fmt.Errorf("%w: %s (%s)", ErrVerify, to, algo)
		}
	}
	return be, nil
}
