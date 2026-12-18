package toolbed

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/trebi-ai/agent-toolbed/harness"
)

func TestUninstallSkillLinks(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	installHarnesses(t, m, harness.Claude, harness.Codex)
	writeLocalSkill(t, m, "user-skill", "# User\n")
	m.write(filepath.Join(m.home, "toolbed.yaml"),
		"version: 1\ntools:\n  user-tool:\n    skills:\n      from: \"local:~/notes/skills/user-skill\"\n")
	r := m.repo()
	m.write(filepath.Join(r, RepoFileName), `tools:
  repo-tool:
    skills: {from: "local:./skills/repo-skill"}
`)
	m.write(filepath.Join(r, "skills", "repo-skill", "SKILL.md"), "# Repo\n")
	b := m.open(Options{WorkDir: r, Asker: yesAsker{}})
	if _, err := b.Sync(t.Context(), SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	userLink := filepath.Join(m.user, ".claude", "skills", "user-skill")
	projectLink := filepath.Join(r, ".claude", "skills", "repo-skill")
	exclude := filepath.Join(r, ".git", "info", "exclude")
	for _, p := range []string{userLink, projectLink, exclude} {
		if _, err := os.Lstat(p); err != nil {
			t.Fatalf("before uninstall %s: %v", p, err)
		}
	}
	keep := filepath.Join(m.user, ".claude", "skills", "keep")
	m.write(filepath.Join(keep, "SKILL.md"), "# Keep\n")
	rep, err := m.open(Options{WorkDir: r}).Uninstall(t.Context(), UninstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{userLink, projectLink} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatalf("the link %s stays: %v", p, err)
		}
		if !slices.Contains(rep.Removed, p) {
			t.Errorf("Removed %v misses %s", rep.Removed, p)
		}
	}
	if !slices.Contains(rep.Removed, exclude) {
		t.Errorf("Removed %v misses %s", rep.Removed, exclude)
	}
	if text := readFile(t, exclude); strings.Contains(text, "# >>> toolbed skills >>>") {
		t.Fatalf("the exclude block stays:\n%s", text)
	}
	if _, err := os.Stat(filepath.Join(keep, "SKILL.md")); err != nil {
		t.Fatalf("the user entry went: %v", err)
	}
	if _, err := os.Stat(filepath.Join(m.home, "skills")); err != nil {
		t.Fatalf("a plain uninstall removed the skill store: %v", err)
	}
	placed, err := harness.LoadPlaced(filepath.Join(m.home, "cache", "placed.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(placed.Skills) != 0 || len(placed.Excludes) != 0 {
		t.Fatalf("placed after uninstall = %+v", placed)
	}
}
