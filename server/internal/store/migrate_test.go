package store

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func userVersion(t *testing.T, db *sql.DB) int {
	t.Helper()
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestMigrateFreshAndReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.sqlite")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if v := userVersion(t, s.db); v != SchemaVersion() {
		t.Fatalf("fresh database at v%d, want v%d", v, SchemaVersion())
	}
	s.Close()
	s, err = Open(path) // nothing to do the second time
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := os.Stat(path + ".before-v1"); !os.IsNotExist(err) {
		t.Fatalf("a fresh database shouldn't be copied: %v", err)
	}
}

// A database made before versioning (v0, tables already there) is adopted as v1.
func TestMigrateAdoptsUnversioned(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.sqlite")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(schemaV1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO meta (key, value) VALUES ('k', 'v')`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v := userVersion(t, s.db); v != SchemaVersion() {
		t.Fatalf("at v%d", v)
	}
	if got, err := s.GetMeta(context.Background(), "k"); err != nil || string(got) != "v" {
		t.Fatalf("data lost: %q %v", got, err)
	}
}

func TestMigrateUpgradeCopiesFirst(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.sqlite")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s.SetMeta(ctx, "k", []byte("v"))
	next := append(append([]string{}, migrations...), `ALTER TABLE meta ADD COLUMN note TEXT NOT NULL DEFAULT ''`)
	if err := migrate(ctx, s.db, path, next); err != nil {
		t.Fatal(err)
	}
	if v := userVersion(t, s.db); v != len(next) {
		t.Fatalf("at v%d, want v%d", v, len(next))
	}
	if _, err := s.db.Exec(`UPDATE meta SET note = 'x'`); err != nil {
		t.Fatalf("new column missing: %v", err)
	}
	if _, err := os.Stat(path + ".before-v2"); err != nil {
		t.Fatalf("no copy before upgrading: %v", err)
	}
	s.Close()
}

func TestMigrateFailureRollsBack(t *testing.T) {
	s := open(t)
	bad := append(append([]string{}, migrations...), `ALTER TABLE meta ADD COLUMN a TEXT; ALTER TABLE nope ADD COLUMN b TEXT`)
	if err := migrate(context.Background(), s.db, ":memory:", bad); err == nil {
		t.Fatal("expected an error")
	}
	if v := userVersion(t, s.db); v != len(migrations) {
		t.Fatalf("version moved to v%d", v)
	}
	if _, err := s.db.Exec(`SELECT a FROM meta`); err == nil {
		t.Fatal("half a migration was kept")
	}
}

func TestMigrateRefusesNewer(t *testing.T) {
	s := open(t)
	if _, err := s.db.Exec(`PRAGMA user_version = 99`); err != nil {
		t.Fatal(err)
	}
	err := migrate(context.Background(), s.db, ":memory:", migrations)
	if err == nil || !strings.Contains(err.Error(), "newer xzdrive") {
		t.Fatalf("got %v", err)
	}
}
