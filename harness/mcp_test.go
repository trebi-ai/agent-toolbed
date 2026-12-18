package harness

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/trebi-ai/agent-toolbed/internal/fileedit"
)

func TestMCPApplyClaude(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	p := filepath.Join(home, ".claude.json")
	in := readTestFile(t, filepath.Join("testdata", "mcp", "claude.in.json"))
	mcpWrite(t, p, in)
	cfg, _, placed := mcpTestConfig(t, home, Claude)
	ps, err := cfg.Apply(t.Context(), mcpTestWant())
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 3 {
		t.Fatalf("placements = %+v", ps)
	}
	byName := map[string]MCPPlacement{}
	for _, pl := range ps {
		byName[pl.Name] = pl
	}
	if byName["linear"].State != MCPYours || byName["linear"].Changed {
		t.Fatalf("linear = %+v", byName["linear"])
	}
	for _, n := range []string{"slack-cli", "github-mcp"} {
		if byName[n].State != MCPPlacedOK || !byName[n].Changed || byName[n].Backup == "" {
			t.Fatalf("%s = %+v", n, byName[n])
		}
	}
	golden(t, filepath.Join("mcp", "claude.out.json"), []byte(readTestFile(t, p)))
	if len(placed.MCP) != 2 {
		t.Fatalf("placed = %+v", placed.MCP)
	}
	for _, m := range placed.MCP {
		if m.Harness != Claude || !strings.HasPrefix(m.SHA256, "sha256:") || m.Name == "linear" {
			t.Fatalf("placed entry = %+v", m)
		}
	}
	if err := placed.Save(); err != nil {
		t.Fatal(err)
	}
	quoted, err := json.Marshal(home)
	if err != nil {
		t.Fatal(err)
	}
	escapedHome := string(quoted[1 : len(quoted)-1])
	placedBytes := strings.ReplaceAll(readTestFile(t, placed.Path()), escapedHome, "$HOME")
	placedBytes = strings.ReplaceAll(placedBytes, `\\.claude.json`, "/.claude.json")
	golden(t, filepath.Join("mcp", "claude.placed.json"), []byte(placedBytes))
	ps, err = cfg.Apply(t.Context(), mcpTestWant())
	if err != nil {
		t.Fatal(err)
	}
	for _, pl := range ps {
		if pl.Changed || pl.Backup != "" {
			t.Fatalf("second Apply changed: %+v", pl)
		}
	}
}

func TestMCPApplyEdited(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	p := filepath.Join(home, ".claude.json")
	mcpWrite(t, p, readTestFile(t, filepath.Join("testdata", "mcp", "claude.in.json")))
	cfg, _, placed0 := mcpTestConfig(t, home, Claude)
	if _, err := cfg.Apply(t.Context(), mcpTestWant()); err != nil {
		t.Fatal(err)
	}
	if err := placed0.Save(); err != nil {
		t.Fatal(err)
	}
	text := readTestFile(t, p)
	changed := strings.Replace(text, `"exec","github-mcp"`, `"exec","other"`, 1)
	if changed == text {
		t.Fatalf("test did not edit the entry:\n%s", text)
	}
	mcpWrite(t, p, changed)
	cfg, _, placed := mcpTestConfig(t, home, Claude)
	ps, err := cfg.Apply(t.Context(), mcpTestWant())
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]MCPPlacement{}
	for _, pl := range ps {
		byName[pl.Name] = pl
	}
	if byName["github-mcp"].State != MCPEdited || byName["github-mcp"].Changed {
		t.Fatalf("github-mcp = %+v", byName["github-mcp"])
	}
	if got := readTestFile(t, p); got != changed {
		t.Fatalf("Apply rewrote an edited file:\n%s", got)
	}
	if len(placed.MCP) != 2 {
		t.Fatalf("placed = %+v", placed.MCP)
	}
}

func TestMCPApplyPrune(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	p := filepath.Join(home, ".claude.json")
	mcpWrite(t, p, readTestFile(t, filepath.Join("testdata", "mcp", "claude.in.json")))
	cfg, _, placed0 := mcpTestConfig(t, home, Claude)
	if _, err := cfg.Apply(t.Context(), mcpTestWant()); err != nil {
		t.Fatal(err)
	}
	if err := placed0.Save(); err != nil {
		t.Fatal(err)
	}
	cfg, _, placed := mcpTestConfig(t, home, Claude)
	ps, err := cfg.Apply(t.Context(), mcpTestWant()[:1])
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]MCPPlacement{}
	for _, pl := range ps {
		byName[pl.Name] = pl
	}
	if byName["github-mcp"].State != MCPPlacedOK || !byName["github-mcp"].Changed {
		t.Fatalf("github-mcp = %+v", byName["github-mcp"])
	}
	if byName["linear"].State != MCPYours {
		t.Fatalf("linear = %+v", byName["linear"])
	}
	text := readTestFile(t, p)
	if strings.Contains(text, "github-mcp") || !strings.Contains(text, "slack-cli") || !strings.Contains(text, "linear") {
		t.Fatalf("file after prune:\n%s", text)
	}
	if len(placed.MCP) != 1 || placed.MCP[0].Name != "slack-cli" {
		t.Fatalf("placed = %+v", placed.MCP)
	}
}

func TestMCPApplyOpenCodeJSONC(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	p := filepath.Join(home, ".config", "opencode", "opencode.json")
	in := "// user comment\n{\n  \"mcp\": { \"linear\": { \"type\": \"remote\", \"url\": \"https://mcp.linear.app/mcp\" } }\n}\n"
	mcpWrite(t, p, in)
	cfg, _, placed := mcpTestConfig(t, home, OpenCode)
	ps, err := cfg.Apply(t.Context(), mcpTestWant())
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 2 {
		t.Fatalf("placements = %+v", ps)
	}
	for _, pl := range ps {
		if pl.State != MCPManual || pl.Changed || !strings.Contains(pl.Manual, pl.Name) || pl.Manual == "" {
			t.Fatalf("placement = %+v", pl)
		}
	}
	if got := readTestFile(t, p); got != in {
		t.Fatalf("JSONC file changed:\n%s", got)
	}
	if len(placed.MCP) != 0 {
		t.Fatalf("placed = %+v", placed.MCP)
	}
}

func TestMCPApplyCodexBlock(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	p := filepath.Join(home, ".codex", "config.toml")
	hook := "# >>> toolbed >>> managed; remove with `toolbed hook remove`\n[shell_environment_policy.set]\nPATH = '/usr/bin:/bin'\n# <<< toolbed <<<\n"
	outside := "\n[mcp_servers.linear]\nurl = \"https://mcp.linear.app/mcp\"\n"
	mcpWrite(t, p, hook+outside)
	cfg, _, placed := mcpTestConfig(t, home, Codex)
	want := mcpTestWant()
	ps, err := cfg.Apply(t.Context(), want)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]MCPPlacement{}
	for _, pl := range ps {
		byName[pl.Name] = pl
	}
	if byName["linear"].State != MCPYours {
		t.Fatalf("linear = %+v", byName["linear"])
	}
	if byName["slack-cli"].State != MCPPlacedOK || byName["github-mcp"].State != MCPPlacedOK {
		t.Fatalf("placements = %+v", ps)
	}
	text := readTestFile(t, p)
	if !strings.HasPrefix(text, hook) || strings.Count(text, "[mcp_servers.linear]") != 1 {
		t.Fatalf("file:\n%s", text)
	}
	body, ok := (fileedit.Block{Name: "mcp"}).Body([]byte(text))
	if !ok {
		t.Fatalf("no mcp block:\n%s", text)
	}
	if !strings.Contains(body, "[mcp_servers.slack-cli]") || !strings.Contains(body, "[mcp_servers.github-mcp]") ||
		strings.Contains(body, "[mcp_servers.linear]") {
		t.Fatalf("mcp block:\n%s", body)
	}
	golden(t, filepath.Join("mcp", "codex.out.toml"), []byte(text))
	if len(placed.MCP) != 2 {
		t.Fatalf("placed = %+v", placed.MCP)
	}
	if err := placed.Save(); err != nil {
		t.Fatal(err)
	}
	cfg, _, _ = mcpTestConfig(t, home, Codex)
	ps, err = cfg.Apply(t.Context(), want)
	if err != nil {
		t.Fatal(err)
	}
	for _, pl := range ps {
		if pl.Changed || pl.State != MCPPlacedOK && pl.Name != "linear" {
			t.Fatalf("second Apply = %+v", pl)
		}
	}
}

func TestMCPApplyGrokBlock(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	p := filepath.Join(home, ".grok", "config.toml")
	mcpWrite(t, p, "model = \"grok\"\n")
	cfg, _, placed := mcpTestConfig(t, home, Grok)
	ps, err := cfg.Apply(t.Context(), mcpTestWant())
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 2 || ps[0].State != MCPPlacedOK || ps[1].State != MCPPlacedOK {
		t.Fatalf("placements = %+v", ps)
	}
	text := readTestFile(t, p)
	if !strings.Contains(text, "[mcp_servers.slack-cli]") || !strings.Contains(text, "[mcp_servers.github-mcp]") {
		t.Fatalf("file:\n%s", text)
	}
	if len(placed.MCP) != 2 {
		t.Fatalf("placed = %+v", placed.MCP)
	}
}

func TestMCPApplyDesktopBridge(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	p := filepath.Join(home, "Library", "Application Support", "Claude", "claude_desktop_config.json")
	mcpWrite(t, p, "{}\n")
	cfg, _, _ := mcpTestConfig(t, home, ClaudeDesktop)
	want := []MCPEntry{
		{Name: "linear", Tool: "linear", Command: "/h/.toolbed/bin/toolbed", Args: []string{"mcp", "connect", "linear"}, URL: "https://mcp.linear.app/mcp"},
		{Name: "plain", Tool: "plain", Command: "/h/.toolbed/bin/toolbed", Args: []string{"mcp", "connect", "plain"}, URL: "https://example.com/mcp"},
	}
	ps, err := cfg.Apply(t.Context(), want)
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 2 || !ps[0].Changed || !ps[1].Changed {
		t.Fatalf("placements = %+v", ps)
	}
	text := readTestFile(t, p)
	if strings.Contains(text, "https://") || strings.Count(text, `"command":"/h/.toolbed/bin/toolbed"`) != 2 ||
		!strings.Contains(text, `"mcp","connect","linear"`) || !strings.Contains(text, `"mcp","connect","plain"`) {
		t.Fatalf("file:\n%s", text)
	}
}

func TestMCPRemove(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	p := filepath.Join(home, ".claude.json")
	before := "{\n  \"theme\": \"dark\"\n}\n"
	mcpWrite(t, p, before)
	cfg, _, placed0 := mcpTestConfig(t, home, Claude)
	if _, err := cfg.Apply(t.Context(), mcpTestWant()); err != nil {
		t.Fatal(err)
	}
	if err := placed0.Save(); err != nil {
		t.Fatal(err)
	}
	cfg, _, placed := mcpTestConfig(t, home, Claude)
	ps, err := cfg.Remove(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 2 || !ps[0].Changed {
		t.Fatalf("placements = %+v", ps)
	}
	if got := readTestFile(t, p); got != before {
		t.Fatalf("Remove =\n%s\nwant\n%s", got, before)
	}
	if len(placed.MCP) != 0 {
		t.Fatalf("placed = %+v", placed.MCP)
	}
}

func TestMCPRemoveCodexBlock(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	p := filepath.Join(home, ".codex", "config.toml")
	before := "model = \"o3\"\n"
	mcpWrite(t, p, before)
	cfg, _, placed0 := mcpTestConfig(t, home, Codex)
	if _, err := cfg.Apply(t.Context(), mcpTestWant()); err != nil {
		t.Fatal(err)
	}
	if err := placed0.Save(); err != nil {
		t.Fatal(err)
	}
	cfg, _, _ = mcpTestConfig(t, home, Codex)
	if _, err := cfg.Remove(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := readTestFile(t, p); got != before {
		t.Fatalf("Remove =\n%s\nwant\n%s", got, before)
	}
}

func TestMCPGapOMP(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	ed := fileedit.NewEditor(filepath.Join(home, ".toolbed", "backups"), home, fixedNow)
	cfg := NewMCPConfig(MCPFile{Harness: OMP}, ed, nil)
	ps, err := cfg.Apply(t.Context(), mcpTestWant())
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 1 || ps[0].State != MCPGap || ps[0].Harness != OMP || ps[0].Changed {
		t.Fatalf("Apply = %+v", ps)
	}
	ps, err = cfg.Status(t.Context(), mcpTestWant())
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 1 || ps[0].State != MCPGap {
		t.Fatalf("Status = %+v", ps)
	}
	ps, err = cfg.Remove(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 1 || ps[0].State != MCPGap {
		t.Fatalf("Remove = %+v", ps)
	}
}

func TestMCPTargets(t *testing.T) {
	t.Parallel()
	got := MCPTargets()
	want := []ID{Claude, ClaudeDesktop, Codex, OpenCode, Grok}
	if !slices.Equal(got, want) {
		t.Fatalf("MCPTargets = %v, want %v", got, want)
	}
	if slices.Contains(got, Cursor) || slices.Contains(got, OMP) {
		t.Fatalf("MCPTargets = %v", got)
	}
}

func TestReadMCP(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	for _, d := range []string{".claude", ".cursor", ".config/opencode"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	mcpWrite(t, filepath.Join(home, ".claude.json"), `{"mcpServers":{"slack-cli":{"command":"/h/bin/slack-cli","args":["mcp"]},"linear":{"url":"https://mcp.linear.app/mcp"}}}`)
	mcpWrite(t, filepath.Join(home, ".cursor", "mcp.json"), `{"mcpServers":{"cursor-one":{"command":"/bin/cursor-one"}}}`)
	mcpWrite(t, filepath.Join(home, ".config", "opencode", "opencode.json"), "// comment\n{}\n")
	placed := &Placed{Version: 1, Skills: []PlacedSkill{}, MCP: []PlacedMCP{{Harness: Claude, Name: "slack-cli"}}}
	rows, err := ReadMCP(NewFacts(home, "darwin", nil), placed)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("rows = %+v", rows)
	}
	byKey := map[string]FoundMCP{}
	for _, r := range rows {
		byKey[string(r.Harness)+"/"+r.Name] = r
	}
	if r := byKey["claude/slack-cli"]; !r.Owned || r.Command != "/h/bin/slack-cli" || !slices.Equal(r.Args, []string{"mcp"}) {
		t.Fatalf("claude slack-cli = %+v", r)
	}
	if r := byKey["claude/linear"]; r.Owned || r.URL != "https://mcp.linear.app/mcp" {
		t.Fatalf("claude linear = %+v", r)
	}
	if r, ok := byKey["cursor/cursor-one"]; !ok || r.Owned || r.Command != "/bin/cursor-one" {
		t.Fatalf("cursor row = %+v, %v", r, ok)
	}
}

func readTestFile(t *testing.T, p string) string {
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestMCPApplyURLServerStaysPlaced(t *testing.T) {
	t.Parallel()
	url := "https://mcp.linear.app/mcp"
	want := []MCPEntry{{Name: "linear", Tool: "linear", Command: "/h/.toolbed/bin/toolbed", Args: []string{"mcp", "connect", "linear"}, URL: url}}
	for _, id := range []ID{Claude, Codex, OpenCode, Grok} {
		t.Run(string(id), func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			cfg, _, placed := mcpTestConfig(t, home, id)
			ps, err := cfg.Apply(t.Context(), want)
			if err != nil {
				t.Fatal(err)
			}
			if len(ps) != 1 || ps[0].State != MCPPlacedOK || !ps[0].Changed {
				t.Fatalf("apply = %+v", ps)
			}
			if err := placed.Save(); err != nil {
				t.Fatal(err)
			}
			cfg, _, placed = mcpTestConfig(t, home, id)
			ps, err = cfg.Status(t.Context(), want)
			if err != nil {
				t.Fatal(err)
			}
			if len(ps) != 1 || ps[0].State != MCPPlacedOK || ps[0].Changed {
				t.Fatalf("status = %+v", ps)
			}
			ps, err = cfg.Apply(t.Context(), want)
			if err != nil {
				t.Fatal(err)
			}
			if len(ps) != 1 || ps[0].State != MCPPlacedOK || ps[0].Changed {
				t.Fatalf("reapply = %+v", ps)
			}
		})
	}
}

func mcpTestConfig(t *testing.T, home string, id ID) (*MCPConfig, *MCPFile, *Placed) {
	t.Helper()
	facts := NewFacts(home, "darwin", nil)
	f, ok := facts.MCPFile(id)
	if !ok {
		t.Fatalf("no MCP file for %s", id)
	}
	placed, err := LoadPlaced(filepath.Join(home, ".toolbed", "cache", "placed.json"))
	if err != nil {
		t.Fatal(err)
	}
	ed := fileedit.NewEditor(filepath.Join(home, ".toolbed", "backups"), home, fixedNow)
	return NewMCPConfig(f, ed, placed), &f, placed
}

func mcpWrite(t *testing.T, p, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mcpTestWant() []MCPEntry {
	return []MCPEntry{
		{Name: "slack-cli", Tool: "slack-cli", Command: "/h/.toolbed/bin/slack-cli", Args: []string{"mcp"}},
		{Name: "github-mcp", Tool: "github-mcp", Command: "/h/.toolbed/bin/toolbed", Args: []string{"mcp", "exec", "github-mcp"}},
	}
}
