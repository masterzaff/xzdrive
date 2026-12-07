// Package backup makes and restores encrypted backups of xzdrive's own
// state: the database (minus what rebuilds itself) and the server secret
// that seals drive credentials. File contents live on the drives and are
// not part of it.
//
// A backup file (xzdrive-<UTC time>.backup.xzd) is:
//
//	magic   8   "XZDBAK" 0x00 0x01
//	kitLen  4   big-endian
//	kit         the recovery kit at backup time (the master key sealed by
//	            the passphrase, Argon2id), so the file can be opened with
//	            the passphrase alone
//	body        xzcrypt stream under the master key, holding a gzipped tar
//	            of manifest.json, xzdrive.sqlite and server.key
package backup

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"xzdrive/internal/xzcrypt"
)

var magic = [8]byte{'X', 'Z', 'D', 'B', 'A', 'K', 0, 1}

const (
	formatVersion = 1
	maxKitLen     = 4096

	fileManifest = "manifest.json"
	FileDB       = "xzdrive.sqlite"
	FileKey      = "server.key"
)

var ErrNotBackup = errors.New("backup: not an xzdrive backup file")

// Manifest describes a backup.
type Manifest struct {
	Format     int       `json:"format"`
	CreatedAt  time.Time `json:"createdAt"`
	AppVersion string    `json:"appVersion"`
	KEKID      string    `json:"kekId"`
}

// write produces a backup file on w from the database snapshot at dbPath.
func write(w io.Writer, kek *xzcrypt.KEK, kit string, m Manifest, dbPath string, serverKey []byte) error {
	if len(kit) > maxKitLen {
		return errors.New("backup: recovery kit too long")
	}
	hdr := make([]byte, 12, 12+len(kit))
	copy(hdr, magic[:])
	binary.BigEndian.PutUint32(hdr[8:], uint32(len(kit)))
	if _, err := w.Write(append(hdr, kit...)); err != nil {
		return err
	}
	ew, err := xzcrypt.NewWriter(w, kek)
	if err != nil {
		return err
	}
	zw := gzip.NewWriter(ew)
	tw := tar.NewWriter(zw)

	m.Format, m.KEKID = formatVersion, hex.EncodeToString(kek.ID[:])
	man, _ := json.MarshalIndent(m, "", "  ")
	add := func(name string, size int64, r io.Reader) error {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: size, ModTime: m.CreatedAt, Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		_, err := io.Copy(tw, r)
		return err
	}
	if err := add(fileManifest, int64(len(man)), bytes.NewReader(man)); err != nil {
		return err
	}
	f, err := os.Open(dbPath)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if err := add(FileDB, fi.Size(), f); err != nil {
		return err
	}
	if err := add(FileKey, int64(len(serverKey)), bytes.NewReader(serverKey)); err != nil {
		return err
	}
	return errors.Join(tw.Close(), zw.Close(), ew.Close())
}

// ReadKit reads a backup's header and returns the recovery kit it carries,
// leaving r at the encrypted body.
func ReadKit(r io.Reader) (string, error) {
	var hdr [12]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil || [8]byte(hdr[:8]) != magic {
		return "", ErrNotBackup
	}
	n := binary.BigEndian.Uint32(hdr[8:])
	if n > maxKitLen {
		return "", ErrNotBackup
	}
	kit := make([]byte, n)
	if _, err := io.ReadFull(r, kit); err != nil {
		return "", ErrNotBackup
	}
	return string(kit), nil
}

// Extract decrypts the body (after ReadKit) into dir, which must exist,
// writing FileDB and FileKey with mode 0600.
func Extract(r io.Reader, kek *xzcrypt.KEK, dir string) (Manifest, error) {
	var m Manifest
	zr, err := gzip.NewReader(bufio.NewReader(xzcrypt.NewStreamReader(r, kek)))
	if err != nil {
		return m, fmt.Errorf("backup: can't decrypt (wrong key, or damaged): %w", err)
	}
	tr := tar.NewReader(zr)
	seen := map[string]bool{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return m, fmt.Errorf("backup: damaged: %w", err)
		}
		switch h.Name {
		case fileManifest:
			if err := json.NewDecoder(io.LimitReader(tr, 1<<20)).Decode(&m); err != nil {
				return m, fmt.Errorf("backup: bad manifest: %w", err)
			}
			if m.Format != formatVersion {
				return m, fmt.Errorf("backup: format %d isn't supported by this version", m.Format)
			}
		case FileDB, FileKey:
			f, err := os.OpenFile(filepath.Join(dir, h.Name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				return m, err
			}
			_, err = io.Copy(f, tr)
			if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
				return m, err
			}
		default:
			continue
		}
		seen[h.Name] = true
	}
	// The stream must end cleanly: xzcrypt authenticates the last chunk.
	if _, err := io.Copy(io.Discard, zr); err != nil {
		return m, fmt.Errorf("backup: damaged: %w", err)
	}
	for _, n := range []string{fileManifest, FileDB, FileKey} {
		if !seen[n] {
			return m, fmt.Errorf("backup: %s missing", n)
		}
	}
	return m, nil
}
