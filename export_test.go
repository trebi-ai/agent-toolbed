package toolbed

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/trebi-ai/agent-toolbed/mcpauth"
	"github.com/trebi-ai/agent-toolbed/setpack"
)

type exportTestTarEntry struct {
	name string
	mode int64
	data []byte
}

func TestExportCommandSkillTravelsAsCommand(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	exportTestConfig(t, m, `version: 1
tools:
  slack-cli:
    from: github:example/slack-cli
    skills: {command: [slack-cli, skills, --setup, "{dir}"]}
`)
	var buf bytes.Buffer
	rep, err := m.open(Options{Asker: yesAsker{}}).Export(t.Context(), ExportOptions{Name: "team"}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	entries := exportTestTar(t, buf.Bytes())
	for name := range entries {
		if strings.HasPrefix(name, setpack.SkillsDir) {
			t.Fatalf("the set has a skill file: %s", name)
		}
	}
	cfg := string(entries[setpack.ConfigName].data)
	if !strings.Contains(cfg, "skills: {command:") {
		t.Fatalf("config = %s", cfg)
	}
	if len(rep.Skills) != 1 || rep.Skills[0].Travel != TravelCommand ||
		!strings.Contains(rep.Skills[0].Note, "manual install of slack-cli") {
		t.Fatalf("skills = %+v", rep.Skills)
	}
}

func TestExportOwnSkillCopy(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	exportTestConfig(t, m, "version: 1\ntools:\n  report-style:\n    skills: own\n")
	exportTestOwnSkill(t, m, "report-style")
	var buf bytes.Buffer
	rep, err := m.open(Options{Asker: yesAsker{}}).Export(t.Context(), ExportOptions{Name: "team"}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	entries := exportTestTar(t, buf.Bytes())
	script := entries["skills/report-style/run.sh"]
	if script.mode != 0o755 || len(script.data) == 0 {
		t.Fatalf("run.sh entry = %+v", script)
	}
	cfg := string(entries[setpack.ConfigName].data)
	if !strings.Contains(cfg, "set:report-style") {
		t.Fatalf("config = %s", cfg)
	}
	cfgPath := writeTemp(t, "toolbed.yaml", cfg)
	loaded, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("load set config: %v", err)
	}
	if sk := loaded.Tools["report-style"].Skills; sk == nil || sk.From != "set:report-style" {
		t.Fatalf("skills = %+v", sk)
	}
	if len(rep.Skills) != 1 || rep.Skills[0].Travel != TravelCopy || rep.Skills[0].Copy == nil ||
		rep.Skills[0].Copy.Files != 2 {
		t.Fatalf("skills = %+v", rep.Skills)
	}
}

func TestExportAskNo(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	exportTestConfig(t, m, "version: 1\ntools:\n  report-style:\n    skills: own\n")
	exportTestOwnSkill(t, m, "report-style")
	ask := &noAsker{}
	var buf bytes.Buffer
	rep, err := m.open(Options{Asker: ask}).Export(t.Context(), ExportOptions{Name: "team"}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	if ask.q.Kind != AskCopySkill || ask.q.Subject != "report-style" || !ask.q.Default ||
		!strings.Contains(ask.q.Text, "on this machine only") || !strings.Contains(ask.q.Text, "Copy it into the set?") {
		t.Fatalf("question = %+v", ask.q)
	}
	if len(rep.Skills) != 1 || rep.Skills[0].Travel != TravelLeft || rep.Skills[0].Note == "" {
		t.Fatalf("skills = %+v", rep.Skills)
	}
	entries := exportTestTar(t, buf.Bytes())
	if _, ok := entries["skills/report-style/SKILL.md"]; ok {
		t.Fatal("a skill left out is in the tar")
	}
	if strings.Contains(string(entries[setpack.ConfigName].data), "skills") {
		t.Fatalf("config = %s", entries[setpack.ConfigName].data)
	}
}

func TestExportSecretRefused(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	exportTestConfig(t, m, "version: 1\ntools:\n  report:\n    skills: {from: \"local:./report\"}\n")
	m.write(filepath.Join(m.home, "report", "SKILL.md"), "# Report\n")
	m.write(filepath.Join(m.home, "report", ".env"), "TOKEN=secret\n")
	var buf bytes.Buffer
	_, err := m.open(Options{Asker: yesAsker{}}).Export(t.Context(), ExportOptions{Name: "team"}, &buf)
	var se *setpack.SecretFileError
	if !errors.As(err, &se) || !strings.Contains(err.Error(), ".env") || buf.Len() != 0 {
		t.Fatalf("err = %v, bytes %d", err, buf.Len())
	}
}

func TestExportNoSecretsInSet(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	exportTestConfig(t, m, `version: 1
tools:
  github-mcp:
    from: npm:github-mcp-server
    mcp: {command: [github-mcp-server, stdio], env: [GITHUB_PERSONAL_ACCESS_TOKEN]}
`)
	b := m.open(Options{Asker: yesAsker{}})
	st, err := mcpauth.OpenStore(b.Home().MCPAuth(), mcpauth.StoreOptions{Backend: mcpauth.BackendFile})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetEnv("github-mcp", "GITHUB_PERSONAL_ACCESS_TOKEN", "env-secret-value"); err != nil {
		t.Fatal(err)
	}
	if err := st.Save("linear", mcpauth.Record{Tool: "linear",
		Token: &mcpauth.Token{AccessToken: "oauth-secret-value"}}); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	rep, err := b.Export(t.Context(), ExportOptions{Name: "team"}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	entries := exportTestTar(t, buf.Bytes())
	for name, e := range entries {
		if strings.HasPrefix(name, "mcpauth/") || strings.Contains(string(e.data), "secret-value") {
			t.Fatalf("the set holds a secret: %s", name)
		}
	}
	cfg := string(entries[setpack.ConfigName].data)
	if !strings.Contains(cfg, "GITHUB_PERSONAL_ACCESS_TOKEN") || !strings.Contains(cfg, "mcp:") {
		t.Fatalf("config = %s", cfg)
	}
	if !slices.Contains(rep.Logins, "github-mcp") {
		t.Fatalf("logins = %q", rep.Logins)
	}
}

func TestExportYAML(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	exportTestConfig(t, m, `version: 1
tools:
  tool:
    from: npm:example
    skills: {command: [example, skills, --setup, "{dir}"]}
  humanizer:
    skills: {from: "github:owner/repo/skills/humanizer"}
`)
	b := m.open(Options{Asker: yesAsker{}})
	var buf bytes.Buffer
	rep, err := b.Export(t.Context(), ExportOptions{Name: "team", YAML: true}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "lock:") || !strings.Contains(buf.String(), "version: 1") || rep.Bytes != int64(buf.Len()) {
		t.Fatalf("report = %+v\ntext =\n%s", rep, buf.String())
	}
	exportTestConfig(t, m, "version: 1\ntools:\n  report-style:\n    skills: own\n")
	exportTestOwnSkill(t, m, "report-style")
	buf.Reset()
	b = m.open(Options{Asker: yesAsker{}})
	_, err = b.Export(t.Context(), ExportOptions{Name: "team", YAML: true}, &buf)
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "must travel as files") || buf.Len() != 0 {
		t.Fatalf("err = %v, bytes %d", err, buf.Len())
	}
}

func TestExportFromAgentFile(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	exportTestConfig(t, m, `version: 1
tools:
  gh:
    from: github:cli/cli
    state: ~/.config/gh
`)
	agent := filepath.Join(m.root, "agent", "toolbed.yaml")
	m.write(agent, `version: 1
needs: [gh]
tools:
  jq:
    from: github:jqlang/jq
`)
	var buf bytes.Buffer
	rep, err := m.open(Options{}).Export(t.Context(), ExportOptions{From: agent, Name: "team"}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rep.Tools, []string{"gh", "jq"}) {
		t.Fatalf("tools = %q", rep.Tools)
	}
	entries := exportTestTar(t, buf.Bytes())
	cfgPath := writeTemp(t, "toolbed.yaml", string(entries[setpack.ConfigName].data))
	c, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("load set config: %v\n%s", err, entries[setpack.ConfigName].data)
	}
	gh, ok := c.Tools["gh"]
	if !ok || gh.From != "github:cli/cli" || gh.State == nil || gh.State.Path != "~/.config/gh" {
		t.Fatalf("gh = %+v", gh)
	}
	if jq, ok := c.Tools["jq"]; !ok || jq.From != "github:jqlang/jq" {
		t.Fatalf("jq = %+v", jq)
	}
	if _, err := m.open(Options{}).Export(t.Context(), ExportOptions{From: filepath.Join(m.root, "missing.yaml")}, &buf); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing from err = %v", err)
	}
}

func TestExportLockNoPath(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	exportTestConfig(t, m, "version: 1\ntools:\n  jq:\n    from: github:jqlang/jq\n")
	m.write(filepath.Join(m.home, "toolbed.lock"), `version: 1
tools:
  jq:
    version: 1.7.1
    source: github:jqlang/jq
    bins: [jq]
`)
	b := m.open(Options{})
	want, err := b.LockText([]string{"jq"})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := b.Export(t.Context(), ExportOptions{Name: "team"}, &buf); err != nil {
		t.Fatal(err)
	}
	entries := exportTestTar(t, buf.Bytes())
	if !bytes.Equal(entries[setpack.LockName].data, want) {
		t.Fatalf("lock =\n%s\nwant\n%s", entries[setpack.LockName].data, want)
	}
	if strings.Contains(string(entries[setpack.LockName].data), m.home) {
		t.Fatal("the lock holds a local path")
	}
}

func TestLintPortable(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		text  string
		level Level
		want  string
	}{
		{"local absolute", "version: 1\ntools:\n  report:\n    skills: {from: \"local:/opt/skills/report\"}\n", LevelProblem, "copy it with export"},
		{"local home", "version: 1\ntools:\n  report:\n    skills: {from: \"local:~/skills/report\"}\n", LevelProblem, "copy it with export"},
		{"include absolute", "version: 1\ninclude: [/etc/toolbed/team.yaml]\ntools:\n", LevelNote, "include"},
		{"state absolute", "version: 1\ntools:\n  x:\n    state: /var/lib/x\n", LevelNote, "state"},
		{"clean", "version: 1\ninclude: [~/team.yaml]\ntools:\n  x:\n    state: ~/.x\n  report:\n    skills: {from: \"local:./skills/report\"}\n", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, err := LoadConfig(writeTemp(t, "toolbed.yaml", tt.text))
			if err != nil {
				t.Fatal(err)
			}
			got := LintPortable(c)
			if tt.level == "" {
				if len(got) != 0 {
					t.Fatalf("findings = %+v, want none", got)
				}
				return
			}
			if len(got) != 1 || got[0].Level != tt.level || !strings.Contains(got[0].Text, tt.want) {
				t.Fatalf("findings = %+v", got)
			}
		})
	}
}

func TestExportName(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	b := m.open(Options{})
	for in, want := range map[string]string{
		"/tmp/web-researcher.toolbed.tgz":  "web-researcher",
		"/tmp/web-researcher.toolbed.yaml": "web-researcher",
		"team.toolbed.tgz":                 "team",
		"Bad Name.toolbed.tgz":             "",
		"team.tgz":                         "",
	} {
		if got := b.ExportName(in); got != want {
			t.Errorf("ExportName(%q) = %q, want %q", in, got, want)
		}
	}
}

func exportTestTar(t *testing.T, data []byte) map[string]exportTestTarEntry {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close() //nolint:errcheck // read only
	tr := tar.NewReader(gz)
	out := map[string]exportTestTarEntry{}
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		out[hdr.Name] = exportTestTarEntry{name: hdr.Name, mode: hdr.Mode, data: b}
	}
}

func exportTestConfig(t *testing.T, m *fakeMachine, text string) {
	t.Helper()
	m.write(filepath.Join(m.home, "toolbed.yaml"), text)
}

func exportTestOwnSkill(t *testing.T, m *fakeMachine, name string) {
	t.Helper()
	dir := filepath.Join(m.home, "skills", name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# Skill\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "run.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}
