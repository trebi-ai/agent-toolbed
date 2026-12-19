package harness

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	agentwire "github.com/trebi-ai/agent-wire"
)

func TestFactsSkillFolders(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	f := NewFacts(home, "darwin", nil)
	folders := f.SkillFolders()
	byPath := map[string]SkillFolder{}
	for _, sf := range folders {
		if !filepath.IsAbs(sf.Path) {
			t.Errorf("path %q is not absolute", sf.Path)
		}
		if _, dup := byPath[sf.Path]; dup {
			t.Errorf("path %q is listed twice", sf.Path)
		}
		byPath[sf.Path] = sf
	}
	claude := byPath[filepath.Join(home, ".claude", "skills")]
	for _, id := range []ID{Claude, OpenCode, OMP} {
		if !claude.Reads(id) {
			t.Errorf("~/.claude/skills readers %v miss %s", claude.Readers, id)
		}
	}
	if claude.Own != Claude {
		t.Errorf("~/.claude/skills own = %q, want claude", claude.Own)
	}
	agents := byPath[filepath.Join(home, ".agents", "skills")]
	for _, id := range []ID{Codex, OMP} {
		if !agents.Reads(id) {
			t.Errorf("~/.agents/skills readers %v miss %s", agents.Readers, id)
		}
	}
	codex := byPath[filepath.Join(home, ".codex", "skills")]
	if !slices.Equal(codex.Readers, []ID{Codex}) || codex.Own != Codex {
		t.Errorf("~/.codex/skills = %+v", codex)
	}
}

func TestFactsConfigDirEnv(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	cx := filepath.Join(t.TempDir(), "cx")
	env := map[string]string{"CODEX_HOME": cx}
	f := NewFacts(home, "darwin", func(k string) string { return env[k] })
	if got := f.ConfigDir(Codex); got != cx {
		t.Fatalf("ConfigDir(Codex) = %q, want %q", got, cx)
	}
	if f.Installed(Codex) {
		t.Fatal("Installed(Codex) is true before the folder exists")
	}
	var found bool
	for _, sf := range f.SkillFolders() {
		if sf.Path == filepath.Join(cx, "skills") {
			found = true
			if sf.Own != Codex || !sf.Reads(Codex) {
				t.Fatalf("codex skill folder = %+v", sf)
			}
		}
	}
	if !found {
		t.Fatal("the codex skill folder does not use CODEX_HOME")
	}
	if err := os.MkdirAll(cx, 0o700); err != nil {
		t.Fatal(err)
	}
	if !f.Installed(Codex) || !slices.Contains(f.InstalledIDs(), Codex) {
		t.Fatalf("Installed(Codex) = false after mkdir; ids %v", f.InstalledIDs())
	}
}

func TestFactsMCPFile(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	f := NewFacts(home, "darwin", nil)
	claude, ok := f.MCPFile(Claude)
	if !ok || claude.Path != filepath.Join(home, ".claude.json") || claude.Format != "json" || claude.Key != "mcpServers" {
		t.Fatalf("claude MCP file = %+v, %v", claude, ok)
	}
	if claude.Harness != Claude || claude.Shape != string(agentwire.MCPShapeClaude) {
		t.Fatalf("claude MCP file = %+v", claude)
	}
	desktop, ok := f.MCPFile(ClaudeDesktop)
	want := filepath.Join(home, "Library", "Application Support", "Claude", "claude_desktop_config.json")
	if !ok || desktop.Path != want || desktop.Format != "json" || desktop.Key != "mcpServers" {
		t.Fatalf("desktop MCP file = %+v, %v", desktop, ok)
	}
	if _, ok := f.MCPFile(OMP); ok {
		t.Fatal("MCPFile(OMP) is true")
	}
	cursor, ok := f.MCPFile(Cursor)
	if !ok || cursor.Path != filepath.Join(home, ".cursor", "mcp.json") {
		t.Fatalf("cursor MCP file = %+v, %v", cursor, ok)
	}
}

func TestInstructionPath(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	f := NewFacts(home, "darwin", nil)
	tests := []struct {
		id   ID
		want string
	}{
		{Claude, filepath.Join(home, ".claude", "CLAUDE.md")},
		{Codex, filepath.Join(home, ".codex", "AGENTS.md")},
		{OMP, filepath.Join(home, ".omp", "agent", "AGENTS.md")},
	}
	for _, tt := range tests {
		if got, ok := f.InstructionPath(tt.id); !ok || got != tt.want {
			t.Errorf("InstructionPath(%s) = %q, %v; want %q", tt.id, got, ok, tt.want)
		}
	}
	cx := filepath.Join(t.TempDir(), "cx")
	f = NewFacts(home, "darwin", func(k string) string {
		if k == "CLAUDE_CONFIG_DIR" {
			return cx
		}
		return ""
	})
	if got, ok := f.InstructionPath(Claude); !ok || got != filepath.Join(cx, "CLAUDE.md") {
		t.Fatalf("InstructionPath(Claude) with CLAUDE_CONFIG_DIR = %q, %v", got, ok)
	}
	for _, id := range []ID{Cursor, ClaudeDesktop} {
		if got, ok := f.InstructionPath(id); ok {
			t.Errorf("InstructionPath(%s) = %q, %v; want false", id, got, ok)
		}
	}
}

func TestFactsDedups(t *testing.T) {
	t.Parallel()
	f := NewFacts(t.TempDir(), "darwin", nil)
	for _, id := range IDs() {
		want := false
		if h, ok := id.wire(); ok {
			want = agentwire.SkillDedup(h)
		}
		if got := f.Dedups(id); got != want {
			t.Errorf("Dedups(%s) = %v, want %v", id, got, want)
		}
	}
	if f.Dedups(ClaudeDesktop) {
		t.Error("Dedups(claude-desktop) is true")
	}
}
