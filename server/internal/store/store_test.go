package store

import (
	"context"
	"errors"
	"testing"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func ptr(b bool) *bool { return &b }

func TestMeta(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	if _, err := s.GetMeta(ctx, "k"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	s.SetMeta(ctx, "k", []byte("1"))
	s.SetMeta(ctx, "k", []byte("2"))
	if v, _ := s.GetMeta(ctx, "k"); string(v) != "2" {
		t.Fatalf("got %q", v)
	}
	s.DeleteMeta(ctx, "k")
	if _, err := s.GetMeta(ctx, "k"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestMountsAndCascade(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	m := &Mount{Name: "drive1", Type: "webdav", Config: []byte("sealed")}
	if err := s.CreateMount(ctx, m); err != nil || m.ID == 0 {
		t.Fatal(err)
	}
	if err := s.CreateMount(ctx, &Mount{Name: "drive1", Type: "local", Config: []byte{}}); err == nil {
		t.Fatal("duplicate mount name accepted")
	}
	m.EncryptDefault = true
	if err := s.UpdateMount(ctx, m); err != nil {
		t.Fatal(err)
	}
	ms, _ := s.ListMounts(ctx)
	if len(ms) != 1 || !ms[0].EncryptDefault || string(ms[0].Config) != "sealed" {
		t.Fatalf("%+v", ms)
	}
	s.SetDirPolicy(ctx, m.ID, "a", ptr(true))
	s.PutFile(ctx, m.ID, "a/x", FileInfo{Version: "v", Encrypted: true, PlainSize: 3})
	if err := s.DeleteMount(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	if ps, _ := s.DirPolicies(ctx, m.ID, []string{"a"}); len(ps) != 0 {
		t.Fatal("policy survived mount delete")
	}
	if fs, _ := s.GetFiles(ctx, m.ID, []string{"a/x"}); len(fs) != 0 {
		t.Fatal("cache survived mount delete")
	}
	if err := s.DeleteMount(ctx, m.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestDirPoliciesMoveAndDelete(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	m := &Mount{Name: "m", Type: "local", Config: []byte{}}
	s.CreateMount(ctx, m)
	set := func(p string, v *bool) { s.SetDirPolicy(ctx, m.ID, p, v) }
	set("", ptr(false))
	set("fötos", ptr(true))
	set("fötos/2024", ptr(false))
	set("fötosX", ptr(true)) // sibling with shared prefix must not move
	set("dst", ptr(false))   // replaced by the move

	if err := s.MoveDirPolicies(ctx, m.ID, "fötos", "dst"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.DirPolicies(ctx, m.ID, []string{"", "fötos", "fötos/2024", "fötosX", "dst", "dst/2024"})
	want := map[string]bool{"": false, "fötosX": true, "dst": true, "dst/2024": false}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for k, v := range want {
		if g, ok := got[k]; !ok || g != v {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	set("dst", nil)
	if got, _ := s.DirPolicies(ctx, m.ID, []string{"dst"}); len(got) != 0 {
		t.Fatal("clear failed")
	}
	s.DeleteDirPolicies(ctx, m.ID, "dst")
	if got, _ := s.DirPolicies(ctx, m.ID, []string{"dst/2024", "fötosX"}); len(got) != 1 {
		t.Fatalf("delete subtree: %v", got)
	}
}

func TestFileCache(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	m := &Mount{Name: "m", Type: "local", Config: []byte{}}
	s.CreateMount(ctx, m)
	s.PutFile(ctx, m.ID, "a/1", FileInfo{Version: "v1", Encrypted: true, PlainSize: 10, SHA256: "ab"})
	s.PutFile(ctx, m.ID, "a/1", FileInfo{Version: "v2", PlainSize: 11})
	s.PutFile(ctx, m.ID, "ab", FileInfo{Version: "v"})
	fs, _ := s.GetFiles(ctx, m.ID, []string{"a/1", "ab", "missing"})
	if len(fs) != 2 || fs["a/1"].Version != "v2" || fs["a/1"].Encrypted {
		t.Fatalf("%+v", fs)
	}
	s.DeleteFiles(ctx, m.ID, "a")
	fs, _ = s.GetFiles(ctx, m.ID, []string{"a/1", "ab"})
	if _, ok := fs["a/1"]; ok || len(fs) != 1 {
		t.Fatalf("%+v", fs)
	}
}
