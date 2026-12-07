// Package store is xzdrive's SQLite metadata store. Nothing in it is needed
// to decrypt files: encrypted files carry their wrapped DEK in their own
// header, so losing the database loses settings and caches, not data.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var ErrNotFound = errors.New("store: not found")

type Store struct{ db *sql.DB }

// migrations bring a database up to date, in order, each exactly once;
// PRAGMA user_version records how many have run. Never change one that has
// shipped: add a new one at the end (ALTER TABLE, CREATE INDEX, data fixes).
var migrations = []string{
	schemaV1,
}

// schemaV1 is the schema as of the first release (2026-12-07).
const schemaV1 = `
CREATE TABLE IF NOT EXISTS meta (
	key   TEXT PRIMARY KEY,
	value BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS mounts (
	id              INTEGER PRIMARY KEY,
	name            TEXT NOT NULL UNIQUE,
	type            TEXT NOT NULL,
	root            TEXT NOT NULL DEFAULT '',
	config          BLOB NOT NULL,          -- sealed JSON, see Mount.Config
	encrypt_default INTEGER NOT NULL DEFAULT 0,
	created_at      INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS dir_policy (
	mount_id INTEGER NOT NULL REFERENCES mounts(id) ON DELETE CASCADE,
	path     TEXT NOT NULL,
	encrypt  INTEGER NOT NULL,
	PRIMARY KEY (mount_id, path)
);
CREATE TABLE IF NOT EXISTS file_cache (
	mount_id   INTEGER NOT NULL REFERENCES mounts(id) ON DELETE CASCADE,
	path       TEXT NOT NULL,
	version    TEXT NOT NULL,
	encrypted  INTEGER NOT NULL,
	plain_size INTEGER NOT NULL,
	sha256     TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (mount_id, path)
);
CREATE TABLE IF NOT EXISTS trash (
	id         TEXT PRIMARY KEY,            -- also the folder name under the mount's trash dir
	mount_id   INTEGER NOT NULL REFERENCES mounts(id) ON DELETE CASCADE,
	orig_path  TEXT NOT NULL,               -- relative to the mount root
	is_dir     INTEGER NOT NULL,
	size       INTEGER NOT NULL,            -- plaintext size; -1 for folders
	encrypted  INTEGER NOT NULL,
	deleted_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS names (            -- search index of every path on every mount
	mount_id  INTEGER NOT NULL REFERENCES mounts(id) ON DELETE CASCADE,
	path      TEXT NOT NULL,                -- relative to the mount root
	name_fold TEXT NOT NULL,                -- lower-cased base name
	is_dir    INTEGER NOT NULL,
	PRIMARY KEY (mount_id, path)
);
CREATE TABLE IF NOT EXISTS favorites (       -- starred files and folders, shown in the sidebar
	mount_id INTEGER NOT NULL REFERENCES mounts(id) ON DELETE CASCADE,
	path     TEXT NOT NULL,                 -- relative to the mount root
	is_dir   INTEGER NOT NULL,
	added_at INTEGER NOT NULL,
	PRIMARY KEY (mount_id, path)
);
CREATE TABLE IF NOT EXISTS recent (          -- files recently opened or uploaded through xzdrive
	mount_id INTEGER NOT NULL REFERENCES mounts(id) ON DELETE CASCADE,
	path     TEXT NOT NULL,
	action   TEXT NOT NULL,                 -- "opened" or "uploaded"
	at       INTEGER NOT NULL,              -- unix ms
	PRIMARY KEY (mount_id, path)
);
CREATE TABLE IF NOT EXISTS app_passwords (   -- WebDAV and other non-browser clients
	id           TEXT PRIMARY KEY,
	name         TEXT NOT NULL,
	hash         BLOB NOT NULL UNIQUE,      -- sha256 of the random password
	created_at   INTEGER NOT NULL,
	last_used_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS jobs (            -- background work: copies, cross-drive moves, backups
	id           TEXT PRIMARY KEY,
	kind         TEXT NOT NULL,
	params       TEXT NOT NULL,             -- JSON, per kind
	state        TEXT NOT NULL,             -- queued, running, done, failed, canceled
	attempts     INTEGER NOT NULL DEFAULT 0,
	max_attempts INTEGER NOT NULL,
	next_run_at  INTEGER NOT NULL,          -- unix ms; when a queued job may start
	error        TEXT NOT NULL DEFAULT '',  -- last error, raw
	reason       TEXT NOT NULL DEFAULT '',  -- last error, in plain words
	progress     TEXT NOT NULL DEFAULT '{}',
	checkpoint   TEXT NOT NULL DEFAULT '{}',-- small resume state, per kind
	created_at   INTEGER NOT NULL,
	updated_at   INTEGER NOT NULL,
	finished_at  INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS jobs_due ON jobs(state, next_run_at);
CREATE TABLE IF NOT EXISTS job_done (        -- finished pieces of a job, so a retry resumes
	job_id TEXT NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
	key    TEXT NOT NULL,
	PRIMARY KEY (job_id, key)
);
CREATE TABLE IF NOT EXISTS sessions (
	token_hash BLOB PRIMARY KEY,           -- sha256 of the cookie value
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL
);
`

// Open opens (and migrates) the database at path. Use ":memory:" in tests.
func Open(path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	if path == ":memory:" {
		db.SetMaxOpenConns(1) // each connection would get its own memory DB
	}
	if err := migrate(context.Background(), db, path, migrations); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

// SchemaVersion is the database version this build expects.
func SchemaVersion() int { return len(migrations) }

// migrate applies the migrations the database hasn't had yet, each in its own
// transaction with its version bump. An existing database is copied first
// (to "<path>.before-v<N>"), so a bad upgrade can be undone by hand.
func migrate(ctx context.Context, db *sql.DB, path string, ms []string) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var v int
	if err := conn.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&v); err != nil {
		return fmt.Errorf("store: read schema version: %w", err)
	}
	if v > len(ms) {
		return fmt.Errorf("store: the database is from a newer xzdrive (schema v%d, this build knows up to v%d); run the newer version or restore a backup", v, len(ms))
	}
	if v == len(ms) {
		return nil
	}
	if v > 0 && path != ":memory:" {
		dst := fmt.Sprintf("%s.before-v%d", path, len(ms))
		_ = os.Remove(dst) // a copy left by an upgrade that failed earlier
		if _, err := conn.ExecContext(ctx, `VACUUM INTO ?`, dst); err != nil {
			return fmt.Errorf("store: copy the database before upgrading: %w", err)
		}
	}
	for i := v; i < len(ms); i++ {
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, ms[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("store: migration %d: %w", i+1, err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, i+1)); err != nil {
			tx.Rollback()
			return fmt.Errorf("store: migration %d: %w", i+1, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("store: migration %d: %w", i+1, err)
		}
	}
	return nil
}

func (s *Store) Close() error { return s.db.Close() }

// --- meta ---

func (s *Store) GetMeta(ctx context.Context, key string) ([]byte, error) {
	var v []byte
	err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return v, err
}

func (s *Store) SetMeta(ctx context.Context, key string, value []byte) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		key, value)
	return err
}

func (s *Store) DeleteMeta(ctx context.Context, key string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM meta WHERE key = ?`, key)
	return err
}

// --- mounts ---

type Mount struct {
	ID             int64
	Name           string
	Type           string
	Root           string
	Config         []byte // sealed by the caller; the store never sees plaintext credentials
	EncryptDefault bool
	CreatedAt      time.Time
}

func (s *Store) CreateMount(ctx context.Context, m *Mount) error {
	if m.CreatedAt.IsZero() {
		m.CreatedAt = time.Now()
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO mounts (name, type, root, config, encrypt_default, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		m.Name, m.Type, m.Root, m.Config, m.EncryptDefault, m.CreatedAt.Unix())
	if err != nil {
		return err
	}
	m.ID, err = res.LastInsertId()
	return err
}

// UpdateMount saves every field except ID and CreatedAt.
func (s *Store) UpdateMount(ctx context.Context, m *Mount) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE mounts SET name = ?, type = ?, root = ?, config = ?, encrypt_default = ? WHERE id = ?`,
		m.Name, m.Type, m.Root, m.Config, m.EncryptDefault, m.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeleteMount(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM mounts WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) ListMounts(ctx context.Context) ([]Mount, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, type, root, config, encrypt_default, created_at FROM mounts ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Mount
	for rows.Next() {
		var m Mount
		var created int64
		if err := rows.Scan(&m.ID, &m.Name, &m.Type, &m.Root, &m.Config, &m.EncryptDefault, &created); err != nil {
			return nil, err
		}
		m.CreatedAt = time.Unix(created, 0)
		out = append(out, m)
	}
	return out, rows.Err()
}

// --- directory encryption policy ---

// DirPolicies returns the explicit policies set on dir and its ancestors,
// keyed by path ("" is the mount root).
func (s *Store) DirPolicies(ctx context.Context, mountID int64, paths []string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, p := range paths {
		var enc bool
		err := s.db.QueryRowContext(ctx,
			`SELECT encrypt FROM dir_policy WHERE mount_id = ? AND path = ?`, mountID, p).Scan(&enc)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out[p] = enc
	}
	return out, nil
}

// SetDirPolicy sets (encrypt != nil) or clears (encrypt == nil) a folder's policy.
func (s *Store) SetDirPolicy(ctx context.Context, mountID int64, path string, encrypt *bool) error {
	if encrypt == nil {
		_, err := s.db.ExecContext(ctx, `DELETE FROM dir_policy WHERE mount_id = ? AND path = ?`, mountID, path)
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO dir_policy (mount_id, path, encrypt) VALUES (?, ?, ?)
		 ON CONFLICT(mount_id, path) DO UPDATE SET encrypt = excluded.encrypt`,
		mountID, path, *encrypt)
	return err
}

// underClause matches path == p or any path below p. Children are the byte
// range [p+"/", p+"0") because '0' is the byte after '/'; this is safe for
// any UTF-8 (unlike substr, which counts characters).
const underClause = `(path = ? OR (path >= ? AND path < ?))`

func underArgs(p string) []any { return []any{p, p + "/", p + "0"} }

// MoveDirPolicies rewrites policies at and under from to live under to
// (after a directory move). Policies already at the destination are replaced.
func (s *Store) MoveDirPolicies(ctx context.Context, mountID int64, from, to string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx,
		`SELECT path, encrypt FROM dir_policy WHERE mount_id = ? AND `+underClause,
		append([]any{mountID}, underArgs(from)...)...)
	if err != nil {
		return err
	}
	type row struct {
		path string
		enc  bool
	}
	var moved []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.path, &r.enc); err != nil {
			rows.Close()
			return err
		}
		moved = append(moved, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, p := range []string{from, to} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM dir_policy WHERE mount_id = ? AND `+underClause,
			append([]any{mountID}, underArgs(p)...)...); err != nil {
			return err
		}
	}
	for _, r := range moved {
		if _, err := tx.ExecContext(ctx, `INSERT INTO dir_policy (mount_id, path, encrypt) VALUES (?, ?, ?)`,
			mountID, to+r.path[len(from):], r.enc); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DeleteDirPolicies removes policies at and under dir.
func (s *Store) DeleteDirPolicies(ctx context.Context, mountID int64, dir string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM dir_policy WHERE mount_id = ? AND `+underClause,
		append([]any{mountID}, underArgs(dir)...)...)
	return err
}

// --- file cache ---

// FileInfo is the cached, decrypted view of a stored object. It is valid
// only while the stored object's Version matches.
type FileInfo struct {
	Version   string
	Encrypted bool
	PlainSize int64
	SHA256    string // hex of the plaintext; "" if unknown
}

func (s *Store) GetFiles(ctx context.Context, mountID int64, paths []string) (map[string]FileInfo, error) {
	out := make(map[string]FileInfo, len(paths))
	stmt, err := s.db.PrepareContext(ctx,
		`SELECT version, encrypted, plain_size, sha256 FROM file_cache WHERE mount_id = ? AND path = ?`)
	if err != nil {
		return nil, err
	}
	defer stmt.Close()
	for _, p := range paths {
		var fi FileInfo
		err := stmt.QueryRowContext(ctx, mountID, p).Scan(&fi.Version, &fi.Encrypted, &fi.PlainSize, &fi.SHA256)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out[p] = fi
	}
	return out, nil
}

func (s *Store) PutFile(ctx context.Context, mountID int64, path string, fi FileInfo) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO file_cache (mount_id, path, version, encrypted, plain_size, sha256) VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(mount_id, path) DO UPDATE SET version = excluded.version, encrypted = excluded.encrypted,
		   plain_size = excluded.plain_size, sha256 = excluded.sha256`,
		mountID, path, fi.Version, fi.Encrypted, fi.PlainSize, fi.SHA256)
	return err
}

// DeleteFiles removes cache rows at and under p.
func (s *Store) DeleteFiles(ctx context.Context, mountID int64, p string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM file_cache WHERE mount_id = ? AND `+underClause,
		append([]any{mountID}, underArgs(p)...)...)
	return err
}

// --- sessions ---

func (s *Store) CreateSession(ctx context.Context, tokenHash []byte, expires time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions (token_hash, created_at, expires_at) VALUES (?, ?, ?)`,
		tokenHash, time.Now().Unix(), expires.Unix())
	return err
}

// SessionValid reports whether an unexpired session with this hash exists.
func (s *Store) SessionValid(ctx context.Context, tokenHash []byte) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sessions WHERE token_hash = ? AND expires_at > ?`, tokenHash, time.Now().Unix()).Scan(&n)
	return n > 0, err
}

func (s *Store) DeleteSession(ctx context.Context, tokenHash []byte) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

// DeleteAllSessions logs out everywhere (e.g. after a password change).
func (s *Store) DeleteAllSessions(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions`)
	return err
}

func (s *Store) PruneSessions(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, time.Now().Unix())
	return err
}

// Snapshot writes a consistent copy of the database to dst (which must not
// exist), without the tables that are rebuilt on their own (search index,
// file info cache, sessions, jobs) and without meta keys starting with any
// of dropMeta.
func (s *Store) Snapshot(ctx context.Context, dst string, dropMeta ...string) error {
	if _, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, dst); err != nil {
		return fmt.Errorf("store: snapshot: %w", err)
	}
	db, err := sql.Open("sqlite", "file:"+dst+"?_pragma=foreign_keys(0)")
	if err != nil {
		return err
	}
	defer db.Close()
	stmts := []string{
		`DELETE FROM names`, `DELETE FROM file_cache`, `DELETE FROM sessions`,
		`DELETE FROM job_done`, `DELETE FROM jobs`,
	}
	for _, st := range stmts {
		if _, err := db.ExecContext(ctx, st); err != nil {
			return fmt.Errorf("store: snapshot: %w", err)
		}
	}
	for _, p := range dropMeta {
		if _, err := db.ExecContext(ctx, `DELETE FROM meta WHERE substr(key, 1, length(?)) = ?`, p, p); err != nil {
			return fmt.Errorf("store: snapshot: %w", err)
		}
	}
	_, err = db.ExecContext(ctx, `VACUUM`)
	return err
}

// IntegrityCheck runs SQLite's integrity check on the database at path.
func IntegrityCheck(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return err
	}
	defer db.Close()
	var res string
	if err := db.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&res); err != nil {
		return err
	}
	if res != "ok" {
		return fmt.Errorf("store: integrity check: %s", res)
	}
	return nil
}

// rebuilt are tables that Snapshot leaves empty and Import leaves alone.
var rebuilt = map[string]bool{"names": true, "file_cache": true, "sessions": true, "jobs": true, "job_done": true}

// Import replaces this database's contents with the database at path (a
// restored backup), table by table, in one transaction. Columns are matched
// by name, so a backup from an older version (fewer columns) imports with
// defaults for the new ones. Rebuilt tables (search index, caches,
// sessions, jobs) are left as they are.
func (s *Store) Import(ctx context.Context, path string) (err error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	// Rows are copied parents-last in no particular order, so check foreign
	// keys only at the end. (The pragma can't change inside a transaction.)
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		return err
	}
	defer conn.ExecContext(context.WithoutCancel(ctx), `PRAGMA foreign_keys = ON`)
	if _, err := conn.ExecContext(ctx, `ATTACH DATABASE ? AS src`, "file:"+path+"?mode=ro"); err != nil {
		return fmt.Errorf("store: import: %w", err)
	}
	defer conn.ExecContext(context.WithoutCancel(ctx), `DETACH DATABASE src`)

	cols := func(schema, table string) (map[string]bool, error) {
		rows, err := conn.QueryContext(ctx, `SELECT name FROM pragma_table_info(?, ?)`, table, schema)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := map[string]bool{}
		for rows.Next() {
			var n string
			if err := rows.Scan(&n); err != nil {
				return nil, err
			}
			out[n] = true
		}
		return out, rows.Err()
	}
	rows, err := conn.QueryContext(ctx, `SELECT name FROM main.sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		return err
	}
	var tables []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return err
		}
		if !rebuilt[n] {
			tables = append(tables, n)
		}
	}
	rows.Close()

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	for _, t := range tables {
		mine, err := cols("main", t)
		if err != nil {
			return err
		}
		theirs, err := cols("src", t)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM main."`+t+`"`); err != nil {
			return fmt.Errorf("store: import %s: %w", t, err)
		}
		var shared []string
		for c := range theirs {
			if mine[c] {
				shared = append(shared, `"`+c+`"`)
			}
		}
		if len(shared) == 0 {
			continue // a table the backup doesn't have
		}
		list := strings.Join(shared, ", ")
		if _, err := tx.ExecContext(ctx, `INSERT INTO main."`+t+`" (`+list+`) SELECT `+list+` FROM src."`+t+`"`); err != nil {
			return fmt.Errorf("store: import %s: %w", t, err)
		}
	}
	var bad int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM pragma_foreign_key_check`).Scan(&bad); err != nil {
		return err
	}
	if bad > 0 {
		return fmt.Errorf("store: import: %d rows point at missing rows", bad)
	}
	return tx.Commit()
}
