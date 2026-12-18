package cli

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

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

func mkdirTest(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
}

func golden(t *testing.T, path string, got []byte, update bool) {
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
