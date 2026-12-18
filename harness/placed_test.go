package harness

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestPlacedRoundTrip(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "cache", "placed.json")
	p, err := LoadPlaced(path)
	if err != nil {
		t.Fatal(err)
	}
	if p.Version != 1 || p.Path() != path {
		t.Fatalf("empty placed = %+v", p)
	}
	p.SetSkill(PlacedSkill{Link: "/z/link", Target: "/store/z", Tool: "tool-z", Skill: "z"})
	p.SetSkill(PlacedSkill{Link: "/a/link", Target: "/store/a", Tool: "tool-a", Skill: "a"})
	p.SetMCP(PlacedMCP{Harness: Claude, File: "/home/.claude.json", Name: "mcp-a", Tool: "tool-a", SHA256: "sha256:aa"})
	if err := p.Save(); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 600", fi.Mode().Perm())
	}
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := LoadPlaced(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, p) {
		t.Fatalf("loaded = %+v, want %+v", got, p)
	}
	if err := p.Save(); err != nil {
		t.Fatal(err)
	}
	second, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Fatalf("second save differs:\n%s\n%s", first, second)
	}
	if s, ok := got.Skill("/a/link"); !ok || s.Skill != "a" {
		t.Fatalf("Skill = %+v, %v", s, ok)
	}
	if m, ok := got.MCPEntry(Claude, "mcp-a"); !ok || m.Tool != "tool-a" {
		t.Fatalf("MCPEntry = %+v, %v", m, ok)
	}
	if !got.DropSkill("/a/link") || got.DropSkill("/a/link") {
		t.Fatal("DropSkill result is wrong")
	}
	if !got.DropMCP(Claude, "mcp-a") || got.DropMCP(Claude, "mcp-a") {
		t.Fatal("DropMCP result is wrong")
	}
}

func TestPlacedOwnsLink(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	store := filepath.Join(base, "store")
	if err := os.MkdirAll(filepath.Join(store, "skill"), 0o700); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(base, "links")
	if err := os.MkdirAll(linkDir, 0o700); err != nil {
		t.Fatal(err)
	}
	owned := filepath.Join(linkDir, "owned")
	if err := os.Symlink(filepath.Join(store, "skill"), owned); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink: %v", err)
		}
		t.Fatal(err)
	}
	p, err := LoadPlaced(filepath.Join(base, "placed.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !p.OwnsLink(owned, store) {
		t.Error("a link below the store is not owned")
	}
	other := filepath.Join(base, "other")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(linkDir, "foreign")
	if err := os.Symlink(other, foreign); err != nil {
		t.Fatal(err)
	}
	if p.OwnsLink(foreign, store) {
		t.Error("a link to another folder is owned")
	}
	real := filepath.Join(linkDir, "real")
	if err := os.MkdirAll(real, 0o700); err != nil {
		t.Fatal(err)
	}
	if p.OwnsLink(real, store) {
		t.Error("a real folder is owned")
	}
	p.SetSkill(PlacedSkill{Link: foreign, Target: "/elsewhere", Tool: "tool", Skill: "s"})
	if !p.OwnsLink(foreign, store) {
		t.Error("a recorded link is not owned")
	}
}

func TestPlacedVersion(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "placed.json")
	if err := os.WriteFile(path, []byte(`{"version": 2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPlaced(path); !errors.Is(err, ErrPlacedVersion) {
		t.Fatalf("err = %v, want ErrPlacedVersion", err)
	}
	if err := os.WriteFile(path, []byte(`{`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPlaced(path); err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("parse err = %v, want the file name", err)
	}
}
