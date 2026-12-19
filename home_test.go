package toolbed

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestDefaultDir(t *testing.T) {
	t.Parallel()
	if got := DefaultDir("/home/a", "/custom"); got != "/custom" {
		t.Fatalf("env set: %q", got)
	}
	if got, want := DefaultDir("/home/a", ""), filepath.Join("/home/a", ".toolbed"); got != want {
		t.Fatalf("env empty: %q, want %q", got, want)
	}
}

func TestHomeEnsureModes(t *testing.T) {
	t.Parallel()
	h := NewHome(filepath.Join(t.TempDir(), ".toolbed"))
	if err := h.Ensure(); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{h.Dir(), h.Managers(), h.Layers(), h.Bin(), h.Backups(), h.Cache(), h.Skills()} {
		st, err := os.Stat(d)
		if err != nil || !st.IsDir() {
			t.Fatalf("%s: %v", d, err)
		}
		if runtime.GOOS != "windows" && st.Mode().Perm() != 0o700 {
			t.Fatalf("%s: mode %v", d, st.Mode().Perm())
		}
	}
	if filepath.Base(h.Config()) != "toolbed.yaml" || filepath.Base(h.Lock()) != "toolbed.lock" {
		t.Fatal("file names")
	}
}

func TestHomeSkills(t *testing.T) {
	t.Parallel()
	h := NewHome(filepath.Join(t.TempDir(), ".toolbed"))
	if got, want := h.Skills(), filepath.Join(h.Dir(), "skills"); got != want {
		t.Fatalf("Skills = %q, want %q", got, want)
	}
	if err := h.Ensure(); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(h.Skills())
	if err != nil || !st.IsDir() {
		t.Fatalf("Skills folder: %v", err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o700 {
		t.Fatalf("mode = %v, want 0700", st.Mode().Perm())
	}
}

func TestHomeInstructions(t *testing.T) {
	t.Parallel()
	h := NewHome(filepath.Join(t.TempDir(), ".toolbed"))
	if got, want := h.Instructions(), filepath.Join(h.Dir(), "instructions", "AGENTS.md"); got != want {
		t.Fatalf("Instructions = %q, want %q", got, want)
	}
	if err := h.Ensure(); err != nil {
		t.Fatal(err)
	}
	// Ensure makes no folder there; the first write makes it.
	if _, err := os.Stat(filepath.Dir(h.Instructions())); !os.IsNotExist(err) {
		t.Fatalf("Ensure made the instructions folder: %v", err)
	}
}

func TestHomePaths(t *testing.T) {
	t.Parallel()
	h := NewHome(filepath.Join(t.TempDir(), ".toolbed"))
	if got, want := h.Sets(), filepath.Join(h.Dir(), "sets"); got != want {
		t.Fatalf("Sets = %q, want %q", got, want)
	}
	if got, want := h.SetDir("web-researcher"), filepath.Join(h.Dir(), "sets", "web-researcher"); got != want {
		t.Fatalf("SetDir = %q, want %q", got, want)
	}
	if got, want := h.MCPAuth(), filepath.Join(h.Dir(), "mcpauth"); got != want {
		t.Fatalf("MCPAuth = %q, want %q", got, want)
	}
	if err := h.Ensure(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(h.MCPAuth()); !os.IsNotExist(err) {
		t.Fatalf("Ensure made %s: %v", h.MCPAuth(), err)
	}
}
