package vfs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"xzdrive/internal/backend"
	"xzdrive/internal/store"
)

// TrashDir is the hidden folder at each mount's root that holds deleted
// items, one subfolder per item: ".xzd-trash/<id>/<original name>". It's
// invisible through the VFS. Detaching a mount forgets its trash records;
// the folder stays on the provider.
const TrashDir = ".xzd-trash"

func inTrash(rel string) bool { return rel == TrashDir || strings.HasPrefix(rel, TrashDir+"/") }

// TrashItem is the API view of a deleted item.
type TrashItem struct {
	ID        string    `json:"id"`
	Path      string    `json:"path"` // where it was: "/mount/a/b.png"
	Name      string    `json:"name"`
	IsDir     bool      `json:"isDir"`
	Size      int64     `json:"size"`
	Encrypted bool      `json:"encrypted"`
	DeletedAt time.Time `json:"deletedAt"`
	// Available is false while the item's mount can't be reached.
	Available bool `json:"available"`
}

func (v *VFS) mountByID(id int64) *Mount {
	v.mu.RLock()
	defer v.mu.RUnlock()
	for _, m := range v.mounts {
		if m.ID == id {
			return m
		}
	}
	return nil
}

func trashItemDir(id string) string { return TrashDir + "/" + id }

func trashedPath(t store.TrashItem) string { return trashItemDir(t.ID) + "/" + path.Base(t.OrigPath) }

func toTrashItem(m *Mount, t store.TrashItem) TrashItem {
	return TrashItem{
		ID: t.ID, Path: join(m.Name, t.OrigPath), Name: path.Base(t.OrigPath), IsDir: t.IsDir,
		Size: t.Size, Encrypted: t.Encrypted, DeletedAt: t.DeletedAt, Available: m.Err == nil,
	}
}

// Trash moves a file or folder into its mount's trash.
func (v *VFS) Trash(ctx context.Context, p string) (TrashItem, error) {
	m, rel, err := v.resolve(p)
	if err != nil {
		return TrashItem{}, err
	}
	if m == nil || rel == "" {
		return TrashItem{}, ErrIsRoot
	}
	e, err := v.Stat(ctx, p)
	if err != nil {
		return TrashItem{}, err
	}
	var rnd [12]byte
	_, _ = rand.Read(rnd[:])
	t := store.TrashItem{
		ID: hex.EncodeToString(rnd[:]), MountID: m.ID, OrigPath: rel, IsDir: e.IsDir,
		Size: e.Size, Encrypted: e.Encrypted, DeletedAt: time.Now(),
	}
	dst := trashedPath(t)
	if err := m.B.Move(ctx, rel, dst); err != nil {
		return TrashItem{}, fmt.Errorf("vfs: moving to trash: %w", err)
	}
	if err := v.st.AddTrash(ctx, t); err != nil {
		if berr := m.B.Move(ctx, dst, rel); berr != nil {
			err = errors.Join(err, berr)
		}
		return TrashItem{}, err
	}
	v.indexDelete(ctx, m, rel)
	// Policies travel with the folder so a restore brings them back.
	if err := v.st.DeleteFiles(ctx, m.ID, rel); err != nil {
		return TrashItem{}, err
	}
	if err := v.st.MoveDirPolicies(ctx, m.ID, rel, dst); err != nil {
		return TrashItem{}, err
	}
	return toTrashItem(m, t), nil
}

// ListTrash returns all trashed items, newest first.
func (v *VFS) ListTrash(ctx context.Context) ([]TrashItem, error) {
	ts, err := v.st.ListTrash(ctx, time.Time{})
	if err != nil {
		return nil, err
	}
	out := []TrashItem{}
	for _, t := range ts {
		if m := v.mountByID(t.MountID); m != nil {
			out = append(out, toTrashItem(m, t))
		}
	}
	return out, nil
}

func (v *VFS) trashed(ctx context.Context, id string) (*Mount, store.TrashItem, error) {
	t, err := v.st.GetTrash(ctx, id)
	if err != nil {
		return nil, t, err
	}
	m := v.mountByID(t.MountID)
	if m == nil {
		return nil, t, fmt.Errorf("%w: trash item %s", ErrNotFound, id)
	}
	if m.Err != nil {
		return nil, t, fmt.Errorf("vfs: mount %q is unavailable: %w", m.Name, m.Err)
	}
	return m, t, nil
}

// RestoreTrash puts an item back where it was. It fails with
// backend.ErrExists if something now occupies that path.
func (v *VFS) RestoreTrash(ctx context.Context, id string) (Entry, error) {
	m, t, err := v.trashed(ctx, id)
	if err != nil {
		return Entry{}, err
	}
	if _, err := m.B.Stat(ctx, t.OrigPath); err == nil {
		return Entry{}, fmt.Errorf("%w: something named %q is already at %s", backend.ErrExists, path.Base(t.OrigPath), join(m.Name, path.Dir(t.OrigPath)))
	} else if !errors.Is(err, backend.ErrNotFound) {
		return Entry{}, err
	}
	src := trashedPath(t)
	if err := m.B.Move(ctx, src, t.OrigPath); err != nil {
		return Entry{}, err
	}
	_ = m.B.Delete(ctx, trashItemDir(t.ID)) // now empty
	if err := v.st.DeleteTrash(ctx, id); err != nil {
		return Entry{}, err
	}
	if err := v.st.DeleteFiles(ctx, m.ID, src); err != nil {
		return Entry{}, err
	}
	if err := v.st.MoveDirPolicies(ctx, m.ID, src, t.OrigPath); err != nil {
		return Entry{}, err
	}
	v.indexTree(ctx, m, t.OrigPath, t.IsDir)
	return v.Stat(ctx, join(m.Name, t.OrigPath))
}

// PurgeTrash deletes an item for good. (Providers with their own trash,
// like Google Drive, may still keep a copy there.)
func (v *VFS) PurgeTrash(ctx context.Context, id string) error {
	m, t, err := v.trashed(ctx, id)
	if err != nil {
		return err
	}
	dir := trashItemDir(t.ID)
	if err := m.B.Delete(ctx, dir); err != nil && !errors.Is(err, backend.ErrNotFound) {
		return err
	}
	if err := v.st.DeleteFiles(ctx, m.ID, dir); err != nil {
		return err
	}
	if err := v.st.DeleteDirPolicies(ctx, m.ID, dir); err != nil {
		return err
	}
	return v.st.DeleteTrash(ctx, id)
}

// EmptyTrash purges items deleted before cutoff (zero: all). Items on
// unavailable mounts are skipped. It returns how many were purged.
func (v *VFS) EmptyTrash(ctx context.Context, before time.Time) (int, error) {
	ts, err := v.st.ListTrash(ctx, before)
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for _, t := range ts {
		if m := v.mountByID(t.MountID); m == nil || m.Err != nil {
			continue
		}
		if err := v.PurgeTrash(ctx, t.ID); err != nil {
			errs = append(errs, err)
			continue
		}
		n++
	}
	return n, errors.Join(errs...)
}
