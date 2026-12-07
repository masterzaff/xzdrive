// Package keys manages the master key (KEK) lifecycle and the server secret.
//
//   - The KEK is sealed by the passphrase (stored in the DB and given to the
//     user as the recovery kit) and, if auto-unlock is on, also by a wrap key
//     kept in a key file outside the DB.
//   - The server secret (server.key) seals backend credentials. It is separate
//     from the KEK so plain files stay browsable while encryption is locked.
package keys

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode"

	"xzdrive/internal/store"
	"xzdrive/internal/xzcrypt"
)

var (
	ErrLocked         = errors.New("keys: encryption is locked")
	ErrNotSetUp       = errors.New("keys: encryption has not been set up")
	ErrAlreadySetUp   = errors.New("keys: encryption is already set up")
	ErrBadRecoveryKit = errors.New("keys: not a valid recovery kit")
)

const (
	metaPassphrase = MetaPassphrase
	metaKeyFile    = MetaKeyFile

	serverKeyFile = "server.key"
	kekKeyFile    = "kek.key"

	recoveryPrefix = "xzdrive-recovery-v1:"
)

// Meta keys holding the sealed master key: by the passphrase, and by the
// auto-unlock key file.
const (
	MetaPassphrase = "kek.sealed.passphrase"
	MetaKeyFile    = "kek.sealed.keyfile"
	ServerKeyFile  = serverKeyFile
)

type State string

const (
	StateUninitialized State = "uninitialized"
	StateLocked        State = "locked"
	StateUnlocked      State = "unlocked"
)

type Manager struct {
	st     *store.Store
	keyDir string
	argon  xzcrypt.Argon2Params

	mu        sync.RWMutex
	kek       *xzcrypt.KEK // nil while locked
	serverKey []byte
}

// New loads or creates the server secret in keyDir and auto-unlocks if a
// key file is configured.
func New(ctx context.Context, st *store.Store, keyDir string, argon xzcrypt.Argon2Params) (*Manager, error) {
	if err := os.MkdirAll(keyDir, 0o700); err != nil {
		return nil, err
	}
	sk, err := loadOrCreateKey(filepath.Join(keyDir, serverKeyFile))
	if err != nil {
		return nil, err
	}
	m := &Manager{st: st, keyDir: keyDir, argon: argon, serverKey: sk}
	if err := m.tryAutoUnlock(ctx); err != nil {
		return nil, err
	}
	return m, nil
}

func loadOrCreateKey(p string) ([]byte, error) {
	k, err := os.ReadFile(p)
	if err == nil {
		if len(k) != xzcrypt.KeySize {
			return nil, fmt.Errorf("keys: %s has wrong length", p)
		}
		return k, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	k = make([]byte, xzcrypt.KeySize)
	if _, err := rand.Read(k); err != nil {
		return nil, err
	}
	return k, writeFileAtomic(p, k)
}

func writeFileAtomic(p string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(p), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p)
}

func (m *Manager) tryAutoUnlock(ctx context.Context) error {
	blob, err := m.st.GetMeta(ctx, metaKeyFile)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	wk, err := os.ReadFile(filepath.Join(m.keyDir, kekKeyFile))
	if err != nil {
		// Auto-unlock configured but key file missing: stay locked, the
		// passphrase still works.
		return nil
	}
	kek, err := xzcrypt.OpenKEKWithKey(blob, wk)
	if err != nil {
		return fmt.Errorf("keys: auto-unlock failed (key file doesn't match the database): %w", err)
	}
	m.setKEK(kek)
	return nil
}

func (m *Manager) setKEK(k *xzcrypt.KEK) {
	m.mu.Lock()
	m.kek = k
	m.mu.Unlock()
}

// State reports whether encryption is set up and unlocked.
func (m *Manager) State(ctx context.Context) (State, error) {
	m.mu.RLock()
	unlocked := m.kek != nil
	m.mu.RUnlock()
	if unlocked {
		return StateUnlocked, nil
	}
	_, err := m.st.GetMeta(ctx, metaPassphrase)
	if errors.Is(err, store.ErrNotFound) {
		return StateUninitialized, nil
	}
	if err != nil {
		return "", err
	}
	return StateLocked, nil
}

// AutoUnlock reports whether a key file unlocks encryption at startup.
func (m *Manager) AutoUnlock(ctx context.Context) (bool, error) {
	_, err := m.st.GetMeta(ctx, metaKeyFile)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// Setup creates the master key. It returns the recovery kit, which the user
// must keep: with the passphrase it restores access if the server is lost.
func (m *Manager) Setup(ctx context.Context, passphrase []byte, autoUnlock bool) (string, error) {
	if st, err := m.State(ctx); err != nil {
		return "", err
	} else if st != StateUninitialized {
		return "", ErrAlreadySetUp
	}
	kek, err := xzcrypt.NewKEK()
	if err != nil {
		return "", err
	}
	return m.install(ctx, kek, passphrase, autoUnlock)
}

// Restore installs a master key from a recovery kit (e.g. on a new server).
func (m *Manager) Restore(ctx context.Context, kit string, passphrase []byte, autoUnlock bool) (string, error) {
	if st, err := m.State(ctx); err != nil {
		return "", err
	} else if st != StateUninitialized {
		return "", ErrAlreadySetUp
	}
	blob, err := decodeKit(kit)
	if err != nil {
		return "", err
	}
	kek, err := xzcrypt.OpenKEKWithPassphrase(blob, passphrase)
	if err != nil {
		return "", err
	}
	return m.install(ctx, kek, passphrase, autoUnlock)
}

func (m *Manager) install(ctx context.Context, kek *xzcrypt.KEK, passphrase []byte, autoUnlock bool) (string, error) {
	sealed, err := xzcrypt.SealKEKWithPassphrase(kek, passphrase, m.argon)
	if err != nil {
		return "", err
	}
	if autoUnlock {
		if err := m.writeKeyFile(ctx, kek); err != nil {
			return "", err
		}
	}
	if err := m.st.SetMeta(ctx, metaPassphrase, sealed); err != nil {
		return "", err
	}
	m.setKEK(kek)
	return recoveryPrefix + base64.RawURLEncoding.EncodeToString(sealed), nil
}

func (m *Manager) writeKeyFile(ctx context.Context, kek *xzcrypt.KEK) error {
	wk := make([]byte, xzcrypt.KeySize)
	if _, err := rand.Read(wk); err != nil {
		return err
	}
	sealed, err := xzcrypt.SealKEKWithKey(kek, wk)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(m.keyDir, kekKeyFile), wk); err != nil {
		return err
	}
	return m.st.SetMeta(ctx, metaKeyFile, sealed)
}

// SetAutoUnlock turns the key file on or off. Requires the unlocked state.
func (m *Manager) SetAutoUnlock(ctx context.Context, on bool) error {
	m.mu.RLock()
	kek := m.kek
	m.mu.RUnlock()
	if kek == nil {
		return ErrLocked
	}
	if on {
		return m.writeKeyFile(ctx, kek)
	}
	if err := m.st.DeleteMeta(ctx, metaKeyFile); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(m.keyDir, kekKeyFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// OpenKit opens a recovery kit with its passphrase. It returns the master
// key and the sealed form kept in the database.
func OpenKit(kit string, passphrase []byte) (*xzcrypt.KEK, []byte, error) {
	blob, err := decodeKit(kit)
	if err != nil {
		return nil, nil, err
	}
	kek, err := xzcrypt.OpenKEKWithPassphrase(blob, passphrase)
	if err != nil {
		return nil, nil, err
	}
	return kek, blob, nil
}

// KeyDir is the folder holding server.key and, with auto-unlock, kek.key.
func (m *Manager) KeyDir() string { return m.keyDir }

// ServerKey returns a copy of the server secret, for backups.
func (m *Manager) ServerKey() []byte {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return slices.Clone(m.serverKey)
}

// ReplaceServerKey installs a server secret from a backup, on disk and in
// memory.
func (m *Manager) ReplaceServerKey(k []byte) error {
	if len(k) != xzcrypt.KeySize {
		return errors.New("keys: server secret has the wrong length")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := writeFileAtomic(filepath.Join(m.keyDir, serverKeyFile), k); err != nil {
		return err
	}
	m.serverKey = slices.Clone(k)
	return nil
}

// decodeKit reads a kit, also from the whole saved kit file (the kit is
// the word starting with the prefix).
func decodeKit(kit string) ([]byte, error) {
	i := strings.Index(kit, recoveryPrefix)
	if i < 0 {
		return nil, ErrBadRecoveryKit
	}
	kit = kit[i:]
	if j := strings.IndexFunc(kit, unicode.IsSpace); j >= 0 {
		kit = kit[:j]
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(kit, recoveryPrefix))
	if err != nil {
		return nil, ErrBadRecoveryKit
	}
	return b, nil
}

// Unlock opens the master key with the passphrase.
func (m *Manager) Unlock(ctx context.Context, passphrase []byte) error {
	blob, err := m.st.GetMeta(ctx, metaPassphrase)
	if errors.Is(err, store.ErrNotFound) {
		return ErrNotSetUp
	}
	if err != nil {
		return err
	}
	kek, err := xzcrypt.OpenKEKWithPassphrase(blob, passphrase)
	if err != nil {
		return err
	}
	m.setKEK(kek)
	return nil
}

// Lock forgets the master key until the next Unlock (or restart, with
// auto-unlock on).
func (m *Manager) Lock() { m.setKEK(nil) }

// RecoveryKit returns the current recovery kit again. Requires unlocked.
func (m *Manager) RecoveryKit(ctx context.Context) (string, error) {
	m.mu.RLock()
	unlocked := m.kek != nil
	m.mu.RUnlock()
	if !unlocked {
		return "", ErrLocked
	}
	blob, err := m.st.GetMeta(ctx, metaPassphrase)
	if err != nil {
		return "", err
	}
	return recoveryPrefix + base64.RawURLEncoding.EncodeToString(blob), nil
}

// ChangePassphrase re-seals the master key. Old recovery kits keep working
// with the old passphrase, so the caller should tell the user to replace theirs.
func (m *Manager) ChangePassphrase(ctx context.Context, oldPass, newPass []byte) (string, error) {
	blob, err := m.st.GetMeta(ctx, metaPassphrase)
	if err != nil {
		return "", err
	}
	kek, err := xzcrypt.OpenKEKWithPassphrase(blob, oldPass)
	if err != nil {
		return "", err
	}
	sealed, err := xzcrypt.SealKEKWithPassphrase(kek, newPass, m.argon)
	if err != nil {
		return "", err
	}
	if err := m.st.SetMeta(ctx, metaPassphrase, sealed); err != nil {
		return "", err
	}
	m.setKEK(kek)
	return recoveryPrefix + base64.RawURLEncoding.EncodeToString(sealed), nil
}

// KEK returns the current master key, or ErrLocked. The returned key also
// serves as a Keyring for decryption.
func (m *Manager) KEK() (*xzcrypt.KEK, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.kek == nil {
		return nil, ErrLocked
	}
	return m.kek, nil
}

// SealSecret seals a value (e.g. backend credentials) with the server secret.
func (m *Manager) SealSecret(plain []byte, context string) ([]byte, error) {
	return xzcrypt.SealBlob(m.ServerKey(), plain, []byte(context))
}

// MACKey derives a purpose-specific 32-byte key from the server secret
// (e.g. for signing download links).
func (m *Manager) MACKey(purpose string) []byte {
	h := hmac.New(sha256.New, m.ServerKey())
	h.Write([]byte("xzdrive mac key: " + purpose))
	return h.Sum(nil)
}

// OpenSecret reverses SealSecret.
func (m *Manager) OpenSecret(blob []byte, context string) ([]byte, error) {
	return xzcrypt.OpenBlob(m.ServerKey(), blob, []byte(context))
}
