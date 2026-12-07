package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"xzdrive/internal/keys"
	"xzdrive/internal/store"
	"xzdrive/internal/xzcrypt"
)

// RestoreOptions configures Restore.
type RestoreOptions struct {
	// DataDir and KeyDir are the server's (XZD_DATA_DIR, XZD_KEY_DIR).
	DataDir, KeyDir string
	// DBPath is the database file (default: xzdrive.sqlite in DataDir).
	DBPath     string
	Passphrase []byte
	// Kit, if set, is a newer recovery kit to open the backup with: the
	// master key never changes, so a kit from after a passphrase change
	// works with the new passphrase. It also becomes the restored kit.
	Kit string
	// Force replaces an existing database, keeping it (and server.key)
	// aside as *.before-restore-<time>.
	Force bool
}

// ErrExists means the data directory already holds a database.
var ErrExists = errors.New("backup: a database already exists here; restore with --force to replace it (it is kept aside)")

// Unpacked is a decrypted, checked backup in a temporary folder.
type Unpacked struct {
	Dir      string
	DBPath   string // the database, with the passphrase-sealed key up to date
	KeyPath  string // server.key
	Manifest Manifest
	KEK      *xzcrypt.KEK
}

// Cleanup deletes the temporary folder.
func (u *Unpacked) Cleanup() { _ = os.RemoveAll(u.Dir) }

// Unpack opens a backup with the passphrase (or with kit, a newer recovery
// kit, and its passphrase), decrypts it into a new folder under tmpParent
// and checks the database. With kit, the database gets kit's sealed key, so
// the current passphrase unlocks it.
func Unpack(ctx context.Context, r io.Reader, passphrase []byte, kit, tmpParent string) (*Unpacked, error) {
	saved, err := ReadKit(r)
	if err != nil {
		return nil, err
	}
	if kit == "" {
		kit = saved
	}
	kek, sealed, err := keys.OpenKit(kit, passphrase)
	if err != nil {
		return nil, fmt.Errorf("backup: can't open the master key (wrong passphrase?): %w", err)
	}
	if err := os.MkdirAll(tmpParent, 0o700); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(tmpParent, ".restore-*")
	if err != nil {
		return nil, err
	}
	u := &Unpacked{Dir: dir, DBPath: filepath.Join(dir, FileDB), KeyPath: filepath.Join(dir, FileKey), KEK: kek}
	ok := false
	defer func() {
		if !ok {
			u.Cleanup()
		}
	}()
	if u.Manifest, err = Extract(r, kek, dir); err != nil {
		return nil, err
	}
	if err := store.IntegrityCheck(ctx, u.DBPath); err != nil {
		return nil, err
	}
	if kit != saved {
		st, err := store.Open(u.DBPath)
		if err != nil {
			return nil, err
		}
		err = st.SetMeta(ctx, keys.MetaPassphrase, sealed)
		if err = errors.Join(err, st.Close()); err != nil {
			return nil, err
		}
	}
	for _, p := range []string{u.DBPath + "-wal", u.DBPath + "-shm"} {
		_ = os.Remove(p)
	}
	ok = true
	return u, nil
}

// Restore puts a backup in place of a stopped server's state. Saved
// listings are dropped; the search index rebuilds on start.
func Restore(ctx context.Context, file string, o RestoreOptions) (Manifest, error) {
	var m Manifest
	dbPath := o.DBPath
	if dbPath == "" {
		dbPath = filepath.Join(o.DataDir, "xzdrive.sqlite")
	}
	keyPath := filepath.Join(o.KeyDir, keys.ServerKeyFile)
	if _, err := os.Stat(dbPath); err == nil && !o.Force {
		return m, ErrExists
	}
	f, err := os.Open(file)
	if err != nil {
		return m, err
	}
	defer f.Close()
	u, err := Unpack(ctx, f, o.Passphrase, o.Kit, o.DataDir)
	if err != nil {
		return m, err
	}
	defer u.Cleanup()
	m = u.Manifest

	// Keep what was there aside, then move the restored files in.
	stamp := ".before-restore-" + time.Now().UTC().Format("20060102T150405Z")
	for _, p := range []string{dbPath, dbPath + "-wal", dbPath + "-shm", keyPath} {
		if err := os.Rename(p, p+stamp); err != nil && !errors.Is(err, os.ErrNotExist) {
			return m, err
		}
	}
	if err := os.Rename(u.DBPath, dbPath); err != nil {
		return m, err
	}
	if err := os.MkdirAll(o.KeyDir, 0o700); err != nil {
		return m, err
	}
	if err := moveFile(u.KeyPath, keyPath); err != nil {
		return m, err
	}
	_ = os.RemoveAll(filepath.Join(o.DataDir, "listings"))
	return m, nil
}

// moveFile renames, falling back to copy-and-delete across filesystems
// (the key folder may be on another one).
func moveFile(from, to string) error {
	if err := os.Rename(from, to); err == nil {
		return nil
	}
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Remove(from)
}
