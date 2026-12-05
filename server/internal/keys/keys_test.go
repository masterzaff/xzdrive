package keys

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"xzdrive/internal/store"
	"xzdrive/internal/xzcrypt"
)

// Lowest parameters xzcrypt accepts, to keep tests fast.
var testArgon = xzcrypt.Argon2Params{Time: 1, MemKiB: 19 * 1024, Threads: 1}

func setup(t *testing.T) (*store.Store, string) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, filepath.Join(t.TempDir(), "keys")
}

func TestLifecycleWithAutoUnlock(t *testing.T) {
	ctx := context.Background()
	st, dir := setup(t)
	m, err := New(ctx, st, dir, testArgon)
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := m.State(ctx); s != StateUninitialized {
		t.Fatal(s)
	}
	if _, err := m.KEK(); !errors.Is(err, ErrLocked) {
		t.Fatal(err)
	}
	kit, err := m.Setup(ctx, []byte("pw"), true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Setup(ctx, []byte("pw"), true); !errors.Is(err, ErrAlreadySetUp) {
		t.Fatal(err)
	}
	k1, _ := m.KEK()

	// Files are owner-only.
	for _, f := range []string{serverKeyFile, kekKeyFile} {
		fi, err := os.Stat(filepath.Join(dir, f))
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v %v", f, fi.Mode(), err)
		}
	}

	// Restart: auto-unlocks with the same KEK.
	m2, err := New(ctx, st, dir, testArgon)
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := m2.State(ctx); s != StateUnlocked {
		t.Fatal("not auto-unlocked:", s)
	}
	if k2, _ := m2.KEK(); k2.ID != k1.ID {
		t.Fatal("different KEK after restart")
	}

	// Lock / wrong passphrase / unlock.
	m2.Lock()
	if s, _ := m2.State(ctx); s != StateLocked {
		t.Fatal(s)
	}
	if err := m2.Unlock(ctx, []byte("nope")); !errors.Is(err, xzcrypt.ErrWrongKey) {
		t.Fatal(err)
	}
	if err := m2.Unlock(ctx, []byte("pw")); err != nil {
		t.Fatal(err)
	}

	// Turning auto-unlock off removes the key file; restart stays locked.
	if err := m2.SetAutoUnlock(ctx, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, kekKeyFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("key file still present")
	}
	m3, _ := New(ctx, st, dir, testArgon)
	if s, _ := m3.State(ctx); s != StateLocked {
		t.Fatal("expected locked after disabling auto-unlock:", s)
	}

	// Recovery kit restores the same KEK into a brand-new database.
	st2, dir2 := setup(t)
	fresh, _ := New(ctx, st2, dir2, testArgon)
	if _, err := fresh.Restore(ctx, kit, []byte("wrong"), false); err == nil {
		t.Fatal("restore with wrong passphrase succeeded")
	}
	if _, err := fresh.Restore(ctx, "garbage", []byte("pw"), false); !errors.Is(err, ErrBadRecoveryKit) {
		t.Fatal(err)
	}
	if _, err := fresh.Restore(ctx, kit, []byte("pw"), false); err != nil {
		t.Fatal(err)
	}
	if k, _ := fresh.KEK(); k.ID != k1.ID {
		t.Fatal("restored a different KEK")
	}
}

func TestChangePassphrase(t *testing.T) {
	ctx := context.Background()
	st, dir := setup(t)
	m, _ := New(ctx, st, dir, testArgon)
	m.Setup(ctx, []byte("old"), false)
	if _, err := m.ChangePassphrase(ctx, []byte("bad"), []byte("new")); err == nil {
		t.Fatal("changed with wrong old passphrase")
	}
	if _, err := m.ChangePassphrase(ctx, []byte("old"), []byte("new")); err != nil {
		t.Fatal(err)
	}
	m.Lock()
	if err := m.Unlock(ctx, []byte("old")); err == nil {
		t.Fatal("old passphrase still works")
	}
	if err := m.Unlock(ctx, []byte("new")); err != nil {
		t.Fatal(err)
	}
}

func TestSecrets(t *testing.T) {
	ctx := context.Background()
	st, dir := setup(t)
	m, _ := New(ctx, st, dir, testArgon)
	blob, err := m.SealSecret([]byte("hunter2"), "mount:1")
	if err != nil {
		t.Fatal(err)
	}
	// Works while encryption is locked/uninitialized, and after restart.
	m2, _ := New(ctx, st, dir, testArgon)
	if got, err := m2.OpenSecret(blob, "mount:1"); err != nil || string(got) != "hunter2" {
		t.Fatal(got, err)
	}
	if _, err := m2.OpenSecret(blob, "mount:2"); err == nil {
		t.Fatal("blob opened under another context")
	}
}

func TestAutoUnlockMismatchFailsLoudly(t *testing.T) {
	ctx := context.Background()
	st, dir := setup(t)
	m, _ := New(ctx, st, dir, testArgon)
	m.Setup(ctx, []byte("pw"), true)
	os.WriteFile(filepath.Join(dir, kekKeyFile), make([]byte, xzcrypt.KeySize), 0o600)
	if _, err := New(ctx, st, dir, testArgon); err == nil {
		t.Fatal("mismatched key file was silently ignored")
	}
}
