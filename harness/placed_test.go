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

func TestPlacedInstructions(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "cache", "placed.json")
	p, err := LoadPlaced(path)
	if err != nil {
		t.Fatal(err)
	}
	p.SetInstruction(PlacedInstruction{Harness: Codex, Link: "/z/AGENTS.md", Target: "/copy/AGENTS.md"})
	p.SetInstruction(PlacedInstruction{Harness: Claude, Link: "/a/CLAUDE.md", Target: "/copy/AGENTS.md", Copy: true, SHA256: "sha256:aa"})
	// A second record of the same link replaces the first one.
	p.SetInstruction(PlacedInstruction{Harness: Claude, Link: "/a/CLAUDE.md", Target: "/copy/AGENTS.md"})
	if err := p.Save(); err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(first), `"instructions"`) {
		t.Fatalf("the record has no instructions key:\n%s", first)
	}
	if a, z := strings.Index(string(first), `"/a/CLAUDE.md"`), strings.Index(string(first), `"/z/AGENTS.md"`); a < 0 || z < 0 || a > z {
		t.Fatalf("the records are not sorted by link:\n%s", first)
	}
	got, err := LoadPlaced(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, p) {
		t.Fatalf("loaded = %+v, want %+v", got, p)
	}
	if err := got.Save(); err != nil {
		t.Fatal(err)
	}
	if second, err := os.ReadFile(path); err != nil || !bytes.Equal(first, second) {
		t.Fatalf("second save differs:\n%s\n%s\n%v", first, second, err)
	}
	if rec, ok := got.Instruction("/a/CLAUDE.md"); !ok || rec.Harness != Claude || rec.Copy || rec.SHA256 != "" {
		t.Fatalf("Instruction = %+v, %v", rec, ok)
	}
	if _, ok := got.Instruction("/none"); ok {
		t.Fatal("a link with no record is found")
	}
	if !got.DropInstruction("/a/CLAUDE.md") || got.DropInstruction("/a/CLAUDE.md") {
		t.Fatal("DropInstruction result is wrong")
	}
	if len(got.Instructions) != 1 || got.Instructions[0].Harness != Codex {
		t.Fatalf("instructions after the drop = %+v", got.Instructions)
	}

	// A file with no instructions key loads, and a bad record fails.
	if err := os.WriteFile(path, []byte(`{"version": 1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	plain, err := LoadPlaced(path)
	if err != nil || plain.Instructions != nil {
		t.Fatalf("a file with no instructions key: %+v, %v", plain, err)
	}
	if err := os.WriteFile(path, []byte(`{"version": 1, "instructions": [{"harness": "codex", "link": "/z/AGENTS.md", "target": "/copy/AGENTS.md"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadPlaced(path)
	if err != nil || len(loaded.Instructions) != 1 || loaded.Instructions[0].Harness != Codex {
		t.Fatalf("a file with an instructions key: %+v, %v", loaded, err)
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
