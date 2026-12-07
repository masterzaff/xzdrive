package api

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/oauth2"
	"gopkg.in/yaml.v3"

	"xzdrive/internal/backend"
	"xzdrive/internal/backup"
	"xzdrive/internal/jobs"
	"xzdrive/internal/keys"
	"xzdrive/internal/store"
	"xzdrive/internal/vfs"
	"xzdrive/internal/xzcrypt"
)

var testArgon = xzcrypt.Argon2Params{Time: 1, MemKiB: 19 * 1024, Threads: 1}

const (
	testOrigin   = "https://web.example.test"
	testToken    = "setup-token-123"
	testPassword = "correct horse battery"
	testPass     = "encryption passphrase!"
)

type env struct {
	t       *testing.T
	ctx     context.Context
	srv     *Server
	ts      *httptest.Server
	c       *http.Client
	dataDir string // the local mount's root
	dir     string // server state
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	return startEnv(t, dir)
}

func startEnv(t *testing.T, dir string) *env {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	st, err := store.Open(filepath.Join(dir, "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	km, err := keys.New(ctx, st, filepath.Join(dir, "keys"), testArgon)
	if err != nil {
		t.Fatal(err)
	}
	v := vfs.New(st, km)
	if err := v.LoadMounts(ctx); err != nil {
		t.Fatal(err)
	}
	srv, err := New(ctx, Config{
		AllowedOrigins: []string{testOrigin},
		StagingDir:     filepath.Join(dir, "staging"),
		ChunkMax:       64 << 10,
		SetupToken:     testToken,
		Argon:          testArgon,
		Version:        "test",
		ThumbDir:       filepath.Join(dir, "thumbs"),
	}, st, km, v)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	srv.cfg.PublicURL = ts.URL
	jar, _ := cookiejar.New(nil)
	data := filepath.Join(dir, "files")
	os.MkdirAll(data, 0o700)
	return &env{t: t, ctx: ctx, srv: srv, ts: ts, c: &http.Client{Jar: jar}, dataDir: data, dir: dir}
}

// do sends a request and decodes a JSON response into out (if non-nil).
func (e *env) do(method, path string, body any, out any, hdr ...string) *http.Response {
	e.t.Helper()
	var rd io.Reader
	ctype := "application/json"
	switch b := body.(type) {
	case nil:
	case []byte:
		rd, ctype = bytes.NewReader(b), "application/offset+octet-stream"
	default:
		raw, _ := json.Marshal(b)
		rd = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, e.ts.URL+path, rd)
	if body != nil {
		req.Header.Set("Content-Type", ctype)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := e.c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			e.t.Fatalf("%s %s: decoding %q: %v", method, path, raw, err)
		}
	}
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	return resp
}

func (e *env) expect(resp *http.Response, status int) {
	e.t.Helper()
	if resp.StatusCode != status {
		raw, _ := io.ReadAll(resp.Body)
		e.t.Fatalf("%s %s: status %d, want %d: %s", resp.Request.Method, resp.Request.URL.Path, resp.StatusCode, status, raw)
	}
}

func (e *env) setUp() string {
	e.t.Helper()
	var kit struct{ RecoveryKit string }
	e.expect(e.do("POST", "/v1/setup", map[string]any{
		"setupToken": testToken, "password": testPassword, "passphrase": testPass,
	}, &kit), 200)
	if !strings.HasPrefix(kit.RecoveryKit, "xzdrive-recovery-v1:") {
		e.t.Fatalf("recovery kit = %q", kit.RecoveryKit)
	}
	return kit.RecoveryKit
}

func (e *env) mount(name string, encryptDefault bool) {
	e.t.Helper()
	e.expect(e.do("POST", "/v1/mounts", map[string]any{
		"name": name, "type": "local", "root": e.dataDir, "encryptDefault": encryptDefault,
	}, nil), 201)
}

type sessionResp struct {
	ID     string     `json:"id"`
	Offset int64      `json:"offset"`
	State  string     `json:"state"`
	Error  string     `json:"error"`
	Entry  *vfs.Entry `json:"entry"`
}

func (e *env) waitUpload(id string) sessionResp {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var s sessionResp
		e.expect(e.do("GET", "/v1/uploads/"+id, nil, &s), 200)
		if s.State != "finalizing" {
			return s
		}
		if time.Now().After(deadline) {
			e.t.Fatal("upload never finished")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (e *env) upload(path string, data []byte, encrypt *bool) vfs.Entry {
	e.t.Helper()
	var s sessionResp
	e.expect(e.do("POST", "/v1/uploads", map[string]any{"path": path, "size": len(data), "encrypt": encrypt}, &s), 201)
	chunk := int(e.srv.cfg.ChunkMax)
	for off := 0; off < len(data); off += chunk {
		end := min(off+chunk, len(data))
		e.expect(e.do("PATCH", "/v1/uploads/"+s.ID, data[off:end], nil, "Upload-Offset", fmt.Sprint(off)), 200)
	}
	s = e.waitUpload(s.ID)
	if s.State != "done" || s.Entry == nil {
		e.t.Fatalf("upload ended in %s: %s", s.State, s.Error)
	}
	return *s.Entry
}

func (e *env) get(url string, hdr ...string) (*http.Response, []byte) {
	e.t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultClient.Do(req) // no cookies: links must work alone
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, b
}

func pattern(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*7 + i/251)
	}
	return b
}

func ptr[T any](v T) *T { return &v }

// --- tests ---

// Every operation in api/openapi.yaml has a registered handler and vice versa.
func TestRoutesMatchSpec(t *testing.T) {
	raw, err := os.ReadFile("../../../api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]any `yaml:"paths"`
	}
	if err := yaml.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{}
	for p, ops := range spec.Paths {
		for m := range ops {
			if m == "parameters" {
				continue
			}
			want[strings.ToUpper(m)+" "+p] = true
		}
	}
	e := newEnv(t)
	got := map[string]bool{}
	for _, r := range e.srv.routes {
		got[r] = true
		if !want[r] {
			t.Errorf("route %q is not in the spec", r)
		}
	}
	for r := range want {
		if !got[r] {
			t.Errorf("spec operation %q has no handler", r)
		}
	}
}

func TestSetupLoginFlow(t *testing.T) {
	e := newEnv(t)
	var st map[string]any
	e.expect(e.do("GET", "/v1/status", nil, &st), 200)
	if st["setUp"] != false || st["encryption"] != "uninitialized" || st["authenticated"] != false {
		t.Fatalf("status before setup = %v", st)
	}
	e.expect(e.do("GET", "/v1/mounts", nil, nil), 401)
	e.expect(e.do("POST", "/v1/session", map[string]string{"password": testPassword}, nil), 409)

	e.expect(e.do("POST", "/v1/setup", map[string]any{
		"setupToken": "wrong", "password": testPassword, "passphrase": testPass,
	}, nil), 403)
	e.expect(e.do("POST", "/v1/setup", map[string]any{
		"setupToken": testToken, "password": testPassword, "passphrase": testPassword,
	}, nil), 400)
	e.expect(e.do("POST", "/v1/setup", map[string]any{
		"setupToken": testToken, "password": "short", "passphrase": testPass,
	}, nil), 400)
	kit := e.setUp()
	e.expect(e.do("POST", "/v1/setup", map[string]any{
		"setupToken": testToken, "password": testPassword, "passphrase": testPass,
	}, nil), 409)

	e.expect(e.do("GET", "/v1/status", nil, &st), 200)
	if st["setUp"] != true || st["encryption"] != "unlocked" || st["authenticated"] != true || st["autoUnlock"] != true {
		t.Fatalf("status after setup = %v", st)
	}
	var k2 struct{ RecoveryKit string }
	e.expect(e.do("GET", "/v1/encryption/recovery-kit", nil, &k2), 200)
	if k2.RecoveryKit != kit {
		t.Fatal("recovery kit changed")
	}

	e.expect(e.do("DELETE", "/v1/session", nil, nil), 204)
	e.expect(e.do("GET", "/v1/mounts", nil, nil), 401)
	e.expect(e.do("POST", "/v1/session", map[string]string{"password": "nope nope nope"}, nil), 401)
	e.expect(e.do("POST", "/v1/session", map[string]string{"password": testPassword}, nil), 204)
	e.expect(e.do("GET", "/v1/mounts", nil, nil), 200)

	// Lock / unlock.
	e.expect(e.do("POST", "/v1/encryption/lock", nil, nil), 204)
	e.expect(e.do("GET", "/v1/encryption/recovery-kit", nil, nil), 423)
	e.expect(e.do("POST", "/v1/encryption/unlock", map[string]string{"passphrase": "wrong wrong wrong"}, nil), 401)
	e.expect(e.do("POST", "/v1/encryption/unlock", map[string]string{"passphrase": testPass}, nil), 204)

	// Passphrase change returns a new kit.
	var k3 struct{ RecoveryKit string }
	e.expect(e.do("PUT", "/v1/encryption/passphrase", map[string]string{
		"oldPassphrase": testPass, "newPassphrase": "a brand new passphrase",
	}, &k3), 200)
	if k3.RecoveryKit == kit {
		t.Fatal("kit unchanged after passphrase change")
	}
	e.expect(e.do("PUT", "/v1/encryption/auto-unlock", map[string]bool{"enabled": false}, nil), 204)
	e.expect(e.do("GET", "/v1/status", nil, &st), 200)
	if st["autoUnlock"] != false {
		t.Fatalf("autoUnlock still on: %v", st)
	}
}

func TestLoginRateLimited(t *testing.T) {
	e := newEnv(t)
	e.setUp()
	for range 10 {
		e.expect(e.do("POST", "/v1/session", map[string]string{"password": "wrong wrong wrong"}, nil), 401)
	}
	e.expect(e.do("POST", "/v1/session", map[string]string{"password": testPassword}, nil), 429)
}

func TestOriginAndCORS(t *testing.T) {
	e := newEnv(t)
	e.setUp()

	resp := e.do("POST", "/v1/fs/mkdir", map[string]string{"path": "/x"}, nil, "Origin", "https://evil.example")
	e.expect(resp, 403)

	req, _ := http.NewRequest("OPTIONS", e.ts.URL+"/v1/fs/mkdir", nil)
	req.Header.Set("Origin", testOrigin)
	req.Header.Set("Access-Control-Request-Method", "POST")
	pre, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	pre.Body.Close()
	if pre.StatusCode != 204 || pre.Header.Get("Access-Control-Allow-Origin") != testOrigin ||
		pre.Header.Get("Access-Control-Allow-Credentials") != "true" {
		t.Fatalf("preflight: %d %v", pre.StatusCode, pre.Header)
	}

	resp = e.do("GET", "/v1/status", nil, nil, "Origin", "https://evil.example")
	e.expect(resp, 200)
	if resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("CORS allowed a foreign origin")
	}

	// Form posts can't reach JSON endpoints.
	e.expect(e.do("POST", "/v1/fs/mkdir", []byte("path=/x"), nil, "Content-Type", "application/x-www-form-urlencoded"), 400)
}

func TestFilesUploadDownloadConvert(t *testing.T) {
	e := newEnv(t)
	e.setUp()
	e.mount("disk", false)

	data := pattern(200_000) // several chunks and several crypto chunks
	ent := e.upload("/disk/photos/a.bin", data, ptr(true))
	if !ent.Encrypted || ent.Size != int64(len(data)) {
		t.Fatalf("entry = %+v", ent)
	}
	sum := sha256.Sum256(data)
	if ent.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatal("sha256 mismatch")
	}
	onDisk, _ := os.ReadFile(filepath.Join(e.dataDir, "photos", "a.bin"))
	if !xzcrypt.IsEncrypted(onDisk) {
		t.Fatal("stored file is not encrypted")
	}

	var list struct{ Entries []vfs.Entry }
	e.expect(e.do("GET", "/v1/fs/list?path=/disk/photos", nil, &list), 200)
	if len(list.Entries) != 1 || !list.Entries[0].Encrypted || list.Entries[0].Name != "a.bin" {
		t.Fatalf("list = %+v", list.Entries)
	}

	// Signed link: whole file, ranges, no cookies needed.
	var link struct{ URL string }
	e.expect(e.do("POST", "/v1/fs/link", map[string]any{"path": "/disk/photos/a.bin"}, &link), 200)
	resp, body := e.get(link.URL)
	if resp.StatusCode != 200 || !bytes.Equal(body, data) {
		t.Fatalf("download: %d, %d bytes", resp.StatusCode, len(body))
	}
	resp, body = e.get(link.URL, "Range", "bytes=70000-70009")
	if resp.StatusCode != 206 || !bytes.Equal(body, data[70000:70010]) ||
		resp.Header.Get("Content-Range") != fmt.Sprintf("bytes 70000-70009/%d", len(data)) {
		t.Fatalf("range: %d %q", resp.StatusCode, resp.Header.Get("Content-Range"))
	}
	resp, body = e.get(link.URL, "Range", "bytes=-5")
	if resp.StatusCode != 206 || !bytes.Equal(body, data[len(data)-5:]) {
		t.Fatalf("suffix range: %d", resp.StatusCode)
	}
	resp, _ = e.get(link.URL, "Range", "bytes=999999999-")
	if resp.StatusCode != 416 {
		t.Fatalf("bad range: %d", resp.StatusCode)
	}
	// Change a signature character that carries whole bits (the last one
	// partly doesn't), to one that differs.
	i := len(link.URL) - 10
	c := byte('A')
	if link.URL[i] == 'A' {
		c = 'B'
	}
	tampered := link.URL[:i] + string(c) + link.URL[i+1:]
	if resp, _ = e.get(tampered); resp.StatusCode != 403 {
		t.Fatalf("tampered link: %d", resp.StatusCode)
	}

	// Locked: encrypted downloads refuse, plain listing still works.
	e.expect(e.do("POST", "/v1/encryption/lock", nil, nil), 204)
	if resp, _ = e.get(link.URL); resp.StatusCode != 423 {
		t.Fatalf("locked download: %d", resp.StatusCode)
	}
	e.expect(e.do("GET", "/v1/fs/list?path=/disk/photos", nil, nil), 200)
	e.expect(e.do("POST", "/v1/uploads", map[string]any{"path": "/disk/x", "size": 1, "encrypt": true}, nil), 423)
	e.expect(e.do("POST", "/v1/encryption/unlock", map[string]string{"passphrase": testPass}, nil), 204)

	// Convert back to plain under the same name.
	var conv vfs.Entry
	e.expect(e.do("POST", "/v1/fs/convert", map[string]any{"path": "/disk/photos/a.bin", "encrypt": false}, &conv), 200)
	onDisk, _ = os.ReadFile(filepath.Join(e.dataDir, "photos", "a.bin"))
	if conv.Encrypted || !bytes.Equal(onDisk, data) {
		t.Fatal("convert to plain failed")
	}

	// HTML is never served inline.
	e.upload("/disk/page.html", []byte("<script>alert(1)</script>"), nil)
	e.expect(e.do("POST", "/v1/fs/link", map[string]any{"path": "/disk/page.html"}, &link), 200)
	resp, _ = e.get(link.URL)
	if !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") ||
		resp.Header.Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("html served as %q / %q", resp.Header.Get("Content-Type"), resp.Header.Get("Content-Disposition"))
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") || !strings.Contains(csp, "frame-ancestors "+testOrigin) {
		t.Fatalf("html CSP %q", csp)
	}

	// PDFs show inline (for the in-app viewer) without the sandbox Chrome refuses.
	e.upload("/disk/doc.pdf", []byte("%PDF-1.4"), nil)
	e.expect(e.do("POST", "/v1/fs/link", map[string]any{"path": "/disk/doc.pdf"}, &link), 200)
	resp, _ = e.get(link.URL)
	if csp := resp.Header.Get("Content-Security-Policy"); strings.Contains(csp, "sandbox") || !strings.Contains(csp, "frame-ancestors") ||
		!strings.HasPrefix(resp.Header.Get("Content-Disposition"), "inline") {
		t.Fatalf("pdf served with CSP %q, disposition %q", csp, resp.Header.Get("Content-Disposition"))
	}

	// Empty file finalises on create.
	var s sessionResp
	e.expect(e.do("POST", "/v1/uploads", map[string]any{"path": "/disk/empty", "size": 0}, &s), 201)
	if s = e.waitUpload(s.ID); s.State != "done" || s.Entry.Size != 0 {
		t.Fatalf("empty upload: %+v", s)
	}

	// Move, mkdir, delete, stat.
	e.expect(e.do("POST", "/v1/fs/mkdir", map[string]string{"path": "/disk/docs"}, nil), 204)
	e.expect(e.do("POST", "/v1/fs/move", map[string]string{"from": "/disk/photos/a.bin", "to": "/disk/docs/b.bin"}, nil), 204)
	e.expect(e.do("GET", "/v1/fs/stat?path=/disk/photos/a.bin", nil, nil), 404)
	e.expect(e.do("GET", "/v1/fs/stat?path=/disk/docs/b.bin", nil, nil), 200)
	e.expect(e.do("POST", "/v1/fs/delete", map[string]any{"path": "/disk/docs", "permanent": true}, nil), 204)
	e.expect(e.do("GET", "/v1/fs/stat?path=/disk/docs", nil, nil), 404)
	e.expect(e.do("GET", "/v1/fs/list?path=/disk/../etc", nil, nil), 400)
}

func TestPolicyAndMounts(t *testing.T) {
	e := newEnv(t)
	e.setUp()
	e.mount("disk", false)
	e.expect(e.do("POST", "/v1/mounts", map[string]any{"name": "disk", "type": "local", "root": e.dataDir}, nil), 409)
	e.expect(e.do("POST", "/v1/mounts", map[string]any{"name": "bad/name", "type": "local", "root": e.dataDir}, nil), 400)

	var pol map[string]any
	e.expect(e.do("GET", "/v1/fs/policy?path=/disk", nil, &pol), 200)
	if pol["encrypt"] != false || pol["source"] != "default" {
		t.Fatalf("policy = %v", pol)
	}
	e.expect(e.do("POST", "/v1/fs/mkdir", map[string]string{"path": "/disk/private"}, nil), 204)
	e.expect(e.do("PUT", "/v1/fs/policy", map[string]any{"path": "/disk/private", "encrypt": true}, nil), 204)
	e.expect(e.do("GET", "/v1/fs/policy?path=/disk/private/sub", nil, &pol), 200)
	if pol["encrypt"] != true || pol["source"] != "folder" || pol["from"] != "/disk/private" {
		t.Fatalf("policy = %v", pol)
	}
	if ent := e.upload("/disk/private/x.txt", []byte("secret"), nil); !ent.Encrypted {
		t.Fatal("folder policy not applied")
	}
	if ent := e.upload("/disk/private/y.txt", []byte("plain"), ptr(false)); ent.Encrypted {
		t.Fatal("explicit choice not applied")
	}
	e.expect(e.do("PUT", "/v1/fs/policy", map[string]any{"path": "/disk/private", "encrypt": nil}, nil), 204)

	var m mountJSON
	e.expect(e.do("PATCH", "/v1/mounts/disk", map[string]any{"encryptDefault": true}, &m), 200)
	if !m.EncryptDefault || !m.Available {
		t.Fatalf("mount = %+v", m)
	}
	if ent := e.upload("/disk/z.txt", []byte("z"), nil); !ent.Encrypted {
		t.Fatal("mount default not applied")
	}
	var ms []mountJSON
	e.expect(e.do("GET", "/v1/mounts", nil, &ms), 200)
	if len(ms) != 1 {
		t.Fatalf("mounts = %+v", ms)
	}
	e.expect(e.do("DELETE", "/v1/mounts/disk", nil, nil), 204)
	e.expect(e.do("DELETE", "/v1/mounts/disk", nil, nil), 404)
	if _, err := os.Stat(filepath.Join(e.dataDir, "z.txt")); err != nil {
		t.Fatal("detaching a mount touched files")
	}
}

func TestUploadResumeAndErrors(t *testing.T) {
	e := newEnv(t)
	e.setUp()
	e.mount("disk", false)
	data := pattern(100_000)
	sum := sha256.Sum256(data)

	var s sessionResp
	e.expect(e.do("POST", "/v1/uploads", map[string]any{
		"path": "/disk/r.bin", "size": len(data), "sha256": hex.EncodeToString(sum[:]),
	}, &s), 201)
	id := s.ID
	e.expect(e.do("PATCH", "/v1/uploads/"+id, data[:1000], nil, "Upload-Offset", "0"), 200)
	// Wrong offset → 409 with the real offset.
	resp := e.do("PATCH", "/v1/uploads/"+id, data[5:10], &s, "Upload-Offset", "5")
	e.expect(resp, 409)
	if s.Offset != 1000 || resp.Header.Get("Upload-Offset") != "1000" {
		t.Fatalf("offset = %d", s.Offset)
	}
	// Chunk bigger than chunkMax → 413.
	e.expect(e.do("PATCH", "/v1/uploads/"+id, data[1000:], nil, "Upload-Offset", "1000"), 413)
	e.expect(e.do("PATCH", "/v1/uploads/"+id, data[1000:2000], nil, "Upload-Offset", "1000", "Content-Type", "text/plain"), 400)

	// Restart the server: the session and its offset survive.
	e.ts.Close()
	e2 := startEnv(t, e.dir)
	e2.c = e.c
	e.expect(e2.do("GET", "/v1/uploads/"+id, nil, &s), 200)
	if s.Offset != 1000 || s.State != "receiving" {
		t.Fatalf("after restart: %+v", s)
	}
	e2.expect(e2.do("PATCH", "/v1/uploads/"+id, data[1000:60000], nil, "Upload-Offset", "1000"), 200)
	e2.expect(e2.do("PATCH", "/v1/uploads/"+id, data[60000:], nil, "Upload-Offset", "60000"), 200)
	if s = e2.waitUpload(id); s.State != "done" {
		t.Fatalf("state = %+v", s)
	}
	got, _ := os.ReadFile(filepath.Join(e.dataDir, "r.bin"))
	if !bytes.Equal(got, data) {
		t.Fatal("content mismatch")
	}

	// A wrong sha256 sends the session back to offset 0.
	e2.expect(e2.do("POST", "/v1/uploads", map[string]any{
		"path": "/disk/bad.bin", "size": 3, "sha256": strings.Repeat("0", 64),
	}, &s), 201)
	e2.expect(e2.do("PATCH", "/v1/uploads/"+s.ID, []byte("abc"), nil, "Upload-Offset", "0"), 200)
	if s = e2.waitUpload(s.ID); s.State != "receiving" || s.Offset != 0 || s.Error == "" {
		t.Fatalf("hash mismatch: %+v", s)
	}
	if _, err := os.Stat(filepath.Join(e.dataDir, "bad.bin")); err == nil {
		t.Fatal("file with a bad hash was stored")
	}
	e2.expect(e2.do("DELETE", "/v1/uploads/"+s.ID, nil, nil), 204)
	e2.expect(e2.do("GET", "/v1/uploads/"+s.ID, nil, nil), 404)
	e2.expect(e2.do("GET", "/v1/uploads/../../etc", nil, nil), 404)
}

func TestUploadFailedFinalizeRetries(t *testing.T) {
	e := newEnv(t)
	e.setUp()
	e.mount("disk", false)
	var s sessionResp
	e.expect(e.do("POST", "/v1/uploads", map[string]any{"path": "/disk/l.bin", "size": 4, "encrypt": true}, &s), 201)
	e.expect(e.do("POST", "/v1/encryption/lock", nil, nil), 204)
	e.expect(e.do("PATCH", "/v1/uploads/"+s.ID, []byte("data"), nil, "Upload-Offset", "0"), 200)
	if s = e.waitUpload(s.ID); s.State != "failed" {
		t.Fatalf("state = %+v", s)
	}
	e.expect(e.do("POST", "/v1/encryption/unlock", map[string]string{"passphrase": testPass}, nil), 204)
	e.expect(e.do("PATCH", "/v1/uploads/"+s.ID, []byte{}, nil, "Upload-Offset", "4"), 200)
	if s = e.waitUpload(s.ID); s.State != "done" || !s.Entry.Encrypted {
		t.Fatalf("retry: %+v", s)
	}
}

func TestUploadWebSocket(t *testing.T) {
	e := newEnv(t)
	e.setUp()
	e.mount("disk", false)
	data := pattern(150_000)
	var s sessionResp
	e.expect(e.do("POST", "/v1/uploads", map[string]any{"path": "/disk/ws.bin", "size": len(data), "encrypt": true}, &s), 201)

	wsURL := "ws" + strings.TrimPrefix(e.ts.URL, "http") + "/v1/uploads/" + s.ID + "/ws"
	dial := func(origin string) (*websocket.Conn, *http.Response, error) {
		h := http.Header{}
		if origin != "" {
			h.Set("Origin", origin)
		}
		return websocket.Dial(e.ctx, wsURL, &websocket.DialOptions{HTTPClient: e.c, HTTPHeader: h})
	}
	read := func(c *websocket.Conn) wsMsg {
		t.Helper()
		_, raw, err := c.Read(e.ctx)
		if err != nil {
			t.Fatal(err)
		}
		var m wsMsg
		json.Unmarshal(raw, &m)
		return m
	}

	if _, resp, err := dial("https://evil.example"); err == nil || resp == nil || resp.StatusCode != 403 {
		t.Fatalf("foreign origin accepted: %v", err)
	}

	// First connection sends 40000 bytes, then drops.
	c, _, err := dial(testOrigin)
	if err != nil {
		t.Fatal(err)
	}
	if m := read(c); m.Offset == nil || *m.Offset != 0 {
		t.Fatalf("first ack = %+v", m)
	}
	c.Write(e.ctx, websocket.MessageBinary, data[:40000])
	if m := read(c); *m.Offset != 40000 {
		t.Fatalf("ack = %+v", m)
	}
	c.CloseNow()

	// Wait for the server to release the session, then resume.
	var c2 *websocket.Conn
	for i := 0; ; i++ {
		c2, _, err = dial(testOrigin)
		if err == nil {
			break
		}
		if i > 200 {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	m := read(c2)
	if *m.Offset != 40000 {
		t.Fatalf("resume offset = %+v", m)
	}
	for off := 40000; off < len(data); off += 50000 {
		c2.Write(e.ctx, websocket.MessageBinary, data[off:min(off+50000, len(data))])
		if m = read(c2); m.Offset == nil {
			t.Fatalf("ack = %+v", m)
		}
	}
	for {
		m = read(c2)
		if m.State == "finalizing" {
			continue
		}
		break
	}
	if !m.Done || m.Entry == nil || !m.Entry.Encrypted || m.Entry.Size != int64(len(data)) {
		t.Fatalf("final = %+v", m)
	}
	c2.CloseNow()

	var link struct{ URL string }
	e.expect(e.do("POST", "/v1/fs/link", map[string]any{"path": "/disk/ws.bin"}, &link), 200)
	if _, body := e.get(link.URL); !bytes.Equal(body, data) {
		t.Fatal("ws upload content mismatch")
	}
}

func TestParseRange(t *testing.T) {
	cases := []struct {
		hdr         string
		size        int64
		off, n      int64
		partial, ok bool
	}{
		{"", 100, 0, 100, false, true},
		{"bytes=0-9", 100, 0, 10, true, true},
		{"bytes=90-", 100, 90, 10, true, true},
		{"bytes=90-1000", 100, 90, 10, true, true},
		{"bytes=-10", 100, 90, 10, true, true},
		{"bytes=-1000", 100, 0, 100, true, true},
		{"bytes=100-", 100, 0, 0, false, false},
		{"bytes=-0", 100, 0, 0, false, false},
		{"bytes=5-2", 100, 0, 100, false, true},
		{"bytes=0-1,5-6", 100, 0, 100, false, true},
		{"items=0-1", 100, 0, 100, false, true},
		{"bytes=0-", 0, 0, 0, false, true},
	}
	for _, c := range cases {
		off, n, partial, ok := parseRange(c.hdr, c.size)
		if off != c.off || n != c.n || partial != c.partial || ok != c.ok {
			t.Errorf("parseRange(%q, %d) = %d,%d,%v,%v; want %d,%d,%v,%v",
				c.hdr, c.size, off, n, partial, ok, c.off, c.n, c.partial, c.ok)
		}
	}
}

func TestPasswordHash(t *testing.T) {
	h, err := hashPassword("hunter2hunter2", testArgon)
	if err != nil {
		t.Fatal(err)
	}
	if !checkPassword("hunter2hunter2", h) || checkPassword("hunter2hunter3", h) {
		t.Fatal("password check wrong")
	}
	bad := append([]byte{}, h...)
	bad[3] = 0 // time = 0
	bad[0], bad[1], bad[2] = 0, 0, 0
	if checkPassword("hunter2hunter2", bad) || checkPassword("x", h[:10]) {
		t.Fatal("accepted a malformed hash")
	}
}

func TestGoogleConnect(t *testing.T) {
	e := newEnv(t)
	e.setUp()

	// Fake Google token endpoint: checks the PKCE verifier against the
	// challenge from the auth URL.
	var challenge string
	tokSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		id, secret, _ := r.BasicAuth()
		if id == "" {
			id, secret = r.Form.Get("client_id"), r.Form.Get("client_secret")
		}
		sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		w.Header().Set("Content-Type", "application/json")
		switch {
		case id != "cid" || secret != "csecret":
			w.WriteHeader(401)
			io.WriteString(w, `{"error":"invalid_client"}`)
		case base64.RawURLEncoding.EncodeToString(sum[:]) != challenge,
			r.Form.Get("redirect_uri") != testOrigin+"/oauth/google":
			w.WriteHeader(400)
			io.WriteString(w, `{"error":"invalid_grant","error_description":"verifier or redirect mismatch"}`)
		case r.Form.Get("code") == "good":
			io.WriteString(w, `{"access_token":"at","refresh_token":"rt","token_type":"Bearer","expires_in":3600}`)
		case r.Form.Get("code") == "norefresh":
			io.WriteString(w, `{"access_token":"at","token_type":"Bearer","expires_in":3600}`)
		default:
			w.WriteHeader(400)
			io.WriteString(w, `{"error":"invalid_grant","error_description":"Bad Request"}`)
		}
	}))
	defer tokSrv.Close()
	e.srv.googleEndpoint = oauth2.Endpoint{AuthURL: "https://accounts.example.test/auth", TokenURL: tokSrv.URL}
	var created []vfs.MountConfig
	e.srv.createMountFn = func(_ context.Context, mc vfs.MountConfig) (*vfs.Mount, error) {
		created = append(created, mc)
		return &vfs.Mount{Name: mc.Name, Type: mc.Type, Root: mc.Root, EncryptDefault: mc.EncryptDefault}, nil
	}

	var gc googleClientJSON
	e.expect(e.do("GET", "/v1/google/client", nil, &gc), 200)
	if gc.Configured {
		t.Fatal("client configured on a fresh server")
	}
	start := func(name string) (int, string) {
		var out struct{ AuthURL string }
		resp := e.do("POST", "/v1/google/connect", map[string]any{
			"name": name, "root": "/Backups/", "encryptDefault": true, "redirectUri": testOrigin + "/oauth/google",
		}, &out)
		return resp.StatusCode, out.AuthURL
	}
	if code, _ := start("gdrive"); code != 400 {
		t.Fatalf("connect without a client: %d", code)
	}
	e.expect(e.do("PUT", "/v1/google/client", map[string]string{"clientId": "cid"}, nil), 400)
	e.expect(e.do("PUT", "/v1/google/client", map[string]string{"clientId": " cid ", "clientSecret": "csecret"}, &gc), 200)
	e.expect(e.do("GET", "/v1/google/client", nil, &gc), 200)
	if !gc.Configured || gc.ClientID != "cid" {
		t.Fatalf("client = %+v", gc)
	}

	e.expect(e.do("POST", "/v1/google/connect", map[string]any{
		"name": "gdrive", "redirectUri": "https://evil.example/oauth/google",
	}, nil), 400)
	if code, _ := start("bad/name"); code != 400 {
		t.Fatalf("bad name: %d", code)
	}

	connect := func() string {
		code, raw := start("gdrive")
		if code != 200 {
			t.Fatalf("connect: %d", code)
		}
		u, _ := url.Parse(raw)
		q := u.Query()
		if q.Get("access_type") != "offline" || q.Get("prompt") != "consent" || q.Get("code_challenge_method") != "S256" ||
			q.Get("client_id") != "cid" || q.Get("redirect_uri") != testOrigin+"/oauth/google" || q.Get("state") == "" {
			t.Fatalf("auth URL = %s", raw)
		}
		challenge = q.Get("code_challenge")
		return q.Get("state")
	}
	finish := func(state, code string) *http.Response {
		return e.do("POST", "/v1/google/connect/finish", map[string]string{"state": state, "code": code}, nil)
	}

	e.expect(finish("nope", "good"), 400)
	state := connect()
	e.expect(finish(state, "bad"), 400)
	e.expect(finish(state, "good"), 400) // a state is single-use
	e.expect(finish(connect(), "norefresh"), 400)

	state = connect()
	var m mountJSON
	resp := e.do("POST", "/v1/google/connect/finish", map[string]string{"state": state, "code": "good"}, &m)
	e.expect(resp, 201)
	if m.Name != "gdrive" || m.Type != "drive" || m.Root != "Backups" || !m.EncryptDefault || len(created) != 1 {
		t.Fatalf("mount = %+v, created = %d", m, len(created))
	}
	o := created[0].Options
	var tok oauth2.Token
	json.Unmarshal([]byte(o["token"]), &tok)
	if o["client_id"] != "cid" || o["client_secret"] != "csecret" || o["scope"] != "drive" || tok.RefreshToken != "rt" {
		t.Fatalf("options = %v", o)
	}
}

func TestTrash(t *testing.T) {
	e := newEnv(t)
	e.setUp()
	e.mount("disk", false)
	e.expect(e.do("POST", "/v1/fs/mkdir", map[string]string{"path": "/disk/box"}, nil), 204)
	e.expect(e.do("PUT", "/v1/fs/policy", map[string]any{"path": "/disk/box", "encrypt": true}, nil), 204)
	e.upload("/disk/box/a.txt", []byte("secret"), nil)
	e.upload("/disk/top.txt", []byte("hello"), nil)

	var box, top vfs.TrashItem
	e.expect(e.do("POST", "/v1/fs/delete", map[string]string{"path": "/disk/box"}, &box), 200)
	if box.Path != "/disk/box" || !box.IsDir || box.ID == "" || !box.Available {
		t.Fatalf("trashed = %+v", box)
	}
	var list struct{ Entries []vfs.Entry }
	e.expect(e.do("GET", "/v1/fs/list?path=/disk", nil, &list), 200)
	if len(list.Entries) != 1 || list.Entries[0].Name != "top.txt" {
		t.Fatalf("list = %+v", list)
	}
	e.expect(e.do("GET", "/v1/fs/list?path=/disk/"+vfs.TrashDir, nil, nil), 404)
	e.expect(e.do("POST", "/v1/fs/mkdir", map[string]string{"path": "/disk/" + vfs.TrashDir + "/x"}, nil), 404)

	e.expect(e.do("POST", "/v1/fs/delete", map[string]string{"path": "/disk/top.txt"}, &top), 200)
	if top.Size != 5 || top.Encrypted || top.IsDir {
		t.Fatalf("trashed = %+v", top)
	}
	var items []vfs.TrashItem
	e.expect(e.do("GET", "/v1/trash", nil, &items), 200)
	if len(items) != 2 || items[0].ID != top.ID {
		t.Fatalf("trash = %+v", items)
	}

	// Restoring onto an occupied path is a conflict.
	e.upload("/disk/top.txt", []byte("new"), nil)
	e.expect(e.do("POST", "/v1/trash/"+top.ID+"/restore", nil, nil), 409)

	// A restored folder gets its contents and policy back.
	var ent vfs.Entry
	e.expect(e.do("POST", "/v1/trash/"+box.ID+"/restore", nil, &ent), 200)
	if ent.Path != "/disk/box" || !ent.IsDir {
		t.Fatalf("restored = %+v", ent)
	}
	e.expect(e.do("GET", "/v1/fs/stat?path=/disk/box/a.txt", nil, &ent), 200)
	if !ent.Encrypted {
		t.Fatal("restored file lost its encryption")
	}
	var pol map[string]any
	e.expect(e.do("GET", "/v1/fs/policy?path=/disk/box", nil, &pol), 200)
	if pol["encrypt"] != true || pol["source"] != "folder" {
		t.Fatalf("policy = %v", pol)
	}
	if _, err := os.Stat(filepath.Join(e.dataDir, vfs.TrashDir, box.ID)); !os.IsNotExist(err) {
		t.Fatalf("restored item's trash folder left behind: %v", err)
	}
	e.expect(e.do("POST", "/v1/trash/"+box.ID+"/restore", nil, nil), 404)

	// Purge one, then empty the rest.
	e.expect(e.do("POST", "/v1/fs/delete", map[string]string{"path": "/disk/box"}, &box), 200)
	e.expect(e.do("DELETE", "/v1/trash/"+box.ID, nil, nil), 204)
	if _, err := os.Stat(filepath.Join(e.dataDir, vfs.TrashDir, box.ID)); !os.IsNotExist(err) {
		t.Fatalf("purged item still on disk: %v", err)
	}
	if n, err := e.srv.vfs.EmptyTrash(e.ctx, time.Now().Add(-time.Hour)); err != nil || n != 0 {
		t.Fatalf("emptying old items: %d, %v", n, err)
	}
	var purged struct{ Purged int }
	e.expect(e.do("DELETE", "/v1/trash", nil, &purged), 200)
	if purged.Purged != 1 {
		t.Fatalf("purged = %d", purged.Purged)
	}
	e.expect(e.do("GET", "/v1/trash", nil, &items), 200)
	if len(items) != 0 {
		t.Fatalf("trash after emptying = %+v", items)
	}
}

func TestSearch(t *testing.T) {
	e := newEnv(t)
	e.setUp()
	e.mount("disk", false)
	e.upload("/disk/Reports/q3-report.pdf", []byte("pdf"), nil)
	var res struct {
		Results             []vfs.SearchHit
		Truncated, Indexing bool
	}
	e.expect(e.do("GET", "/v1/search?q=REPORT", nil, &res), 200)
	if len(res.Results) != 2 || res.Results[0].Path != "/disk/Reports" || !res.Results[0].IsDir {
		t.Fatalf("search = %+v", res)
	}
	e.expect(e.do("GET", "/v1/search?q=", nil, nil), 400)
}

func TestFavoritesAndRecent(t *testing.T) {
	e := newEnv(t)
	e.setUp()
	e.mount("disk", false)
	e.upload("/disk/docs/a.txt", []byte("a"), nil)
	e.upload("/disk/docs/b.txt", []byte("b"), nil)

	var fav vfs.Favorite
	e.expect(e.do("POST", "/v1/favorites", map[string]string{"path": "/disk/docs"}, &fav), 200)
	if fav.Path != "/disk/docs" || !fav.IsDir || fav.Name != "docs" {
		t.Fatalf("favorite = %+v", fav)
	}
	e.expect(e.do("POST", "/v1/favorites", map[string]string{"path": "/disk/docs/a.txt"}, nil), 200)
	e.expect(e.do("POST", "/v1/favorites", map[string]string{"path": "/disk"}, nil), 400)
	e.expect(e.do("POST", "/v1/favorites", map[string]string{"path": "/disk/nope"}, nil), 404)

	// Opening a file makes it the most recent.
	e.expect(e.do("POST", "/v1/fs/link", map[string]any{"path": "/disk/docs/a.txt"}, nil), 200)
	var recent []vfs.RecentFile
	e.expect(e.do("GET", "/v1/recent", nil, &recent), 200)
	if len(recent) != 2 || recent[0].Path != "/disk/docs/a.txt" || recent[0].Action != "opened" ||
		recent[1].Path != "/disk/docs/b.txt" || recent[1].Action != "uploaded" {
		t.Fatalf("recent = %+v", recent)
	}

	// Both follow a rename of the folder...
	e.expect(e.do("POST", "/v1/fs/move", map[string]string{"from": "/disk/docs", "to": "/disk/papers"}, nil), 204)
	var favs []vfs.Favorite
	e.expect(e.do("GET", "/v1/favorites", nil, &favs), 200)
	if len(favs) != 2 || favs[0].Path != "/disk/papers" || favs[1].Path != "/disk/papers/a.txt" {
		t.Fatalf("favorites after move = %+v", favs)
	}
	e.expect(e.do("GET", "/v1/recent", nil, &recent), 200)
	if len(recent) != 2 || recent[0].Path != "/disk/papers/a.txt" {
		t.Fatalf("recent after move = %+v", recent)
	}

	// ...and go away when it's trashed.
	e.expect(e.do("POST", "/v1/fs/delete", map[string]string{"path": "/disk/papers/a.txt"}, nil), 200)
	e.expect(e.do("GET", "/v1/favorites", nil, &favs), 200)
	e.expect(e.do("GET", "/v1/recent", nil, &recent), 200)
	if len(favs) != 1 || len(recent) != 1 {
		t.Fatalf("after trash: favorites %+v, recent %+v", favs, recent)
	}

	e.expect(e.do("DELETE", "/v1/favorites?path=/disk/papers", nil, nil), 204)
	e.expect(e.do("DELETE", "/v1/recent", nil, nil), 204)
	e.expect(e.do("GET", "/v1/favorites", nil, &favs), 200)
	e.expect(e.do("GET", "/v1/recent", nil, &recent), 200)
	if len(favs) != 0 || len(recent) != 0 {
		t.Fatalf("after clearing: favorites %+v, recent %+v", favs, recent)
	}
}

func TestThumbnails(t *testing.T) {
	e := newEnv(t)
	e.setUp()
	e.mount("disk", false)
	img := image.NewNRGBA(image.Rect(0, 0, 600, 300))
	var buf bytes.Buffer
	png.Encode(&buf, img)
	plain := e.upload("/disk/a.png", buf.Bytes(), nil)
	enc := e.upload("/disk/b.png", buf.Bytes(), ptr(true))
	e.upload("/disk/notes.txt", []byte("hi"), nil)

	thumbOf := func(p string, size int) (*http.Response, image.Image) {
		t.Helper()
		resp := e.do("GET", fmt.Sprintf("/v1/fs/thumb?path=%s&size=%d", p, size), nil, nil)
		if resp.StatusCode != 200 {
			return resp, nil
		}
		im, err := jpeg.Decode(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp, im
	}
	resp, im := thumbOf("/disk/a.png", 128)
	if im == nil || im.Bounds().Dx() != 128 || im.Bounds().Dy() != 64 || resp.Header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("plain thumb: %d %v", resp.StatusCode, im)
	}
	if _, im := thumbOf("/disk/b.png", 256); im == nil || im.Bounds().Dx() != 256 {
		t.Fatal("encrypted thumb")
	}
	if _, err := os.Stat(e.srv.thumbPath(plain.Path, plain.Version, 128)); err != nil {
		t.Fatalf("plain thumb not cached: %v", err)
	}
	if _, err := os.Stat(e.srv.thumbPath(enc.Path, enc.Version, 256)); !os.IsNotExist(err) {
		t.Fatalf("encrypted thumb cached on disk: %v", err)
	}
	if resp, _ := thumbOf("/disk/notes.txt", 128); resp.StatusCode != 415 {
		t.Fatalf("text: %d", resp.StatusCode)
	}
	if resp, _ := thumbOf("/disk/a.png", 100); resp.StatusCode != 400 {
		t.Fatalf("bad size: %d", resp.StatusCode)
	}
	e.expect(e.do("POST", "/v1/encryption/lock", nil, nil), 204)
	if resp, _ := thumbOf("/disk/b.png", 512); resp.StatusCode != 423 {
		t.Fatalf("locked: %d", resp.StatusCode)
	}
	if _, im := thumbOf("/disk/a.png", 128); im == nil {
		t.Fatal("cached plain thumb unavailable while locked")
	}
}

func TestWebDAV(t *testing.T) {
	e := newEnv(t)
	e.setUp()
	e.mount("disk", false)
	e.expect(e.do("POST", "/v1/fs/mkdir", map[string]string{"path": "/disk/private"}, nil), 204)
	e.expect(e.do("PUT", "/v1/fs/policy", map[string]any{"path": "/disk/private", "encrypt": true}, nil), 204)

	var ap struct{ ID, Password string }
	e.expect(e.do("POST", "/v1/app-passwords", map[string]string{"name": "Phone"}, &ap), 201)
	e.expect(e.do("POST", "/v1/app-passwords", map[string]string{"name": " "}, nil), 400)

	dav := func(method, p string, body []byte, pass string, hdr ...string) (*http.Response, []byte) {
		t.Helper()
		req, _ := http.NewRequest(method, e.ts.URL+"/dav"+p, bytes.NewReader(body))
		if pass != "" {
			req.SetBasicAuth("anyone", pass)
		}
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp, b
	}
	if resp, _ := dav("PROPFIND", "/", nil, ""); resp.StatusCode != 401 || resp.Header.Get("WWW-Authenticate") == "" {
		t.Fatalf("no auth: %d", resp.StatusCode)
	}
	if resp, _ := dav("PROPFIND", "/", nil, "wrong"); resp.StatusCode != 401 {
		t.Fatalf("wrong pass: %d", resp.StatusCode)
	}
	// Wrong app passwords get limited on their own counter; the right one
	// and the web sign-in keep working.
	for i := 0; i < 40; i++ {
		dav("PROPFIND", "/", nil, "wrong")
	}
	if resp, _ := dav("PROPFIND", "/", nil, "wrong"); resp.StatusCode != 429 || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("after many wrong passwords: %d", resp.StatusCode)
	}
	if resp, _ := dav("PROPFIND", "/", nil, ap.Password, "Depth", "0"); resp.StatusCode != 207 {
		t.Fatalf("right password while limited: %d", resp.StatusCode)
	}
	if !e.srv.limiter.Allow(e.srv.clientIP(httptest.NewRequest("GET", "/", nil))) {
		t.Fatal("WebDAV failures spilled into the sign-in limiter")
	}
	e.srv.davLimiter = newLimiter(30, 15*time.Minute)
	resp, body := dav("PROPFIND", "/", nil, ap.Password, "Depth", "1")
	if resp.StatusCode != 207 || !strings.Contains(string(body), "/dav/disk/") {
		t.Fatalf("PROPFIND /: %d %s", resp.StatusCode, body)
	}

	data := pattern(200_000)
	if resp, b := dav("PUT", "/disk/private/clip.bin", data, ap.Password); resp.StatusCode != 201 {
		t.Fatalf("PUT: %d %s", resp.StatusCode, b)
	}
	var ent vfs.Entry
	e.expect(e.do("GET", "/v1/fs/stat?path=/disk/private/clip.bin", nil, &ent), 200)
	if !ent.Encrypted || ent.Size != int64(len(data)) {
		t.Fatalf("stored: %+v", ent)
	}
	// macOS/Windows housekeeping files work for the client but stay off the drive.
	for _, junk := range []string{"/disk/._clip.bin", "/disk/private/.DS_Store", "/disk/Thumbs.db"} {
		if resp, b := dav("PUT", junk, []byte("meta"), ap.Password); resp.StatusCode != 201 {
			t.Fatalf("PUT %s: %d %s", junk, resp.StatusCode, b)
		}
		if resp, b := dav("GET", junk, nil, ap.Password); resp.StatusCode != 200 || string(b) != "meta" {
			t.Fatalf("GET %s: %d %q", junk, resp.StatusCode, b)
		}
		e.expect(e.do("GET", "/v1/fs/stat?path="+junk, nil, nil), 404)
	}
	if _, b := dav("PROPFIND", "/disk/", nil, ap.Password, "Depth", "1"); strings.Contains(string(b), "Thumbs.db") {
		t.Fatal("junk shows in listings")
	}
	if resp, _ := dav("MOVE", "/disk/._clip.bin", nil, ap.Password, "Destination", e.ts.URL+"/dav/disk/._clip2.bin"); resp.StatusCode/100 != 2 {
		t.Fatalf("MOVE junk: %d", resp.StatusCode)
	}
	if resp, _ := dav("DELETE", "/disk/._clip2.bin", nil, ap.Password); resp.StatusCode != 204 {
		t.Fatalf("DELETE junk: %d", resp.StatusCode)
	}
	if resp, _ := dav("GET", "/disk/._clip2.bin", nil, ap.Password); resp.StatusCode != 404 {
		t.Fatalf("deleted junk still there: %d", resp.StatusCode)
	}
	resp, got := dav("GET", "/disk/private/clip.bin", nil, ap.Password, "Range", "bytes=100000-100099")
	if resp.StatusCode != 206 || !bytes.Equal(got, data[100000:100100]) {
		t.Fatalf("range GET: %d, %d bytes", resp.StatusCode, len(got))
	}
	if resp, _ := dav("MKCOL", "/disk/new", nil, ap.Password); resp.StatusCode != 201 {
		t.Fatalf("MKCOL: %d", resp.StatusCode)
	}
	if resp, _ := dav("MOVE", "/disk/private/clip.bin", nil, ap.Password, "Destination", e.ts.URL+"/dav/disk/new/clip.bin"); resp.StatusCode != 201 {
		t.Fatalf("MOVE: %d", resp.StatusCode)
	}
	if resp, _ := dav("DELETE", "/disk/new", nil, ap.Password); resp.StatusCode != 204 {
		t.Fatalf("DELETE: %d", resp.StatusCode)
	}
	var items []vfs.TrashItem
	e.expect(e.do("GET", "/v1/trash", nil, &items), 200)
	if len(items) != 1 || items[0].Path != "/disk/new" {
		t.Fatalf("WebDAV delete didn't go to the trash: %+v", items)
	}

	var aps []appPasswordJSON
	e.expect(e.do("GET", "/v1/app-passwords", nil, &aps), 200)
	if len(aps) != 1 || aps[0].LastUsedAt == nil || aps[0].Password != "" {
		t.Fatalf("app passwords = %+v", aps)
	}
	e.expect(e.do("DELETE", "/v1/app-passwords/"+ap.ID, nil, nil), 204)
	if resp, _ := dav("PROPFIND", "/", nil, ap.Password); resp.StatusCode != 401 {
		t.Fatalf("revoked password still works: %d", resp.StatusCode)
	}

}

func TestJobs(t *testing.T) {
	e := startEnv(t, t.TempDir())
	e.setUp()
	e.mount("disk", false)
	other := filepath.Join(e.dir, "other")
	os.MkdirAll(other, 0o700)
	e.expect(e.do("POST", "/v1/mounts", map[string]any{"name": "other", "type": "local", "root": other}, nil), 201)
	data := pattern(5000)
	e.upload("/disk/docs/a.bin", data, ptr(true))

	type job struct {
		ID       string `json:"id"`
		State    string `json:"state"`
		Reason   string `json:"reason"`
		Progress struct {
			Items, ItemsDone int
			Skipped          []struct{ Path, Why string }
		} `json:"progress"`
	}
	wait := func(id string) job {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			var js []job
			e.expect(e.do("GET", "/v1/jobs", nil, &js), 200)
			for _, j := range js {
				if j.ID == id && j.State != "queued" && j.State != "running" {
					return j
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("job %s never finished: %+v", id, js)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	var j job
	e.expect(e.do("POST", "/v1/jobs/transfer", map[string]any{
		"move": true, "items": []map[string]any{{"from": "/disk/docs", "to": "/other/docs"}},
	}, &j), 201)
	if j = wait(j.ID); j.State != "done" || j.Progress.ItemsDone != 1 {
		t.Fatalf("move job: %+v", j)
	}
	var st vfs.Entry
	e.expect(e.do("GET", "/v1/fs/stat?path=/other/docs/a.bin", nil, &st), 200)
	if !st.Encrypted || st.Size != int64(len(data)) {
		t.Fatalf("moved file: %+v", st)
	}
	e.expect(e.do("GET", "/v1/fs/stat?path=/disk/docs", nil, nil), 404)

	// A source that's gone by its turn is skipped and listed.
	e.expect(e.do("POST", "/v1/jobs/transfer", map[string]any{
		"items": []map[string]any{{"from": "/disk/nope", "to": "/other/nope"}},
	}, &j), 201)
	if j = wait(j.ID); j.State != "done" || len(j.Progress.Skipped) != 1 || j.Progress.Skipped[0].Path != "/disk/nope" || j.Progress.Skipped[0].Why != "gone" {
		t.Fatalf("job with a missing source: %+v", j)
	}

	// A taken destination fails for good, with a reason.
	e.expect(e.do("POST", "/v1/jobs/transfer", map[string]any{
		"items": []map[string]any{{"from": "/other/docs/a.bin", "to": "/other/docs"}},
	}, &j), 201)
	if j = wait(j.ID); j.State != "failed" || j.Reason == "" {
		t.Fatalf("failing job: %+v", j)
	}
	e.expect(e.do("POST", "/v1/jobs/"+j.ID+"/retry", nil, nil), 200)
	wait(j.ID)
	e.expect(e.do("DELETE", "/v1/jobs/"+j.ID, nil, nil), 204)
	e.expect(e.do("DELETE", "/v1/jobs/"+j.ID, nil, nil), 404)
	e.expect(e.do("DELETE", "/v1/jobs", nil, nil), 204)
	var js []job
	e.expect(e.do("GET", "/v1/jobs", nil, &js), 200)
	if len(js) != 0 {
		t.Fatalf("after clear: %+v", js)
	}
	e.expect(e.do("POST", "/v1/jobs/transfer", map[string]any{"items": []any{}}, nil), 400)
}

func TestZipDownload(t *testing.T) {
	e := startEnv(t, t.TempDir())
	e.setUp()
	e.mount("disk", false)
	a, b := pattern(3000), pattern(70_000)
	e.upload("/disk/pics/a.txt", a, ptr(false))
	e.upload("/disk/pics/sub/b.bin", b, ptr(true))
	e.upload("/disk/c.txt", []byte("c"), ptr(false))

	read := func(paths ...string) (string, map[string][]byte) {
		t.Helper()
		var link struct{ URL, Name string }
		e.expect(e.do("POST", "/v1/fs/zip", map[string]any{"paths": paths}, &link), 200)
		resp, body := e.get(link.URL)
		if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/zip" {
			t.Fatalf("zip: %d %s", resp.StatusCode, body)
		}
		zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
		if err != nil {
			t.Fatal(err)
		}
		out := map[string][]byte{}
		for _, f := range zr.File {
			rc, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			out[f.Name], _ = io.ReadAll(rc)
			rc.Close()
		}
		return link.Name, out
	}

	name, files := read("/disk/pics")
	if name != "pics.zip" || !bytes.Equal(files["pics/a.txt"], a) || !bytes.Equal(files["pics/sub/b.bin"], b) {
		t.Fatalf("folder zip %q: %v", name, slices.Collect(maps.Keys(files)))
	}
	name, files = read("/disk/pics", "/disk/c.txt")
	if name != "disk.zip" || string(files["c.txt"]) != "c" || files["pics/a.txt"] == nil {
		t.Fatalf("multi zip %q: %v", name, slices.Collect(maps.Keys(files)))
	}

	// Encrypted files are skipped (and listed) while locked.
	e.expect(e.do("POST", "/v1/encryption/lock", nil, nil), 204)
	_, files = read("/disk/pics")
	if files["pics/sub/b.bin"] != nil || !bytes.Contains(files["xzdrive-skipped.txt"], []byte("/disk/pics/sub/b.bin")) {
		t.Fatalf("locked zip: %v", slices.Collect(maps.Keys(files)))
	}
	e.expect(e.do("POST", "/v1/fs/zip", map[string]any{"paths": []string{"/disk"}}, nil), 400)
	e.expect(e.do("POST", "/v1/fs/zip", map[string]any{"paths": []string{"/disk/nope"}}, nil), 404)
}

func TestBackups(t *testing.T) {
	e := newEnv(t)
	e.setUp()
	e.mount("disk", true) // drive encryption must not wrap backups
	var enc struct {
		State      string `json:"state"`
		AutoUnlock bool   `json:"autoUnlock"`
		KeyDir     string `json:"keyDir"`
	}
	e.expect(e.do("GET", "/v1/encryption", nil, &enc), 200)
	if enc.State != "unlocked" || !enc.AutoUnlock || enc.KeyDir != filepath.Join(e.dir, "keys") {
		t.Fatalf("encryption = %+v", enc)
	}
	e.upload("/disk/a.txt", []byte("hello"), nil)

	type settings struct {
		Backup backup.Settings `json:"backup"`
		Jobs   JobSettings     `json:"jobs"`
	}
	var got settings
	e.expect(e.do("GET", "/v1/settings", nil, &got), 200)
	if !got.Backup.Enabled || !got.Backup.Server || got.Backup.Keep != 14 || got.Jobs.MaxAttempts != jobs.DefaultMaxAttempts {
		t.Fatalf("default settings = %+v", got)
	}
	want := settings{
		Backup: backup.Settings{Enabled: true, EveryHours: 12, Keep: 1, Server: true, Drives: []string{"/disk/backups/"}},
		Jobs:   JobSettings{MaxAttempts: 3},
	}
	e.expect(e.do("PUT", "/v1/settings", want, &got), 200)
	if !slices.Equal(got.Backup.Drives, []string{"/disk/backups"}) || got.Jobs.MaxAttempts != 3 || e.srv.jobs.MaxAttempts != 3 {
		t.Fatalf("saved settings = %+v", got)
	}
	bad := want
	bad.Backup.Keep = 0
	e.expect(e.do("PUT", "/v1/settings", bad, nil), 400)
	bad = want
	bad.Backup.Drives = []string{"/nowhere/x"}
	e.expect(e.do("PUT", "/v1/settings", bad, nil), 400)

	names := func(dir string) []string {
		t.Helper()
		es, _ := os.ReadDir(dir)
		var out []string
		for _, e := range es {
			if strings.HasSuffix(e.Name(), ".backup.xzd") {
				out = append(out, e.Name())
			}
		}
		return out
	}
	run := func() {
		t.Helper()
		var j jobs.View
		e.expect(e.do("POST", "/v1/backups/run", map[string]any{}, &j), 201)
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			v, err := e.srv.jobs.Get(e.ctx, j.ID)
			if err != nil {
				t.Fatal(err)
			}
			if v.State == store.JobDone {
				return
			}
			if v.State == store.JobFailed || time.Now().After(deadline) {
				t.Fatalf("backup job: %+v", v)
			}
		}
	}
	run()
	first := filepath.Join(t.TempDir(), "first.backup.xzd")
	if err := os.Link(filepath.Join(e.dir, "backups", names(filepath.Join(e.dir, "backups"))[0]), first); err != nil {
		t.Fatal(err)
	}
	// A newer passphrase: older backups still open with the new kit.
	var changed struct{ RecoveryKit string }
	e.expect(e.do("PUT", "/v1/encryption/passphrase", map[string]any{"oldPassphrase": testPass, "newPassphrase": "a newer passphrase"}, &changed), 200)
	time.Sleep(1100 * time.Millisecond) // backup names have one-second resolution
	run()

	// keep=1: one backup in each place, named as a backup, not encrypted
	// again by the drive.
	serverDir := filepath.Join(e.dir, "backups")
	srvFiles, driveFiles := names(serverDir), names(filepath.Join(e.dataDir, "backups"))
	if len(srvFiles) != 1 || !slices.Equal(srvFiles, driveFiles) {
		t.Fatalf("server %v, drive %v", srvFiles, driveFiles)
	}
	raw, err := os.ReadFile(filepath.Join(e.dataDir, "backups", driveFiles[0]))
	if err != nil || !bytes.HasPrefix(raw, []byte("XZDBAK")) {
		t.Fatalf("drive copy starts %q, %v", raw[:min(8, len(raw))], err)
	}

	var status struct {
		Targets map[string]backup.TargetStatus `json:"targets"`
		NextAt  *time.Time                     `json:"nextAt"`
	}
	e.expect(e.do("GET", "/v1/backups", nil, &status), 200)
	if ts := status.Targets["server"]; ts.File != srvFiles[0] || ts.Error != "" || status.NextAt == nil {
		t.Fatalf("status = %+v", status)
	}

	var v backup.Verified
	for _, tg := range []string{"server", "/disk/backups"} {
		e.expect(e.do("POST", "/v1/backups/verify", map[string]any{"target": tg}, &v), 200)
		if !v.OK || !v.SameServerKey || v.File != srvFiles[0] {
			t.Fatalf("verify %s = %+v", tg, v)
		}
	}
	// A damaged backup is reported, not served as an error.
	raw[len(raw)-5] ^= 0xff
	if err := os.WriteFile(filepath.Join(serverDir, srvFiles[0]), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	v = backup.Verified{}
	e.expect(e.do("POST", "/v1/backups/verify", map[string]any{"target": "server"}, &v), 200)
	if v.OK || v.Error == "" {
		t.Fatalf("verify damaged = %+v", v)
	}
	e.expect(e.do("POST", "/v1/backups/verify", map[string]any{"target": "/elsewhere"}, nil), 404)

	// Restore into a fresh data folder.
	file := filepath.Join(e.dataDir, "backups", driveFiles[0])
	to := t.TempDir()
	o := backup.RestoreOptions{DataDir: to, KeyDir: filepath.Join(to, "keys"), DBPath: filepath.Join(to, "db.sqlite"), Passphrase: []byte("wrong")}
	if _, err := backup.Restore(e.ctx, file, o); err == nil {
		t.Fatal("restored with a wrong passphrase")
	}
	o.Passphrase = []byte("a newer passphrase")
	m, err := backup.Restore(e.ctx, file, o)
	if err != nil {
		t.Fatal(err)
	}
	if m.AppVersion != "test" || m.CreatedAt.IsZero() {
		t.Fatalf("manifest = %+v", m)
	}
	if _, err := backup.Restore(e.ctx, file, o); !errors.Is(err, backup.ErrExists) {
		t.Fatalf("restore over a database: %v", err)
	}
	wantKey, _ := os.ReadFile(filepath.Join(e.dir, "keys", "server.key"))
	gotKey, err := os.ReadFile(filepath.Join(to, "keys", "server.key"))
	if err != nil || !bytes.Equal(gotKey, wantKey) {
		t.Fatalf("restored server.key differs: %v", err)
	}
	st, err := store.Open(o.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	ms, _ := st.ListMounts(e.ctx)
	hits, _ := st.SearchNames(e.ctx, "a.txt", 10)
	js, _ := st.ListJobs(e.ctx, 50)
	_, loginErr := st.GetMeta(e.ctx, "login.hash")
	st.Close()
	if len(ms) != 1 || ms[0].Name != "disk" || len(hits) != 0 || len(js) != 0 || loginErr != nil {
		t.Fatalf("restored db: mounts %v, index %v, jobs %d, login %v", ms, hits, len(js), loginErr)
	}

	// The restored state opens with the passphrase and serves the drive.
	e2 := startEnv(t, to)
	e2.expect(e2.do("POST", "/v1/session", map[string]any{"password": testPassword}, nil), 204)
	e2.expect(e2.do("POST", "/v1/encryption/unlock", map[string]any{"passphrase": "a newer passphrase"}, nil), 204)
	var l struct{ Entries []vfs.Entry }
	e2.expect(e2.do("GET", "/v1/fs/list?path=/disk", nil, &l), 200)
	if !slices.ContainsFunc(l.Entries, func(x vfs.Entry) bool { return x.Name == "a.txt" }) {
		t.Fatalf("restored listing = %+v", l.Entries)
	}

	// The first backup, made before the passphrase changed, opens with the
	// old passphrase, or with the newer kit and passphrase (which then
	// becomes the restored one).
	o = backup.RestoreOptions{DataDir: t.TempDir(), Passphrase: []byte("a newer passphrase")}
	o.KeyDir = filepath.Join(o.DataDir, "keys")
	if _, err := backup.Restore(e.ctx, first, o); err == nil {
		t.Fatal("old backup opened with the newer passphrase alone")
	}
	o.Kit = changed.RecoveryKit
	if _, err := backup.Restore(e.ctx, first, o); err != nil {
		t.Fatal(err)
	}
	st, err = store.Open(filepath.Join(o.DataDir, "xzdrive.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	sealed, _ := st.GetMeta(e.ctx, keys.MetaPassphrase)
	st.Close()
	if _, wantSealed, _ := keys.OpenKit(changed.RecoveryKit, o.Passphrase); !bytes.Equal(sealed, wantSealed) {
		t.Fatal("restored database keeps the old passphrase")
	}
	o.Kit, o.Passphrase, o.Force = "", []byte(testPass), true
	if _, err := backup.Restore(e.ctx, first, o); err != nil {
		t.Fatalf("old passphrase, forced: %v", err)
	}
	if m, _ := filepath.Glob(filepath.Join(o.DataDir, "xzdrive.sqlite.before-restore-*")); len(m) != 1 {
		t.Fatalf("kept aside: %v", m)
	}
	// A fresh server can be set up from the backup in the web app.
	e3 := newEnv(t)
	restoreReq := func(token, pass, kit string) *http.Response {
		t.Helper()
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		mw.WriteField("setupToken", token)
		mw.WriteField("passphrase", pass)
		if kit != "" {
			mw.WriteField("recoveryKit", kit)
		}
		fw, _ := mw.CreateFormFile("file", "x.backup.xzd")
		data, _ := os.ReadFile(file)
		fw.Write(data)
		mw.Close()
		req, _ := http.NewRequest("POST", e3.ts.URL+"/v1/setup/restore", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		resp, err := e3.c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		resp.Body = io.NopCloser(bytes.NewReader(raw))
		return resp
	}
	e3.expect(restoreReq("wrong token", "a newer passphrase", ""), 403)
	e3.expect(restoreReq(testToken, "wrong passphrase", ""), 401)
	// The whole saved kit file works too, not only the kit line.
	e3.expect(restoreReq(testToken, "a newer passphrase", "xzdrive recovery kit\n\n"+changed.RecoveryKit+"\n"), 200)
	var stat struct{ Encryption string }
	e3.expect(e3.do("GET", "/v1/status", nil, &stat), 200)
	if stat.Encryption != "unlocked" {
		t.Fatalf("after restore: %+v", stat)
	}
	l.Entries = nil
	e3.expect(e3.do("GET", "/v1/fs/list?path=/disk", nil, &l), 200)
	if !slices.ContainsFunc(l.Entries, func(x vfs.Entry) bool { return x.Name == "a.txt" }) {
		t.Fatalf("listing after web restore = %+v", l.Entries)
	}
	if k, _ := os.ReadFile(filepath.Join(e3.dir, "keys", "server.key")); !bytes.Equal(k, wantKey) {
		t.Fatal("server.key not restored")
	}
	e3.expect(restoreReq(testToken, "a newer passphrase", ""), 409)
	e3.expect(e3.do("DELETE", "/v1/session", nil, nil), 204)
	e3.expect(e3.do("POST", "/v1/session", map[string]string{"password": testPassword}, nil), 204)
}

func TestRenameMount(t *testing.T) {
	e := newEnv(t)
	e.setUp()
	e.mount("disk", false)
	e.expect(e.do("POST", "/v1/fs/mkdir", map[string]string{"path": "/disk/docs"}, nil), 204)
	e.expect(e.do("PUT", "/v1/fs/policy", map[string]any{"path": "/disk/docs", "encrypt": true}, nil), 204)
	e.upload("/disk/docs/a.txt", []byte("hello"), nil)
	e.upload("/disk/old.txt", []byte("bye"), nil)
	e.expect(e.do("POST", "/v1/favorites", map[string]string{"path": "/disk/docs"}, nil), 200)
	e.expect(e.do("POST", "/v1/fs/delete", map[string]string{"path": "/disk/old.txt"}, nil), 200)
	type settings struct {
		Backup backup.Settings `json:"backup"`
		Jobs   JobSettings     `json:"jobs"`
	}
	var set settings
	e.expect(e.do("GET", "/v1/settings", nil, &set), 200)
	set.Backup.Drives = []string{"/disk/backups"}
	e.expect(e.do("PUT", "/v1/settings", set, nil), 200)

	// Bad or taken names.
	e.expect(e.do("PATCH", "/v1/mounts/disk", map[string]any{"name": "bad/name"}, nil), 400)
	e.expect(e.do("POST", "/v1/mounts", map[string]any{"name": "other", "type": "local", "root": t.TempDir()}, nil), 201)
	e.expect(e.do("PATCH", "/v1/mounts/disk", map[string]any{"name": "other"}, nil), 409)
	e.expect(e.do("PATCH", "/v1/mounts/nope", map[string]any{"name": "x"}, nil), 404)

	// Not while an upload to it is unfinished.
	var up sessionResp
	e.expect(e.do("POST", "/v1/uploads", map[string]any{"path": "/disk/big.bin", "size": 10}, &up), 201)
	e.expect(e.do("PATCH", "/v1/mounts/disk", map[string]any{"name": "box"}, nil), 409)
	e.expect(e.do("DELETE", "/v1/uploads/"+up.ID, nil, nil), 204)

	var m mountJSON
	e.expect(e.do("PATCH", "/v1/mounts/disk", map[string]any{"name": "box"}, &m), 200)
	if m.Name != "box" || !m.Available {
		t.Fatalf("renamed = %+v", m)
	}
	e.expect(e.do("GET", "/v1/fs/list?path=/disk", nil, nil), 404)
	var list struct{ Entries []vfs.Entry }
	e.expect(e.do("GET", "/v1/fs/list?path=/box/docs", nil, &list), 200)
	if len(list.Entries) != 1 || list.Entries[0].Path != "/box/docs/a.txt" || !list.Entries[0].Encrypted {
		t.Fatalf("list = %+v", list)
	}
	var pol map[string]any
	e.expect(e.do("GET", "/v1/fs/policy?path=/box/docs", nil, &pol), 200)
	if pol["encrypt"] != true || pol["source"] != "folder" || pol["from"] != "/box/docs" {
		t.Fatalf("policy = %v", pol)
	}
	var favs []vfs.Favorite
	e.expect(e.do("GET", "/v1/favorites", nil, &favs), 200)
	if len(favs) != 1 || favs[0].Path != "/box/docs" {
		t.Fatalf("favorites = %+v", favs)
	}
	var trash []vfs.TrashItem
	e.expect(e.do("GET", "/v1/trash", nil, &trash), 200)
	if len(trash) != 1 || trash[0].Path != "/box/old.txt" {
		t.Fatalf("trash = %+v", trash)
	}
	e.expect(e.do("GET", "/v1/settings", nil, &set), 200)
	if !slices.Equal(set.Backup.Drives, []string{"/box/backups"}) {
		t.Fatalf("backup destinations = %v", set.Backup.Drives)
	}
	var data []byte
	if data, _ = os.ReadFile(filepath.Join(e.dataDir, "old.txt")); data != nil {
		t.Fatal("old.txt should be in the trash, not back")
	}
	// Same name again is a no-op.
	e.expect(e.do("PATCH", "/v1/mounts/box", map[string]any{"name": "box"}, nil), 200)
}

func TestMentionsMount(t *testing.T) {
	for _, c := range []struct {
		params string
		want   bool
	}{
		{`{"items":["/disk/a"],"dest":"/x"}`, true},
		{`{"path":"/disk"}`, true},
		{`{"path":"/diskette/a"}`, false},
		{`{"path":"/other/disk/a"}`, false},
	} {
		if got := mentionsMount(c.params, "disk"); got != c.want {
			t.Errorf("%s: got %v", c.params, got)
		}
	}
}

func TestMountUsage(t *testing.T) {
	e := newEnv(t)
	e.setUp()
	e.mount("disk", false)
	var ms []mountJSON
	e.expect(e.do("GET", "/v1/mounts", nil, &ms), 200)
	if len(ms) != 1 || ms[0].Usage == nil || ms[0].Usage.Free == nil || ms[0].Usage.Total == nil {
		t.Fatalf("mounts = %+v, want a local drive with total and free space", ms)
	}
	if *ms[0].Usage.Free <= 0 || *ms[0].Usage.Free > *ms[0].Usage.Total {
		t.Fatalf("usage = total %d, free %d", *ms[0].Usage.Total, *ms[0].Usage.Free)
	}
}

// slowAbout answers About only when told to.
type slowAbout struct {
	backend.Backend
	calls   atomic.Int32
	release chan struct{}
}

func (s *slowAbout) About(ctx context.Context) (backend.Usage, error) {
	s.calls.Add(1)
	<-s.release
	n := int64(42)
	return backend.Usage{Free: &n}, nil
}

func TestUsageCacheSlowProvider(t *testing.T) {
	b := &slowAbout{release: make(chan struct{})}
	m := &vfs.Mount{ID: 7, Name: "slow", B: b}
	var c usageCache
	// The provider hasn't answered: no value yet, and listing doesn't wait long.
	start := time.Now()
	if u := c.get(context.Background(), m, 50*time.Millisecond); u != nil {
		t.Fatalf("got %+v before the provider answered", u)
	}
	if time.Since(start) > time.Second {
		t.Fatal("waited for a slow provider")
	}
	// A second listing meanwhile doesn't ask again.
	c.get(context.Background(), m, 10*time.Millisecond)
	close(b.release)
	if u := c.get(context.Background(), m, time.Second); u == nil || u.Free == nil || *u.Free != 42 {
		t.Fatalf("got %+v, want free 42", u)
	}
	// Fresh: answered from the cache.
	c.get(context.Background(), m, time.Second)
	if n := b.calls.Load(); n != 1 {
		t.Fatalf("About called %d times, want 1", n)
	}
}

func TestWebURL(t *testing.T) {
	for _, c := range []struct {
		origins []string
		public  string
		want    string
	}{
		{[]string{"https://drive.example.com", "http://localhost:5173"}, "https://api.example.com", "https://drive.example.com"},
		{nil, "https://drive.example.com", "https://drive.example.com"}, // web app on the API's origin
		{nil, "", ""},
	} {
		s := &Server{cfg: Config{AllowedOrigins: c.origins, PublicURL: c.public}}
		if got := s.webURL(); got != c.want {
			t.Errorf("webURL(%v, %q) = %q, want %q", c.origins, c.public, got, c.want)
		}
	}
}
