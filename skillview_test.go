package toolbed

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/trebi-ai/agent-toolbed/harness"
	"github.com/trebi-ai/agent-toolbed/internal/fakebin"
)

func TestSkillList(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	installHarnesses(t, m, harness.Claude, harness.Codex, harness.OpenCode, harness.OMP)
	d := fakebin.New(t)
	m.path = append(m.path, d.Path())
	d.SkillCLI("slackcli", map[string]string{"slack-cli": "# Slack\n"})
	writeStoreSkill(t, m, "report-style", "# Report\n")
	writeStoreSkill(t, m, "notes-style", "# Notes style\n")
	writeStoreSkill(t, m, "notes-style@codex", "# Notes style codex\n")
	writeStoreSkill(t, m, "humanizer", "# Humanizer\n")
	humanizerHash, err := SkillHash(os.DirFS(filepath.Join(m.home, "skills", "humanizer")))
	if err != nil {
		t.Fatal(err)
	}
	m.write(filepath.Join(m.home, "toolbed.lock"), "version: 1\ntools:\n  humanizer:\n    skills:\n      humanizer: {sha256: \""+humanizerHash+"\", commit: a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2}\n")
	m.write(filepath.Join(m.home, "toolbed.yaml"), `version: 1
tools:
  slack-cli:
    skills: {command: [slackcli, skills, --setup, "{dir}"]}
  humanizer:
    skills:
      from: "github:owner/repo/skills/humanizer"
  report-style:
    skills: own
  notes-style:
    skills:
      from: own
      for: {codex: notes-style@codex}
`)
	if _, err := m.open(Options{Asker: yesAsker{}}).Sync(t.Context(), SyncOptions{Tools: []string{"slack-cli", "report-style", "notes-style"}, Parts: []Part{PartSkills}}); err != nil {
		t.Fatal(err)
	}
	userSkill := filepath.Join(m.user, ".claude", "skills", "humanizer")
	m.write(filepath.Join(userSkill, "SKILL.md"), "# Mine\n")
	codexHumanizer := filepath.Join(m.user, ".codex", "skills", "humanizer")
	m.symlink(filepath.Join(m.home, "skills", "humanizer"), codexHumanizer)
	placed, err := harness.LoadPlaced(filepath.Join(m.home, "cache", "placed.json"))
	if err != nil {
		t.Fatal(err)
	}
	placed.SetSkill(harness.PlacedSkill{Link: codexHumanizer, Target: filepath.Join(m.home, "skills", "humanizer"), Tool: "humanizer", Skill: "humanizer"})
	if err := placed.Save(); err != nil {
		t.Fatal(err)
	}
	rows, err := m.open(Options{}).SkillList(t.Context(), SkillListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 4 {
		t.Fatalf("rows = %+v", rows)
	}
	byName := map[string]SkillRow{}
	for _, r := range rows {
		byName[r.Name] = r
	}
	all4 := []harness.ID{harness.Claude, harness.Codex, harness.OpenCode, harness.OMP}
	slack := byName["slack-cli"]
	if slack.Tool != "slack-cli" || slack.Kind != SkillCommand || !slack.Pointer || slack.Source != "slackcli skills --setup" ||
		slack.Status != SkillPlaced || !slices.Equal(slack.Harnesses, all4) || len(slack.Placed) != 4 ||
		slack.Path != filepath.Join(m.home, "skills", "slack-cli") || slack.Hash == "" || slack.Locked == "" {
		t.Errorf("slack-cli row = %+v", slack)
	}
	humanizer := byName["humanizer"]
	if humanizer.Tool != "humanizer" || humanizer.Kind != SkillGitHub || humanizer.Source != "github a1b2c3d" ||
		humanizer.Status != SkillYours || !slices.Equal(humanizer.Harnesses, all4) ||
		!humanizer.Placed[harness.Codex] || humanizer.Placed[harness.Claude] || humanizer.Placed[harness.OpenCode] || humanizer.Placed[harness.OMP] {
		t.Errorf("humanizer row = %+v", humanizer)
	}
	report := byName["report-style"]
	if report.Kind != SkillOwn || report.Source != "own" || report.Status != SkillPlaced || report.Tool != "report-style" {
		t.Errorf("report-style row = %+v", report)
	}
	over := byName["notes-style"]
	if over.Kind != SkillOwn || over.Source != "own, codex: @codex" || over.Status != SkillPlaced ||
		over.Variants[harness.Codex] != filepath.Join(m.home, "skills", "notes-style@codex") {
		t.Errorf("notes-style row = %+v", over)
	}
}

func TestSkillListNoCommand(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	d := fakebin.New(t)
	m.path = append(m.path, d.Path())
	d.Program("badcli", "echo \"$@\" >>\"$FAKE_DIR/.out/called\"\nexit 2\n")
	writeStoreSkill(t, m, "badcli", "# Bad\n")
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  badcli:\n    skills: {command: [badcli, skills, --setup, \"{dir}\"]}\n")
	if _, err := m.open(Options{}).SkillList(t.Context(), SkillListOptions{}); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(d.Path(), ".out", "called")); err == nil && len(data) > 0 {
		t.Fatalf("SkillList ran the command: %q", data)
	}
}

func TestSkillsFor(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	writeStoreSkill(t, m, "notes", "# Notes\n")
	needs := m.write(filepath.Join(m.root, "needs.yaml"), `tools:
  notes:
    skills: own
  missing:
    skills: own
`)
	b := m.open(Options{Needs: []string{needs}})
	rows, err := b.SkillsFor(t.Context(), []string{"notes"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Name != "notes" || rows[0].Path != filepath.Join(m.home, "skills", "notes") || rows[0].Status == SkillMissing {
		t.Fatalf("notes rows = %+v", rows)
	}
	rows, err = b.SkillsFor(t.Context(), []string{"missing"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Status != SkillMissing || rows[0].Path != filepath.Join(m.home, "skills", "missing") {
		t.Fatalf("missing rows = %+v", rows)
	}
	if _, err := b.SkillsFor(t.Context(), []string{"nope"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("nope err = %v, want ErrNotFound", err)
	}
}

func TestWhichSkill(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	installHarnesses(t, m, harness.Claude, harness.Codex)
	writeStoreSkill(t, m, "report-style", "# Report\n")
	m.write(filepath.Join(m.user, ".claude", "skills", "report-style", "SKILL.md"), "# Mine\n")
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  report-style:\n    skills: own\n")
	if _, err := m.open(Options{Asker: yesAsker{}}).Sync(t.Context(), SyncOptions{Parts: []Part{PartSkills}}); err != nil {
		t.Fatal(err)
	}
	w, err := m.open(Options{}).WhichSkill(t.Context(), "report-style")
	if err != nil {
		t.Fatal(err)
	}
	if w.Status != SkillYours || len(w.Seen[harness.Claude]) != 1 || !w.Seen[harness.Claude][0].Yours ||
		len(w.Seen[harness.Codex]) != 1 || w.Seen[harness.Codex][0].Yours {
		t.Fatalf("WhichSkill = %+v", w)
	}
	if w.Seen[harness.Claude][0].Path != filepath.Join(m.user, ".claude", "skills", "report-style") {
		t.Fatalf("claude seen = %+v", w.Seen[harness.Claude])
	}
	if _, err := m.open(Options{}).WhichSkill(t.Context(), "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("nope err = %v, want ErrNotFound", err)
	}
}

func TestSkillDiffCommand(t *testing.T) {
	t.Parallel()
	m, d := newSkillMachine(t)
	d.SkillCLI("mycli", map[string]string{"notes": "# Notes v1\n"})
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  tool:\n    skills: {command: [mycli, skills, --setup, \"{dir}\"]}\n")
	m.write(filepath.Join(m.home, "toolbed.lock"), "version: 1\ntools: {}\n")
	if _, err := m.open(Options{}).Sync(t.Context(), SyncOptions{Parts: []Part{PartSkills}}); err != nil {
		t.Fatal(err)
	}
	lock, err := LoadLock(filepath.Join(m.home, "toolbed.lock"))
	if err != nil {
		t.Fatal(err)
	}
	e, _ := lock.Entry("tool")
	oldHash := e.Skills["notes"].SHA256
	d.SkillCLI("mycli", map[string]string{"notes": "# Notes v2\n"})
	diffs, err := m.open(Options{}).SkillDiff(t.Context(), "tool")
	if err != nil {
		t.Fatal(err)
	}
	if len(diffs) != 1 || diffs[0].Skill != "notes" || diffs[0].Locked != oldHash || diffs[0].Fresh == oldHash {
		t.Fatalf("diffs = %+v", diffs)
	}
	if len(diffs[0].Files) != 1 {
		t.Fatalf("files = %+v", diffs[0].Files)
	}
	f := diffs[0].Files[0]
	if f.Path != "SKILL.md" || f.Change != FileChanged || string(f.Before) != "# Notes v1\n" || string(f.After) != "# Notes v2\n" {
		t.Fatalf("file diff = %+v", f)
	}
	if got := readFile(t, filepath.Join(m.home, "skills", "notes", "SKILL.md")); got != "# Notes v1\n" {
		t.Fatalf("SkillDiff changed the store: %q", got)
	}
	if entries, err := os.ReadDir(filepath.Join(m.home, "cache", "skills")); err == nil && len(entries) != 0 {
		t.Fatalf("temporary folders stay: %v", entries)
	}
}

func TestSkillDiffGitHub(t *testing.T) {
	t.Parallel()
	oldCommit := strings.Repeat("a", 40)
	newCommit := strings.Repeat("b", 40)
	tarball := makeTar(t, []tarFile{{name: "o-r-abc/skills/humanizer/SKILL.md", body: "# New\n"}})
	var commitPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/commits/"):
			commitPath = r.URL.Path
			_, _ = w.Write([]byte(newCommit + "\n"))
		case strings.Contains(r.URL.Path, "/tarball/"):
			_, _ = w.Write(tarball)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	m := newFakeMachine(t)
	store := writeStoreSkill(t, m, "humanizer", "# Old\n")
	oldHash, err := SkillHash(os.DirFS(store))
	if err != nil {
		t.Fatal(err)
	}
	m.write(filepath.Join(m.home, "toolbed.lock"), "version: 1\ntools:\n  humanizer:\n    skills:\n      humanizer: {sha256: \""+oldHash+"\", commit: "+oldCommit+"}\n")
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  humanizer:\n    skills:\n      from: \"github:o/r/skills/humanizer@main\"\n")
	b := m.open(Options{GitHubAPI: srv.URL, HTTPClient: srv.Client()})
	diffs, err := b.SkillDiff(t.Context(), "humanizer")
	if err != nil {
		t.Fatal(err)
	}
	if commitPath != "/repos/o/r/commits/main" {
		t.Fatalf("commit path = %q", commitPath)
	}
	if len(diffs) != 1 || diffs[0].Skill != "humanizer" || diffs[0].Commit != newCommit || diffs[0].Locked != oldHash || diffs[0].Fresh == oldHash {
		t.Fatalf("diffs = %+v", diffs)
	}
	if len(diffs[0].Files) != 1 || diffs[0].Files[0].Path != "SKILL.md" || string(diffs[0].Files[0].After) != "# New\n" {
		t.Fatalf("files = %+v", diffs[0].Files)
	}
}

func TestSkillDiffNoLocal(t *testing.T) {
	t.Parallel()
	m, d := newSkillMachine(t)
	d.SkillCLI("mycli", map[string]string{"notes": "# Notes\n"})
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  tool:\n    skills: {command: [mycli, skills, --setup, \"{dir}\"]}\n")
	m.write(filepath.Join(m.home, "toolbed.lock"), "version: 1\ntools: {}\n")
	diffs, err := m.open(Options{}).SkillDiff(t.Context(), "tool")
	if err != nil {
		t.Fatal(err)
	}
	if len(diffs) != 1 || !diffs[0].NoLocal || len(diffs[0].Files) != 1 || diffs[0].Files[0].Change != FileAdded {
		t.Fatalf("diffs = %+v", diffs)
	}
	if _, err := os.Stat(filepath.Join(m.home, "skills", "notes")); !os.IsNotExist(err) {
		t.Fatalf("SkillDiff made the store copy: %v", err)
	}
}

func TestDoctorSkills(t *testing.T) {
	t.Parallel()
	t.Run("missing copy", func(t *testing.T) {
		t.Parallel()
		m := newFakeMachine(t)
		m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  report-style:\n    skills: own\n")
		rep, err := m.open(Options{}).Doctor(t.Context(), DoctorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if !hasSkillProblem(rep, "report-style", "no store copy") {
			t.Fatalf("findings = %+v", rep.Findings)
		}
	})
	t.Run("broken link and fix", func(t *testing.T) {
		t.Parallel()
		m := newFakeMachine(t)
		installHarnesses(t, m, harness.Claude)
		writeStoreSkill(t, m, "report-style", "# Report\n")
		m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  report-style:\n    skills: own\n")
		if _, err := m.open(Options{}).Sync(t.Context(), SyncOptions{Parts: []Part{PartSkills}}); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(m.user, ".claude", "skills", "report-style")
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
		rep, err := m.open(Options{}).Doctor(t.Context(), DoctorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if !hasSkillProblem(rep, m.open(Options{}).tilde(link), "owned skill link is gone") {
			t.Fatalf("findings = %+v", rep.Findings)
		}
		rep, err = m.open(Options{}).Doctor(t.Context(), DoctorOptions{Fix: true})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(link); err != nil {
			t.Fatalf("the fix did not make the link: %v\n%+v", err, rep)
		}
		if len(rep.Fixed) == 0 {
			t.Fatalf("fixed = %+v", rep.Fixed)
		}
	})
	t.Run("clash", func(t *testing.T) {
		t.Parallel()
		m := newFakeMachine(t)
		writeStoreSkill(t, m, "shared", "# Shared\n")
		one := filepath.Join(m.root, "one", "shared")
		two := filepath.Join(m.root, "two", "shared")
		m.write(filepath.Join(one, "SKILL.md"), "# One\n")
		m.write(filepath.Join(two, "SKILL.md"), "# Two\n")
		m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  first:\n    skills:\n      from: \"local:"+one+"\"\n  second:\n    skills:\n      from: \"local:"+two+"\"\n")
		rep, err := m.open(Options{}).Doctor(t.Context(), DoctorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if !hasSkillProblem(rep, "shared", "two tools give this skill") {
			t.Fatalf("findings = %+v", rep.Findings)
		}
	})
	t.Run("fresh differs", func(t *testing.T) {
		t.Parallel()
		m := newFakeMachine(t)
		writeStoreSkill(t, m, "report-style", "# Report\n")
		m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  report-style:\n    skills: own\n")
		oldHash := "sha256:" + strings.Repeat("a", 64)
		newHash := "sha256:" + strings.Repeat("b", 64)
		m.write(filepath.Join(m.home, "toolbed.lock"), "version: 1\ntools:\n  report-style:\n    version: 1.0.0\n    skills:\n      report-style: "+oldHash+"\n")
		m.write(filepath.Join(m.home, "cache", "machine.json"), `{"version": 1, "skills": {"report-style": {"tool": "report-style", "fresh": "`+newHash+`", "version": "1.0.0"}}}`)
		rep, err := m.open(Options{}).Doctor(t.Context(), DoctorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if !hasSkillNote(rep, "report-style", "fresh hash") {
			t.Fatalf("findings = %+v", rep.Findings)
		}
	})
	t.Run("user entry and overlap", func(t *testing.T) {
		t.Parallel()
		m := newFakeMachine(t)
		installHarnesses(t, m, harness.Claude, harness.Codex)
		writeStoreSkill(t, m, "report-style", "# Report\n")
		writeStoreSkill(t, m, "dup", "# Dup\n")
		m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  report-style:\n    skills: own\n  dup:\n    skills: own\n")
		m.write(filepath.Join(m.user, ".claude", "skills", "report-style", "SKILL.md"), "# Mine\n")
		m.write(filepath.Join(m.user, ".codex", "skills", "dup", "SKILL.md"), "# Mine 1\n")
		m.write(filepath.Join(m.user, ".agents", "skills", "dup", "SKILL.md"), "# Mine 2\n")
		rep, err := m.open(Options{}).Doctor(t.Context(), DoctorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if !hasSkillNote(rep, "report-style", "yours in claude") || !hasSkillNote(rep, "dup", "sees dup in 2 folders") {
			t.Fatalf("findings = %+v", rep.Findings)
		}
	})
	t.Run("untrusted repository", func(t *testing.T) {
		t.Parallel()
		m := newFakeMachine(t)
		writeStoreSkill(t, m, "notes", "# Notes\n")
		root := m.repo()
		m.write(filepath.Join(root, RepoFileName), "tools:\n  notes:\n    skills: {from: \"local:./skills/notes\"}\n")
		m.write(filepath.Join(root, "skills", "notes", "SKILL.md"), "# Notes\n")
		rep, err := m.open(Options{WorkDir: root}).Doctor(t.Context(), DoctorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if !hasSkillNote(rep, root, "not trusted") {
			t.Fatalf("findings = %+v", rep.Findings)
		}
	})
	t.Run("orphan lock skill", func(t *testing.T) {
		t.Parallel()
		m := newFakeMachine(t)
		m.write(filepath.Join(m.home, "toolbed.lock"), "version: 1\ntools:\n  ghost:\n    skills:\n      old: sha256:"+strings.Repeat("a", 64)+"\n")
		rep, err := m.open(Options{}).Doctor(t.Context(), DoctorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if !hasSkillNote(rep, "old", "no entry declares") {
			t.Fatalf("findings = %+v", rep.Findings)
		}
		if _, err := m.open(Options{}).Doctor(t.Context(), DoctorOptions{Fix: true}); err != nil {
			t.Fatal(err)
		}
		lock, err := LoadLock(filepath.Join(m.home, "toolbed.lock"))
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := lock.Entry("ghost"); ok {
			t.Fatalf("orphan skill stayed in lock: %+v", lock.Tools)
		}
	})
}

func TestSkillListSkipsHarnessesWithoutSkillFolder(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	installHarnesses(t, m, harness.Claude, harness.Cursor)
	writeStoreSkill(t, m, "report", "# Report\n")
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  report:\n    skills: own\n")
	b := m.open(Options{})
	rep, err := b.Sync(t.Context(), SyncOptions{Parts: []Part{PartSkills}})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range rep.SkillNotes {
		if n.Kind == harness.NoteNoCover && slices.Contains(n.Harnesses, harness.Cursor) {
			t.Fatalf("cursor skill note = %+v", n)
		}
	}
	rows, err := b.SkillList(t.Context(), SkillListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.Name != "report" {
			continue
		}
		if !slices.Equal(row.Harnesses, []harness.ID{harness.Claude}) || row.Status != SkillPlaced || !row.Placed[harness.Claude] || len(row.Placed) != 1 {
			t.Fatalf("report row = %+v", row)
		}
		return
	}
	t.Fatal("report row missing")
}

func writeStoreSkill(t *testing.T, m *fakeMachine, name, text string) string {
	t.Helper()
	dir := filepath.Join(m.home, "skills", name)
	m.write(filepath.Join(dir, "SKILL.md"), text)
	return dir
}

func hasSkillProblem(rep Report, subject, text string) bool {
	for _, f := range rep.Findings {
		if f.Area == "skills" && f.Level == LevelProblem && f.Subject == subject && strings.Contains(f.Text, text) {
			return true
		}
	}
	return false
}

func hasSkillNote(rep Report, subject, text string) bool {
	for _, f := range rep.Findings {
		if f.Area == "skills" && f.Level == LevelNote && f.Subject == subject && strings.Contains(f.Text, text) {
			return true
		}
	}
	return false
}
