package toolbed

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/trebi-ai/agent-toolbed/harness"
	"github.com/trebi-ai/agent-toolbed/mcpauth"
)

func TestDecodeMCP(t *testing.T) {
	t.Parallel()
	forms := []struct {
		name string
		text string
		want MCPSpec
	}{
		{"command", "mcp: {command: [slack-cli, mcp]}", MCPSpec{Command: []string{"slack-cli", "mcp"}}},
		{"command env", "mcp: {command: [github-mcp-server, stdio], env: [GITHUB_PERSONAL_ACCESS_TOKEN]}",
			MCPSpec{Command: []string{"github-mcp-server", "stdio"}, Env: []string{"GITHUB_PERSONAL_ACCESS_TOKEN"}}},
		{"oauth", "mcp: {url: https://mcp.linear.app/mcp, auth: oauth}",
			MCPSpec{URL: "https://mcp.linear.app/mcp", Auth: MCPAuthOAuth}},
		{"bearer", "mcp: {url: https://api.example.com/mcp, auth: bearer, env: [EXAMPLE_KEY]}",
			MCPSpec{URL: "https://api.example.com/mcp", Auth: MCPAuthBearer, Env: []string{"EXAMPLE_KEY"}}},
		{"plain url", "mcp: {url: https://example.com/mcp}", MCPSpec{URL: "https://example.com/mcp"}},
		{"loopback http", "mcp: {url: http://127.0.0.1:8080/mcp}", MCPSpec{URL: "http://127.0.0.1:8080/mcp"}},
		{"oauth options", "mcp: {url: https://mcp.linear.app/mcp, auth: oauth, client_id: abc, scopes: [read, write], harnesses: [codex]}",
			MCPSpec{URL: "https://mcp.linear.app/mcp", Auth: MCPAuthOAuth, ClientID: "abc", Scopes: []string{"read", "write"}, Harnesses: []harness.ID{harness.Codex}}},
	}
	for _, tt := range forms {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := writeTemp(t, "toolbed.yaml", "version: 1\ntools:\n  x:\n    "+tt.text+"\n")
			c, err := LoadConfig(p)
			if err != nil {
				t.Fatal(err)
			}
			got := c.Tools["x"].MCP
			if got == nil || !reflect.DeepEqual(*got, tt.want) {
				t.Fatalf("MCP = %+v, want %+v", got, tt.want)
			}
		})
	}
	errorsTable := []struct {
		name, text string
	}{
		{"both", "mcp: {command: [x], url: https://example.com/mcp}"},
		{"neither", "mcp: {}"},
		{"empty command", "mcp: {command: []}"},
		{"auth with command", "mcp: {command: [x], auth: oauth}"},
		{"client id without oauth", "mcp: {url: https://example.com/mcp, client_id: abc}"},
		{"scopes without oauth", "mcp: {url: https://example.com/mcp, scopes: [read]}"},
		{"bad env", "mcp: {command: [x], env: [1BAD]}"},
		{"env with http url", "mcp: {url: https://example.com/mcp, env: [KEY]}"},
		{"bearer two env", "mcp: {url: https://example.com/mcp, auth: bearer, env: [A, B]}"},
		{"bearer no env", "mcp: {url: https://example.com/mcp, auth: bearer}"},
		{"http remote", "mcp: {url: http://example.com/mcp}"},
		{"bad harness", "mcp: {command: [x], harnesses: [nope]}"},
		{"cursor harness", "mcp: {command: [x], harnesses: [cursor]}"},
		{"unknown key", "mcp: {command: [x], foo: bar}"},
		{"not mapping", "mcp: 1"},
	}
	for _, tt := range errorsTable {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := writeTemp(t, "toolbed.yaml", "version: 1\ntools:\n  x:\n    "+tt.text+"\n")
			_, err := LoadConfig(p)
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), p) || !strings.Contains(err.Error(), "line 4") {
				t.Fatalf("err = %v, want ErrInvalid with %s and line 4", err, p)
			}
		})
	}
}

func TestConfigSetMCP(t *testing.T) {
	t.Parallel()
	in := `# my tools
version: 1
tools:
  # slack
  slack-cli:
    from: github:foo/bar
  linear:
`
	p := writeTemp(t, "toolbed.yaml", in)
	c, err := LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	changed, err := c.SetMCP("slack-cli", MCPSpec{Command: []string{"slack-cli", "mcp"}})
	if err != nil || !changed {
		t.Fatalf("SetMCP slack-cli = %v, %v", changed, err)
	}
	changed, err = c.SetMCP("linear", MCPSpec{URL: "https://mcp.linear.app/mcp", Auth: MCPAuthOAuth})
	if err != nil || !changed {
		t.Fatalf("SetMCP linear = %v, %v", changed, err)
	}
	changed, err = c.SetMCP("new-tool", MCPSpec{URL: "https://example.com/mcp"})
	if err != nil || !changed {
		t.Fatalf("SetMCP new-tool = %v, %v", changed, err)
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	golden(t, filepath.Join("testdata", "config.mcp.golden.yaml"), []byte(readFile(t, p)))
	if changed, err := c.SetMCP("linear", MCPSpec{URL: "https://mcp.linear.app/mcp", Auth: MCPAuthOAuth}); err != nil || changed {
		t.Fatalf("SetMCP same = %v, %v", changed, err)
	}
	if _, err := c.SetMCP("bad", MCPSpec{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("SetMCP invalid err = %v", err)
	}
	if _, err := c.SetMCP("bad name", MCPSpec{URL: "https://example.com/mcp"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("SetMCP bad name err = %v", err)
	}
}

func TestConfigRemoveMCP(t *testing.T) {
	t.Parallel()
	in := `version: 1
tools:
  slack-cli:
    from: github:foo/bar
    mcp: {command: [slack-cli, mcp]}
  linear:
    mcp: {url: https://mcp.linear.app/mcp}
`
	p := writeTemp(t, "toolbed.yaml", in)
	c, err := LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"slack-cli", "linear"} {
		if changed, err := c.RemoveMCP(n); err != nil || !changed {
			t.Fatalf("RemoveMCP(%s) = %v, %v", n, changed, err)
		}
	}
	if changed, err := c.RemoveMCP("linear"); err != nil || changed {
		t.Fatalf("RemoveMCP again = %v, %v", changed, err)
	}
	if changed, err := c.RemoveMCP("nope"); err != nil || changed {
		t.Fatalf("RemoveMCP missing = %v, %v", changed, err)
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	want := `version: 1
tools:
  slack-cli:
    from: github:foo/bar
  linear:
`
	if got := readFile(t, p); got != want {
		t.Fatalf("file =\n%s\nwant\n%s", got, want)
	}
}

func TestHasCommandsMCP(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		tool string
		spec ToolSpec
		want bool
	}{
		{"mcp command of the tool", "slack-cli", ToolSpec{MCP: &MCPSpec{Command: []string{"slack-cli", "mcp"}}}, true},
		{"mcp remote", "linear", ToolSpec{MCP: &MCPSpec{URL: "https://mcp.linear.app/mcp"}}, false},
		{"mcp command of another tool", "gh-mcp", ToolSpec{MCP: &MCPSpec{Command: []string{"github-mcp-server", "stdio"}}}, false},
		{"mcp command and skill", "x", ToolSpec{Skills: &SkillSpec{From: "own"}, MCP: &MCPSpec{Command: []string{"x", "mcp"}}}, true},
	}
	for _, tt := range tests {
		if got := tt.spec.HasCommands(tt.tool); got != tt.want {
			t.Errorf("%s: HasCommands = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestMergeMCP(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	prod := m.write(filepath.Join(m.root, "product.yaml"), `version: 1
tools:
  linear:
    mcp: {url: https://mcp.linear.app/mcp, auth: oauth}
  slack-cli:
    mcp: {command: [slack-cli, mcp]}
`)
	m.write(filepath.Join(m.home, "toolbed.yaml"), `version: 1
tools:
  linear:
  slack-cli:
    mcp: {command: [other-tool, serve]}
`)
	b := m.open(Options{Layers: []LayerFile{{Name: LayerProduct, Label: "Product", Path: prod}}})
	linear, ok := b.Set().Lookup("linear")
	if !ok || linear.Spec.MCP == nil || linear.Spec.MCP.URL != "https://mcp.linear.app/mcp" {
		t.Fatalf("linear = %+v", linear)
	}
	slack, ok := b.Set().Lookup("slack-cli")
	if !ok || slack.Spec.MCP == nil || !reflect.DeepEqual(slack.Spec.MCP.Command, []string{"other-tool", "serve"}) {
		t.Fatalf("slack-cli merged = %+v", slack.Spec.MCP)
	}
}

func TestLockMCPOnly(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), `version: 1
tools:
  linear:
    mcp: {url: https://mcp.linear.app/mcp, auth: oauth}
`)
	b := m.open(Options{})
	if _, err := b.LockTools(t.Context(), LockOptions{Tools: []string{"linear"}}); err != nil {
		t.Fatal(err)
	}
	lock, err := LoadLock(filepath.Join(m.home, "toolbed.lock"))
	if err != nil {
		t.Fatal(err)
	}
	e, ok := lock.Entry("linear")
	if !ok || e.Version != "" || e.Source != "" || e.MCP == nil ||
		e.MCP.URL != "https://mcp.linear.app/mcp" || e.MCP.Auth != MCPAuthOAuth {
		t.Fatalf("lock entry = %+v, %v\n%s", e, ok, readFile(t, lock.Path()))
	}
	got := readFile(t, lock.Path())
	if strings.Contains(got, "version:") && strings.Contains(got, "source:") {
		t.Fatalf("lock holds a version or source:\n%s", got)
	}
}

func TestMCPServers(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), `version: 1
tools:
  slack-cli:
    mcp: {command: [slack-cli, mcp]}
  github-mcp:
    mcp: {command: [github-mcp-server, stdio], env: [GITHUB_PERSONAL_ACCESS_TOKEN]}
  linear:
    mcp: {url: https://mcp.linear.app/mcp, auth: oauth}
  example:
    mcp: {url: https://api.example.com/mcp, auth: bearer, env: [EXAMPLE_KEY]}
  plain:
    mcp: {url: https://example.com/mcp}
  other:
    bins: [othercmd]
  custom:
    mcp: {command: [custom-server, --stdio]}
  uses-other:
    mcp: {command: [othercmd, serve]}
`)
	servers, err := m.open(Options{}).MCPServers(t.Context(), MCPServersOptions{})
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]MCPServer{}
	for _, s := range servers {
		byName[s.Name] = s
	}
	if len(servers) != 7 {
		t.Fatalf("servers = %+v", servers)
	}
	bin := filepath.Join(m.home, "bin")
	if s := byName["slack-cli"]; s.Kind != MCPStdio || s.Command != filepath.Join(bin, "slack-cli") || !reflect.DeepEqual(s.Args, []string{"mcp"}) {
		t.Fatalf("slack-cli = %+v", s)
	}
	if s := byName["github-mcp"]; s.Kind != MCPStdio || s.Command != filepath.Join(bin, "toolbed") ||
		!reflect.DeepEqual(s.Args, []string{"mcp", "exec", "github-mcp"}) || !reflect.DeepEqual(s.Env, []string{"GITHUB_PERSONAL_ACCESS_TOKEN"}) {
		t.Fatalf("github-mcp = %+v", s)
	}
	if s := byName["linear"]; s.Kind != MCPOAuth || s.Command != filepath.Join(bin, "toolbed") ||
		!reflect.DeepEqual(s.Args, []string{"mcp", "connect", "linear"}) || s.URL != "https://mcp.linear.app/mcp" {
		t.Fatalf("linear = %+v", s)
	}
	if s := byName["example"]; s.Kind != MCPBearer || s.URL != "https://api.example.com/mcp" ||
		s.Command != filepath.Join(bin, "toolbed") || !reflect.DeepEqual(s.Env, []string{"EXAMPLE_KEY"}) {
		t.Fatalf("example = %+v", s)
	}
	if s := byName["plain"]; s.Kind != MCPHTTP || s.URL != "https://example.com/mcp" || s.Command != "" {
		t.Fatalf("plain = %+v", s)
	}
	if s := byName["custom"]; s.Kind != MCPStdio || s.Command != "custom-server" || !reflect.DeepEqual(s.Args, []string{"--stdio"}) {
		t.Fatalf("custom = %+v", s)
	}
	if s := byName["uses-other"]; s.Command != filepath.Join(bin, "othercmd") || !reflect.DeepEqual(s.Args, []string{"serve"}) {
		t.Fatalf("uses-other = %+v", s)
	}
	b := m.open(Options{})
	one, err := b.MCPServers(t.Context(), MCPServersOptions{Tools: []string{"linear"}})
	if err != nil || len(one) != 1 || one[0].Name != "linear" {
		t.Fatalf("Tools filter = %+v, %v", one, err)
	}
	if _, err := b.MCPServers(t.Context(), MCPServersOptions{Tools: []string{"nope"}}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Tools missing err = %v", err)
	}
	if _, err := b.MCPServers(t.Context(), MCPServersOptions{Tools: []string{"other"}}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Tools no mcp err = %v", err)
	}
	repoLayer := m.write(filepath.Join(m.root, "repo.yaml"), `version: 1
tools:
  repo-only:
    mcp: {url: https://example.com/mcp}
`)
	withRepo := m.open(Options{Layers: []LayerFile{{Name: LayerRepo, Path: repoLayer}}})
	servers, err = withRepo.MCPServers(t.Context(), MCPServersOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range servers {
		if s.Name == "repo-only" {
			t.Fatalf("a repository entry gave a server: %+v", s)
		}
	}
}

func TestMCPExecEnvFirst(t *testing.T) {
	t.Parallel()
	configText := `version: 1
tools:
  gh-mcp:
    mcp:
      command: [fake-mcp, stdio]
      env: [GITHUB_TOKEN]
`
	run := func(t *testing.T, envValue string) (*fakeMachine, *Bed) {
		t.Helper()
		m := newFakeMachine(t)
		m.bin.Program("fake-mcp", "exit 0")
		m.write(filepath.Join(m.home, "toolbed.yaml"), configText)
		return m, m.open(Options{})
	}
	t.Run("env first", func(t *testing.T) {
		t.Parallel()
		m, b := run(t, "")
		st, err := b.store()
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SetEnv("gh-mcp", "GITHUB_TOKEN", "from-store"); err != nil {
			t.Fatal(err)
		}
		plan, err := b.MCPExec(t.Context(), "gh-mcp", MCPExecOptions{Getenv: func(k string) string {
			if k == "GITHUB_TOKEN" {
				return "from-env"
			}
			return ""
		}})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(plan.FromEnv, []string{"GITHUB_TOKEN"}) || len(plan.FromStore) != 0 ||
			!reflect.DeepEqual(plan.Env, []string{"GITHUB_TOKEN=from-env"}) {
			t.Fatalf("plan = %+v", plan)
		}
		if plan.Path != filepath.Join(m.bin.Path(), "fake-mcp") || !reflect.DeepEqual(plan.Argv, []string{"fake-mcp", "stdio"}) {
			t.Fatalf("plan = %+v", plan)
		}
	})
	t.Run("store", func(t *testing.T) {
		t.Parallel()
		_, b := run(t, "")
		st, err := b.store()
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SetEnv("gh-mcp", "GITHUB_TOKEN", "from-store"); err != nil {
			t.Fatal(err)
		}
		plan, err := b.MCPExec(t.Context(), "gh-mcp", MCPExecOptions{Getenv: func(string) string { return "" }})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(plan.FromStore, []string{"GITHUB_TOKEN"}) || !reflect.DeepEqual(plan.Env, []string{"GITHUB_TOKEN=from-store"}) {
			t.Fatalf("plan = %+v", plan)
		}
	})
	t.Run("missing", func(t *testing.T) {
		t.Parallel()
		_, b := run(t, "")
		_, err := b.MCPExec(t.Context(), "gh-mcp", MCPExecOptions{Getenv: func(string) string { return "" }})
		if !errors.Is(err, mcpauth.ErrNoValue) || !strings.Contains(err.Error(), "GITHUB_TOKEN") ||
			!strings.Contains(err.Error(), "toolbed login gh-mcp") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("no tool", func(t *testing.T) {
		t.Parallel()
		_, b := run(t, "")
		if _, err := b.MCPExec(t.Context(), "nope", MCPExecOptions{}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestMCPExecNoValueLeak(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.bin.Program("fake-mcp", "exit 0")
	m.write(filepath.Join(m.home, "toolbed.yaml"), `version: 1
tools:
  gh-mcp:
    mcp: {command: [fake-mcp, stdio], env: [GITHUB_TOKEN]}
`)
	b := m.open(Options{})
	plan, err := b.MCPExec(t.Context(), "gh-mcp", MCPExecOptions{Getenv: func(k string) string {
		if k == "GITHUB_TOKEN" {
			return "super-secret-value"
		}
		return ""
	}})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "super-secret-value") || !strings.Contains(string(data), "GITHUB_TOKEN") {
		t.Fatalf("JSON plan = %s", data)
	}
}

func TestFoundMCP(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	for _, d := range []string{".claude", ".cursor", ".codex"} {
		if err := os.MkdirAll(filepath.Join(m.user, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	m.write(filepath.Join(m.user, ".claude.json"), `{"mcpServers":{"slack-cli":{"command":"/h/bin/slack-cli","args":["mcp"]},"linear":{"url":"https://mcp.linear.app/mcp"}}}`)
	m.write(filepath.Join(m.user, ".cursor", "mcp.json"), `{"mcpServers":{"cursor-one":{"command":"/bin/cursor-one"}}}`)
	m.write(filepath.Join(m.user, ".codex", "config.toml"), "[mcp_servers.codex-one]\ncommand = \"/bin/codex-one\"\n")
	b := m.open(Options{})
	placed, err := harness.LoadPlaced(b.Home().Placed())
	if err != nil {
		t.Fatal(err)
	}
	placed.SetMCP(harness.PlacedMCP{Harness: harness.Claude, File: filepath.Join(m.user, ".claude.json"),
		Name: "slack-cli", Tool: "slack-cli", SHA256: "sha256:" + strings.Repeat("a", 64)})
	if err := placed.Save(); err != nil {
		t.Fatal(err)
	}
	rows, err := b.FoundMCP(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 4 {
		t.Fatalf("rows = %+v", rows)
	}
	byKey := map[string]harness.FoundMCP{}
	for _, r := range rows {
		byKey[string(r.Harness)+"/"+r.Name] = r
	}
	if r := byKey["claude/slack-cli"]; !r.Owned {
		t.Fatalf("claude slack-cli = %+v", r)
	}
	for _, k := range []string{"claude/linear", "cursor/cursor-one", "codex/codex-one"} {
		if r, ok := byKey[k]; !ok || r.Owned {
			t.Fatalf("%s = %+v, %v", k, r, ok)
		}
	}
}

func TestSyncPlacesMCP(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	installMCPHarness(t, m, harness.Claude)
	installMCPHarness(t, m, harness.Codex)
	installMCPHarness(t, m, harness.OpenCode)
	m.write(filepath.Join(m.user, ".claude.json"), "{}\n")
	m.write(filepath.Join(m.user, ".codex", "config.toml"), "model = \"o3\"\n")
	m.write(filepath.Join(m.user, ".config", "opencode", "opencode.json"), "{}\n")
	m.write(filepath.Join(m.home, "toolbed.yaml"), `version: 1
tools:
  slack-cli:
    mcp: {command: [slack-cli, mcp]}
`)
	rep, err := m.open(Options{}).Sync(t.Context(), SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.MCP) == 0 {
		t.Fatalf("MCP placements = %+v", rep.MCP)
	}
	files := map[string]string{
		"claude":   filepath.Join(m.user, ".claude.json"),
		"codex":    filepath.Join(m.user, ".codex", "config.toml"),
		"opencode": filepath.Join(m.user, ".config", "opencode", "opencode.json"),
	}
	before := map[string]string{}
	for name, p := range files {
		text := readFile(t, p)
		if !strings.Contains(text, "slack-cli") || !strings.Contains(text, filepath.Join(m.home, "bin", "slack-cli")) {
			t.Fatalf("%s file:\n%s", name, text)
		}
		before[name] = text
	}
	lock, err := LoadLock(filepath.Join(m.home, "toolbed.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := lock.Entry("slack-cli"); !ok || e.MCP == nil || !reflect.DeepEqual(e.MCP.Command, []string{"slack-cli", "mcp"}) {
		t.Fatalf("lock entry = %+v, %v", e, ok)
	}
	rep, err = m.open(Options{}).Sync(t.Context(), SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, pl := range rep.MCP {
		if pl.Changed {
			t.Fatalf("second sync changed: %+v", pl)
		}
	}
	for name, p := range files {
		if got := readFile(t, p); got != before[name] {
			t.Fatalf("%s file changed on second sync:\n%s", name, got)
		}
	}
}

func TestSyncMCPPartOnly(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	installMCPHarness(t, m, harness.Claude)
	m.write(filepath.Join(m.user, ".claude.json"), "{}\n")
	m.write(filepath.Join(m.home, "toolbed.yaml"), `version: 1
tools:
  slack-cli:
    mcp: {command: [slack-cli, mcp]}
`)
	rep, err := m.open(Options{}).Sync(t.Context(), SyncOptions{Parts: []Part{PartMCP}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Results) != 0 || m.out("brew.argv") != "" {
		t.Fatalf("results = %+v, brew calls = %q", rep.Results, m.out("brew.argv"))
	}
	if !strings.Contains(readFile(t, filepath.Join(m.user, ".claude.json")), "slack-cli") {
		t.Fatal("the MCP entry is not placed")
	}
	if _, err := os.Stat(filepath.Join(m.home, "bin", "slack-cli")); err == nil {
		t.Fatal("a stub or link is there")
	}
}

func TestSyncRemoteMCPOnly(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), `version: 1
tools:
  linear:
    mcp: {url: https://mcp.linear.app/mcp}
`)
	plan, err := m.open(Options{}).Plan(t.Context(), SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Steps) != 0 {
		t.Fatalf("plan = %+v", plan)
	}
	rep, err := m.open(Options{}).Sync(t.Context(), SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Results) != 0 {
		t.Fatalf("results = %+v", rep.Results)
	}
	for _, name := range []string{"linear", "toolbed"} {
		if _, err := os.Lstat(filepath.Join(m.home, "bin", name)); err == nil {
			t.Fatalf("bin/%s is there", name)
		}
	}
	lock, err := LoadLock(filepath.Join(m.home, "toolbed.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := lock.Entry("linear"); !ok || e.Version != "" || e.Source != "" || e.MCP == nil {
		t.Fatalf("lock entry = %+v, %v", e, ok)
	}
}

func TestRemoveDropsMCPEntry(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	installMCPHarness(t, m, harness.Claude)
	m.write(filepath.Join(m.user, ".claude.json"), `{"mcpServers":{"linear":{"url":"https://mcp.linear.app/mcp"}}}`)
	m.write(filepath.Join(m.home, "toolbed.yaml"), `version: 1
tools:
  slack-cli:
    mcp: {command: [slack-cli, mcp]}
  github-mcp:
    mcp: {command: [github-mcp-server, stdio], env: [GITHUB_TOKEN]}
`)
	b := m.open(Options{})
	st, err := b.store()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetEnv("github-mcp", "GITHUB_TOKEN", "kept-value"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Sync(t.Context(), SyncOptions{Parts: []Part{PartMCP}}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Remove(t.Context(), "slack-cli", RemoveOptions{}); err != nil {
		t.Fatal(err)
	}
	text := readFile(t, filepath.Join(m.user, ".claude.json"))
	if strings.Contains(text, "slack-cli") || !strings.Contains(text, "github-mcp") || !strings.Contains(text, "linear") {
		t.Fatalf("file after remove:\n%s", text)
	}
	st2, err := m.open(Options{}).store()
	if err != nil {
		t.Fatal(err)
	}
	if v, err := st2.Env("github-mcp", "GITHUB_TOKEN"); err != nil || v != "kept-value" {
		t.Fatalf("login after remove = %q, %v", v, err)
	}
}

func TestRemoveMCPOnly(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	installMCPHarness(t, m, harness.Claude)
	m.write(filepath.Join(m.user, ".claude.json"), "{}\n")
	m.write(filepath.Join(m.home, "toolbed.yaml"), `version: 1
tools:
  slack-cli:
    from: system
    mcp: {command: [slack-cli, mcp]}
`)
	b := m.open(Options{})
	if _, err := b.Sync(t.Context(), SyncOptions{Parts: []Part{PartMCP}}); err != nil {
		t.Fatal(err)
	}
	ch, err := b.Remove(t.Context(), "slack-cli", RemoveOptions{MCP: true})
	if err != nil {
		t.Fatal(err)
	}
	if !ch.Changed {
		t.Fatal("Remove --mcp changed nothing")
	}
	text := readFile(t, filepath.Join(m.home, "toolbed.yaml"))
	if !strings.Contains(text, "slack-cli:") || !strings.Contains(text, "from: system") || strings.Contains(text, "mcp:") {
		t.Fatalf("config after Remove --mcp:\n%s", text)
	}
	if got := readFile(t, filepath.Join(m.user, ".claude.json")); strings.Contains(got, "slack-cli") {
		t.Fatalf("harness file still has slack-cli:\n%s", got)
	}
	lock, err := LoadLock(filepath.Join(m.home, "toolbed.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := lock.Entry("slack-cli"); ok && e.MCP != nil {
		t.Fatalf("lock still has mcp: %+v", e)
	}
}

func TestUninstallRemovesMCP(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	installMCPHarness(t, m, harness.Claude)
	p := filepath.Join(m.user, ".claude.json")
	m.write(p, "{\n  \"theme\": \"dark\"\n}\n")
	m.write(filepath.Join(m.home, "toolbed.yaml"), `version: 1
tools:
  slack-cli:
    mcp: {command: [slack-cli, mcp]}
`)
	b := m.open(Options{})
	if _, err := b.Sync(t.Context(), SyncOptions{Parts: []Part{PartMCP}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(readFile(t, p), "slack-cli") {
		t.Fatal("the MCP entry is not placed")
	}
	before := readFile(t, p)
	if _, err := m.open(Options{}).Uninstall(t.Context(), UninstallOptions{}); err != nil {
		t.Fatal(err)
	}
	after := readFile(t, p)
	if after == before || strings.Contains(after, "slack-cli") {
		t.Fatalf("file after uninstall:\n%s", after)
	}
	placed, err := harness.LoadPlaced(b.Home().Placed())
	if err != nil {
		t.Fatal(err)
	}
	if len(placed.MCP) != 0 {
		t.Fatalf("placed = %+v", placed.MCP)
	}
}

func TestMCPTargets(t *testing.T) {
	t.Parallel()
	if !reflect.DeepEqual(harness.MCPTargets(), []harness.ID{harness.Claude, harness.ClaudeDesktop, harness.Codex, harness.OpenCode, harness.Grok}) {
		t.Fatalf("MCPTargets = %v", harness.MCPTargets())
	}
	m := newFakeMachine(t)
	installMCPHarness(t, m, harness.Claude)
	installMCPHarness(t, m, harness.Codex)
	m.write(filepath.Join(m.user, ".claude.json"), "{}\n")
	m.write(filepath.Join(m.user, ".codex", "config.toml"), "")
	m.write(filepath.Join(m.home, "toolbed.yaml"), `version: 1
tools:
  slack-cli:
    mcp: {command: [slack-cli, mcp], harnesses: [codex]}
`)
	if _, err := m.open(Options{}).Sync(t.Context(), SyncOptions{Parts: []Part{PartMCP}}); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(m.user, ".claude.json")); strings.Contains(got, "slack-cli") {
		t.Fatalf("claude got the entry:\n%s", got)
	}
	if got := readFile(t, filepath.Join(m.user, ".codex", "config.toml")); !strings.Contains(got, "slack-cli") {
		t.Fatalf("codex has no entry:\n%s", got)
	}
}

func TestListMCPColumn(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	installMCPHarness(t, m, harness.Claude)
	m.write(filepath.Join(m.user, ".claude.json"), "{}\n")
	m.write(filepath.Join(m.home, "toolbed.yaml"), `version: 1
tools:
  slack-cli:
    mcp: {command: [slack-cli, mcp]}
  linear:
    mcp: {url: https://mcp.linear.app/mcp}
`)
	b := m.open(Options{})
	if _, err := b.Sync(t.Context(), SyncOptions{Parts: []Part{PartMCP}}); err != nil {
		t.Fatal(err)
	}
	rows, err := m.open(Options{}).List(t.Context(), ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]Row{}
	for _, r := range rows {
		byName[r.Name] = r
	}
	if byName["slack-cli"].MCP != MCPStdio {
		t.Fatalf("slack-cli row = %+v", byName["slack-cli"])
	}
	if byName["linear"].MCP != MCPHTTP || byName["linear"].Status != StatusPresent {
		t.Fatalf("linear row = %+v", byName["linear"])
	}
}

func TestDoctorMCP(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	installMCPHarness(t, m, harness.Claude)
	installMCPHarness(t, m, harness.OpenCode)
	installMCPHarness(t, m, harness.OMP)
	m.write(filepath.Join(m.user, ".claude.json"), `{"mcpServers":{"linear":{"url":"https://mcp.linear.app/mcp"}}}`)
	opencode := filepath.Join(m.user, ".config", "opencode", "opencode.json")
	m.write(opencode, "// user comment\n{}\n")
	repoLayer := m.write(filepath.Join(m.root, "repo.yaml"), `version: 1
tools:
  repo-mcp:
    mcp: {url: https://example.com/mcp}
`)
	m.write(filepath.Join(m.home, "toolbed.yaml"), `version: 1
tools:
  slack-cli:
    mcp: {command: [slack-cli, mcp]}
  github-mcp:
    mcp: {command: [github-mcp-server, stdio], env: [GITHUB_TOKEN]}
`)
	opts := Options{Layers: []LayerFile{{Name: LayerRepo, Path: repoLayer}}}
	if _, err := m.open(opts).Sync(t.Context(), SyncOptions{Parts: []Part{PartMCP}}); err != nil {
		t.Fatal(err)
	}
	// Edit one owned entry so doctor reports it.
	p := filepath.Join(m.user, ".claude.json")
	text := strings.Replace(readFile(t, p), `"mcp","exec","github-mcp"`, `"mcp","exec","other"`, 1)
	m.write(p, text)
	rep, err := m.open(opts).Doctor(t.Context(), DoctorOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var ok, yours, edited, manual, ompGap, repoNote, parseNote bool
	for _, f := range rep.Findings {
		if f.Area != "mcp" {
			continue
		}
		if f.Level == LevelOK && strings.Contains(f.Text, "servers in") {
			ok = true
		}
		if f.Level == LevelNote && f.Subject == "linear" && strings.Contains(f.Text, "yours") {
			yours = true
		}
		if f.Level == LevelNote && f.Subject == "github-mcp" && strings.Contains(f.Text, "edited") {
			edited = true
		}
		if f.Level == LevelProblem && strings.Contains(f.Text, "by hand") && f.Subject == "slack-cli" {
			manual = true
		}
		if f.Level == LevelNote && f.Subject == "omp" {
			ompGap = true
		}
		if f.Level == LevelNote && f.Subject == "repo-mcp" && strings.Contains(f.Text, "repository") {
			repoNote = true
		}
		if f.Level == LevelNote && f.Subject == opencode && strings.Contains(f.Text, "does not parse") {
			parseNote = true
		}
	}
	if !ok || !yours || !edited || !manual || !ompGap || !repoNote || !parseNote {
		t.Fatalf("mcp findings: ok=%v yours=%v edited=%v manual=%v omp=%v repo=%v parse=%v\n%+v",
			ok, yours, edited, manual, ompGap, repoNote, parseNote, rep.Findings)
	}
}

func installMCPHarness(t *testing.T, m *fakeMachine, id harness.ID) {
	t.Helper()
	dirs := map[harness.ID]string{
		harness.Claude:   filepath.Join(m.user, ".claude"),
		harness.Codex:    filepath.Join(m.user, ".codex"),
		harness.OpenCode: filepath.Join(m.user, ".config", "opencode"),
		harness.OMP:      filepath.Join(m.user, ".omp", "agent"),
		harness.Cursor:   filepath.Join(m.user, ".cursor"),
	}
	d, ok := dirs[id]
	if !ok {
		t.Fatalf("no folder for %s", id)
	}
	if err := os.MkdirAll(d, 0o700); err != nil {
		t.Fatal(err)
	}
}
