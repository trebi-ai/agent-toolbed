package cli

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	toolbed "github.com/trebi-ai/agent-toolbed"
	"github.com/trebi-ai/agent-toolbed/harness"
)

var updateSkills = flag.Bool("update-skills", false, "write the skill golden files")

func TestSkillsLsJSON(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	home := filepath.Join(m.root, "home")
	user := m.env["HOME"]
	writeTestFile(t, filepath.Join(home, "toolbed.yaml"), "version: 1\ntools:\n  report-style:\n    skills: own\n")
	store := filepath.Join(home, "skills", "report-style")
	writeTestFile(t, filepath.Join(store, "SKILL.md"), "# Report\n")
	mkdirTest(t, filepath.Join(user, ".claude", "skills"))
	link := filepath.Join(user, ".claude", "skills", "report-style")
	if err := os.Symlink(store, link); err != nil {
		t.Fatal(err)
	}
	placed, err := harness.LoadPlaced(filepath.Join(home, "cache", "placed.json"))
	if err != nil {
		t.Fatal(err)
	}
	placed.SetSkill(harness.PlacedSkill{Link: link, Target: store, Tool: "report-style", Skill: "report-style"})
	if err := placed.Save(); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := m.run("skills", "ls", "--json")
	if code != 0 {
		t.Fatalf("code %d, %s", code, errOut)
	}
	golden(t, filepath.Join("testdata", "skills-ls.json"), []byte(out), *updateSkills)
}

func TestDiffSkillText(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	home := filepath.Join(m.root, "home")
	m.bin.SkillCLI("mycli", map[string]string{"notes": "# Notes v2\n"})
	store := filepath.Join(home, "skills", "notes")
	writeTestFile(t, filepath.Join(store, "SKILL.md"), "# Notes v1\n")
	hash, err := toolbed.SkillHash(os.DirFS(store))
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(home, "toolbed.yaml"), "version: 1\ntools:\n  tool:\n    skills: {command: [mycli, skills, --setup, \"{dir}\"]}\n")
	writeTestFile(t, filepath.Join(home, "toolbed.lock"), "version: 1\ntools:\n  tool:\n    skills:\n      notes: "+hash+"\n")
	code, out, errOut := m.run("diff", "tool", "--skill")
	if code != 0 {
		t.Fatalf("code %d, %s", code, errOut)
	}
	golden(t, filepath.Join("testdata", "diff-skill.golden"), []byte(out), *updateSkills)
}

func TestDiffNeedsSkillFlag(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	code, _, errOut := m.run("diff", "jq")
	if code != ExitUsage || !strings.Contains(errOut, "--skill") {
		t.Fatalf("code %d, stderr %q", code, errOut)
	}
}

func TestTrustCommand(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	repo := filepath.Join(m.root, "repo")
	m.wd = repo
	mkdirTest(t, filepath.Join(repo, ".git"))
	writeTestFile(t, filepath.Join(repo, toolbed.RepoFileName), "tools:\n  notes:\n    skills: {from: \"local:./skills/notes\"}\n")
	writeTestFile(t, filepath.Join(repo, "skills", "notes", "SKILL.md"), "# Notes\n")
	code, out, errOut := m.run("trust")
	if code != 0 || !strings.Contains(out, "notes") || !strings.Contains(out, "local:./skills/notes") {
		t.Fatalf("trust: code %d, stdout %q, stderr %q", code, out, errOut)
	}
	trust, err := toolbed.LoadTrust(filepath.Join(m.root, "home", "trust.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !trust.Allows(repo, "notes", "local:./skills/notes") {
		t.Fatal("trust was not recorded")
	}
	code, out, errOut = m.run("trust", "--revoke")
	if code != 0 || !strings.Contains(out, "revoked trust") || !strings.Contains(out, "notes") {
		t.Fatalf("trust --revoke: code %d, stdout %q, stderr %q", code, out, errOut)
	}
	trust, err = toolbed.LoadTrust(filepath.Join(m.root, "home", "trust.json"))
	if err != nil {
		t.Fatal(err)
	}
	if trust.Allows(repo, "notes", "local:./skills/notes") {
		t.Fatal("trust was not revoked")
	}
}

func TestTrustCommandTools(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	repo := filepath.Join(m.root, "repo")
	m.wd = repo
	mkdirTest(t, filepath.Join(repo, ".git"))
	file := filepath.Join(repo, toolbed.RepoFileName)
	writeTestFile(t, file, "needs: [jq]\ntools:\n  jq:\n    from: \"github:jqlang/jq@1.7.1\"\n")
	code, out, errOut := m.run("trust", "--json")
	if code != 0 {
		t.Fatalf("trust --json: code %d, %s", code, errOut)
	}
	var res toolbed.TrustResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	want := []toolbed.TrustTool{{Tool: "jq", Source: "github:jqlang/jq@1.7.1", Trusted: true}}
	if !slices.Equal(res.Tools, want) || !strings.Contains(out, `"tools": [`) {
		t.Fatalf("tools = %+v, json %s", res.Tools, out)
	}
	trust, err := toolbed.LoadTrust(filepath.Join(m.root, "home", "trust.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !trust.AllowsTool(repo, "jq", "github:jqlang/jq@1.7.1") {
		t.Fatal("trust did not record the tool source")
	}
	code, out, errOut = m.run("trust", "--dry-run")
	if code != 0 || !strings.Contains(out, "tool jq  github:jqlang/jq@1.7.1  trusted") {
		t.Fatalf("trust --dry-run: code %d, stdout %q, stderr %q", code, out, errOut)
	}
	writeTestFile(t, file, "needs: [jq]\ntools:\n  jq:\n    from: \"github:jqlang/jq@1.8.0\"\n")
	code, out, errOut = m.run("trust", "--dry-run")
	if code != 0 || !strings.Contains(out, "tool jq  github:jqlang/jq@1.8.0  not trusted") {
		t.Fatalf("trust --dry-run after a change: code %d, stdout %q, stderr %q", code, out, errOut)
	}
	// A repository with no tool source gives an empty list, not null.
	writeTestFile(t, file, "needs: [jq]\n")
	code, out, errOut = m.run("trust", "--dry-run", "--json")
	if code != 0 || !strings.Contains(out, `"tools": []`) {
		t.Fatalf("trust --dry-run --json: code %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestWhichSkill(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	home := filepath.Join(m.root, "home")
	user := m.env["HOME"]
	writeTestFile(t, filepath.Join(home, "toolbed.yaml"), "version: 1\ntools:\n  report-style:\n    skills: own\n")
	writeTestFile(t, filepath.Join(home, "skills", "report-style", "SKILL.md"), "# Report\n")
	writeTestFile(t, filepath.Join(user, ".claude", "skills", "report-style", "SKILL.md"), "# Mine\n")
	code, out, errOut := m.run("which", "skill", "report-style")
	if code != 0 || !strings.Contains(out, "skill of report-style") || !strings.Contains(out, "(yours)") {
		t.Fatalf("which skill: code %d, stdout %q, stderr %q", code, out, errOut)
	}
	code, out, errOut = m.run("which", "skill", "report-style", "--json")
	if code != 0 || !strings.Contains(out, `"yours": true`) {
		t.Fatalf("which skill json: code %d, stdout %q, stderr %q", code, out, errOut)
	}
	code, out, errOut = m.run("which", "--", "skill")
	if code != 0 || !strings.Contains(out, "skill: not on PATH") {
		t.Fatalf("which -- skill: code %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestSkillsScanText(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	scanFixture(t, m)
	code, out, errOut := m.run("skills", "scan")
	if code != 0 {
		t.Fatalf("code %d: %s", code, errOut)
	}
	golden(t, filepath.Join("testdata", "skills-scan.txt"), []byte(out), *updateSkills)
	if !strings.Contains(out, "Run: toolbed import --from harnesses") {
		t.Fatalf("no import hint in %q", out)
	}
}

func TestSkillsScanJSON(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	scanFixture(t, m)
	code, out, errOut := m.run("skills", "scan", "--json")
	if code != 0 {
		t.Fatalf("code %d: %s", code, errOut)
	}
	golden(t, filepath.Join("testdata", "skills-scan.json"), []byte(out), *updateSkills)
}

func TestSkillsLsAll(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	user := m.env["HOME"]
	home := filepath.Join(m.root, "home")
	writeTestFile(t, filepath.Join(home, "toolbed.yaml"),
		"version: 1\ntools:\n  report-style:\n    skills: own\n")
	writeTestFile(t, filepath.Join(user, ".claude", "skills", "report-style", "SKILL.md"), "# Report\n")
	writeTestFile(t, filepath.Join(user, ".claude", "skills", "loose", "SKILL.md"), "# Loose\n")
	code, out, errOut := m.run("skills", "ls", "--json")
	if code != 0 {
		t.Fatalf("ls: code %d, %s", code, errOut)
	}
	var plain []toolbed.SkillRow
	if err := json.Unmarshal([]byte(out), &plain); err != nil {
		t.Fatal(err)
	}
	for _, r := range plain {
		if r.Name == "loose" {
			t.Fatalf("skills ls listed an unmanaged entry: %+v", r)
		}
	}
	code, out, errOut = m.run("skills", "ls", "--all", "--json")
	if code != 0 {
		t.Fatalf("ls --all: code %d, %s", code, errOut)
	}
	var all []toolbed.SkillRow
	if err := json.Unmarshal([]byte(out), &all); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, r := range all {
		counts[r.Name]++
		if r.Name == "loose" && (string(r.Status) != "one_harness" || len(r.Harnesses) != 1 ||
			r.Harnesses[0] != harness.Claude) {
			t.Fatalf("loose row = %+v", r)
		}
	}
	if counts["report-style"] != 1 {
		t.Fatalf("declared row count = %d, all = %+v", counts["report-style"], all)
	}
	if counts["loose"] != 1 {
		t.Fatalf("loose row count = %d, all = %+v", counts["loose"], all)
	}
}
func mkdirTest(t *testing.T, dir string) { //nolint:funcorder // test helper before the tests
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
}

func golden(t *testing.T, path string, got []byte, update bool) { //nolint:funcorder // test helper before the tests
	t.Helper()
	if update {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("golden %s =\n%s\nwant\n%s", path, got, want)
	}
}

func scanFixture(t *testing.T, m *machine) { //nolint:funcorder // test helper before the tests
	t.Helper()
	user := m.env["HOME"]
	fixed := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	mkdirTest(t, filepath.Join(user, ".claude"))
	mkdirTest(t, filepath.Join(user, ".codex"))
	mkdirTest(t, filepath.Join(user, ".grok"))
	mkdirs := []struct{ folder, name, body string }{
		{".claude/skills", "shared", "# Shared\n"},
		{".agents/skills", "shared", "# Shared\n"},
		{".claude/skills", "conflict", "# One\n"},
		{".codex/skills", "conflict", "# Two\n"},
		{".grok/skills", "solo", "# Solo\n"},
		{".claude/skills", "synced", "# Vendor\n"},
	}
	for _, d := range mkdirs {
		dir := filepath.Join(user, d.folder, d.name)
		mkdirTest(t, dir)
		writeTestFile(t, filepath.Join(dir, "SKILL.md"), d.body)
		if err := os.Chtimes(dir, fixed, fixed); err != nil {
			t.Fatal(err)
		}
	}
	empty := filepath.Join(user, ".claude", "skills", "empty")
	mkdirTest(t, empty)
	if err := os.Chtimes(empty, fixed, fixed); err != nil {
		t.Fatal(err)
	}
}

func TestSkillsUndoList(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	harnessSkillsFixture(t, m)
	code, out, errOut := m.run("import", "--from", "harnesses", "--select", "shared", "--yes", "--json")
	if code != 0 {
		t.Fatalf("import code %d: %s", code, errOut)
	}
	var rep toolbed.SkillImportReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = m.run("skills", "undo")
	if code != ExitUsage || !strings.Contains(errOut, "name a stamp") {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out, errOut)
	}
	if !strings.Contains(out, rep.Stamp) {
		t.Fatalf("list = %q, want stamp %s", out, rep.Stamp)
	}
}

func TestSkillsUndo(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	harnessSkillsFixture(t, m)
	user := m.env["HOME"]
	code, out, errOut := m.run("import", "--from", "harnesses", "--select", "shared", "--yes", "--json")
	if code != 0 {
		t.Fatalf("import code %d: %s", code, errOut)
	}
	var rep toolbed.SkillImportReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = m.run("skills", "undo", rep.Stamp)
	if code != 0 || !strings.Contains(out, "put back from the backup") {
		t.Fatalf("undo code %d, stdout %q, stderr %q", code, out, errOut)
	}
	for _, folder := range []string{".claude/skills/shared", ".codex/skills/shared"} {
		p := filepath.Join(user, filepath.FromSlash(folder))
		st, err := os.Lstat(p)
		if err != nil || st.Mode()&os.ModeSymlink != 0 {
			t.Fatalf("%s after undo: %v, %v", p, st, err)
		}
		if got := readTestFile(t, filepath.Join(p, "SKILL.md")); got != "# Shared\n" {
			t.Fatalf("%s = %q", p, got)
		}
	}
	if _, err := os.Stat(filepath.Join(m.root, "home", "toolbed.yaml")); err == nil {
		t.Fatal("undo left the config")
	}
}
