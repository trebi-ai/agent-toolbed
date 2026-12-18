package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trebi-ai/agent-toolbed/sessionlog"
)

func TestImportJSONWritesNothing(t *testing.T) {
	t.Parallel()
	m := importMachine(t)
	code, out, errOut := m.run("import", "--json")
	if code != 0 {
		t.Fatalf("code %d: %s", code, errOut)
	}
	var plan struct {
		Candidates []struct{ Name, Group string }
		Next       string
	}
	if err := json.Unmarshal([]byte(out), &plan); err != nil {
		t.Fatal(err)
	}
	if len(plan.Candidates) != 2 || plan.Candidates[0].Group != "yours" || plan.Next != "toolbed import --select gh,jq --yes" {
		t.Fatalf("plan = %s", out)
	}
	if _, err := os.Stat(filepath.Join(m.root, "home", "toolbed.yaml")); err == nil {
		t.Fatal("import --json wrote the config")
	}
}

func TestImportNoTTYExits2(t *testing.T) {
	t.Parallel()
	m := importMachine(t)
	code, out, errOut := m.run("import", "--from", "brew")
	if code != ExitUsage || !strings.Contains(errOut, "run again with --select <names> --yes") ||
		!strings.Contains(out, "next: toolbed import --from brew --select gh,jq --yes") || !strings.HasPrefix(out, "9 sessions (claude)") {
		t.Fatalf("code %d\n%s\n%s", code, out, errOut)
	}
}

func TestImportSelectYes(t *testing.T) {
	t.Parallel()
	m := importMachine(t)
	code, out, errOut := m.run("import", "--select", "gh,jq", "--yes")
	if code != 0 || !strings.HasPrefix(out, "added to toolbed.yaml: gh, jq\nlocked: gh, jq\n") {
		t.Fatalf("code %d\n%s\n%s", code, out, errOut)
	}
	cfg := readTestFile(t, filepath.Join(m.root, "home", "toolbed.yaml"))
	if !strings.Contains(cfg, "gh:") || !strings.Contains(cfg, "jq:") {
		t.Fatalf("config = %s", cfg)
	}
	if code, _, errOut := m.run("import", "--select", "nope", "--yes"); code != ExitUsage || !strings.Contains(errOut, "close names") {
		t.Fatalf("nope: %d %s", code, errOut)
	}
}

func TestImportYesTakesDefaults(t *testing.T) {
	t.Parallel()
	m := importMachine(t)
	code, out, errOut := m.run("import", "--yes", "--dry-run", "--json")
	var res struct {
		Tools  []string
		DryRun bool `json:"dry_run"`
	}
	if err := json.Unmarshal([]byte(out), &res); code != 0 || err != nil || strings.Join(res.Tools, ",") != "gh,jq" || !res.DryRun {
		t.Fatalf("code %d\n%s\n%s", code, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(m.root, "home", "toolbed.yaml")); err == nil {
		t.Fatal("a dry run wrote the config")
	}
}

func TestParseSince(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	tests := map[string]time.Time{
		"30d":        now.AddDate(0, 0, -30),
		"2w":         now.AddDate(0, 0, -14),
		"36h":        now.Add(-36 * time.Hour),
		"2026-11-01": time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
	}
	for in, want := range tests {
		if got, err := parseSince(in, now); err != nil || !got.Equal(want) {
			t.Errorf("parseSince(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	if _, err := parseSince("x", now); err == nil {
		t.Error("parseSince(x) has no error")
	}
}

func TestParseLogRootKinds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind sessionlog.Kind
		in   string
	}{
		{sessionlog.KindClaude, "c=claude:/home/.claude"},
		{sessionlog.KindCodex, "x=codex:/home/.codex"},
		{sessionlog.KindOMP, "o=omp:/home/.omp/agent"},
		{sessionlog.KindOpenCode, "oc=opencode:/home/.local/share"},
		{sessionlog.KindBash, "b=bash:/home/.bash_history"},
	} {
		root, err := parseLogRoot(tc.in)
		if err != nil || root.Kind != tc.kind {
			t.Errorf("parseLogRoot(%q) = %+v, %v; want kind %s", tc.in, root, err, tc.kind)
		}
	}
	if _, err := parseLogRoot("x=nope:/path"); err == nil {
		t.Error("parseLogRoot accepted an unknown kind")
	}
}

// importMachine is a machine with Homebrew jq and gh, and Claude logs where
// gh and jq ran in three repositories and rg (no manager) ran too.
func importMachine(t *testing.T) *machine { //nolint:funcorder // test helper before the tests
	t.Helper()
	m := newMachine(t)
	prefix := filepath.Join(m.root, "brew")
	m.bin.File("brew.json", `{"formulae":[{"name":"jq","installed":[{"version":"1.7.1"}]},{"name":"gh","installed":[{"version":"2.0.0"}]}]}`)
	gh := filepath.Join(prefix, "Cellar/gh/2.0.0/bin/gh")
	writeTestFile(t, gh, "#!/bin/sh\n")
	if err := os.Chmod(gh, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../Cellar/gh/2.0.0/bin/gh", filepath.Join(prefix, "bin/gh")); err != nil {
		t.Fatal(err)
	}
	home := m.env["HOME"]
	n := 0
	for _, r := range []string{"a", "b", "c"} {
		repo := filepath.Join(home, "src", r)
		writeTestFile(t, filepath.Join(repo, ".git", "HEAD"), "ref: refs/heads/main\n")
		for range 3 {
			n++
			line, _ := json.Marshal(map[string]any{"type": "assistant", "cwd": repo, "sessionId": fmt.Sprintf("s%d", n),
				"timestamp": time.Now().UTC().Format(time.RFC3339),
				"message": map[string]any{"id": fmt.Sprintf("m%d", n), "content": []any{map[string]any{"type": "tool_use", "id": fmt.Sprintf("t%d", n), "name": "Bash",
					"input": map[string]string{"command": "gh pr list | jq . && rg x"}}}}})
			writeTestFile(t, filepath.Join(home, ".claude", "projects", "p", fmt.Sprintf("s%d.jsonl", n)), string(line)+"\n")
		}
	}
	return m
}

func harnessSkillsFixture(t *testing.T, m *machine) { //nolint:funcorder // test helper before the tests
	t.Helper()
	user := m.env["HOME"]
	for _, folder := range []string{".claude/skills", ".codex/skills", ".grok/skills"} {
		mkdirTest(t, filepath.Join(user, filepath.FromSlash(folder)))
	}
	writeTestFile(t, filepath.Join(user, ".claude", "skills", "shared", "SKILL.md"), "# Shared\n")
	writeTestFile(t, filepath.Join(user, ".codex", "skills", "shared", "SKILL.md"), "# Shared\n")
	writeTestFile(t, filepath.Join(user, ".grok", "skills", "solo", "SKILL.md"), "# Solo\n")
}

func TestImportFromHarnessesText(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	harnessSkillsFixture(t, m)
	code, out, errOut := m.run("import", "--from", "harnesses", "--yes", "--dry-run")
	if code != 0 {
		t.Fatalf("code %d: %s", code, errOut)
	}
	golden(t, filepath.Join("testdata", "import-harnesses.golden"), []byte(out), *updateSkills)
}

func TestImportFromHarnessesNoTerminal(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	harnessSkillsFixture(t, m)
	code, _, errOut := m.run("import", "--from", "harnesses")
	if code != ExitUsage || !strings.Contains(errOut, "no terminal") || !strings.Contains(errOut, "--yes") {
		t.Fatalf("code %d, stderr %q", code, errOut)
	}
	if _, err := os.Stat(filepath.Join(m.root, "home", "toolbed.yaml")); err == nil {
		t.Fatal("import wrote the config with no answer")
	}
}

func TestImportFromHarnessesYes(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	harnessSkillsFixture(t, m)
	code, out, errOut := m.run("import", "--from", "harnesses", "--select", "shared", "--yes")
	if code != 0 {
		t.Fatalf("code %d: %s", code, errOut)
	}
	if !strings.Contains(out, "undo with: toolbed skills undo ") {
		t.Fatalf("output = %q", out)
	}
	cfg := readTestFile(t, filepath.Join(m.root, "home", "toolbed.yaml"))
	if !strings.Contains(cfg, "shared:\n    skills: own") {
		t.Fatalf("config =\n%s", cfg)
	}
	store := filepath.Join(m.root, "home", "skills", "shared")
	if got := readTestFile(t, filepath.Join(store, "SKILL.md")); got != "# Shared\n" {
		t.Fatalf("store = %q", got)
	}
	user := m.env["HOME"]
	if got := readLinkTarget(t, filepath.Join(user, ".claude", "skills", "shared")); got != store {
		t.Fatalf("claude link = %q", got)
	}
}

func readLinkTarget(t *testing.T, link string) string {
	t.Helper()
	target, err := os.Readlink(link)
	if err != nil {
		t.Fatalf("readlink %s: %v", link, err)
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(link), target)
	}
	return filepath.Clean(target)
}
