package toolbed

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trebi-ai/agent-toolbed/harness"
	"github.com/trebi-ai/agent-toolbed/internal/fakebin"
	"github.com/trebi-ai/agent-toolbed/mcpauth"
)

// slingLock adds sling with a download for darwin-arm64 to himalayaLock.
const slingLock = `  sling:
    version: 1.6.8
    source: github:slingdata-io/sling-cli
    bins: [sling]
    assets:
      darwin-arm64: {url: "https://example.com/sling_darwin_arm64.tar.gz", sha256: ` + sum2 + `}
`

func TestDoctorFix(t *testing.T) {
	t.Parallel()
	m := newDoctorMachine(t)
	rep, err := m.open(Options{}).Doctor(t.Context(), DoctorOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"links himalaya", "links jq", "links sling", "versions himalaya"}
	if got := problems(rep); !slices.Equal(got, want) {
		t.Fatalf("problems = %q, want %q\n%+v", got, want, rep.Findings)
	}
	rep, err = m.open(Options{}).Doctor(t.Context(), DoctorOptions{Fix: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := problems(rep); !slices.Equal(got, []string{"versions himalaya"}) {
		t.Fatalf("problems after the fix = %q\n%+v", got, rep.Findings)
	}
	if len(rep.Fixed) != 3 || rep.Problems() != 1 {
		t.Fatalf("fixed = %+v", rep.Fixed)
	}
	for _, f := range rep.Findings {
		if f.Area == "versions" && f.Fix != "toolbed pin himalaya" {
			t.Fatalf("version finding = %+v", f)
		}
	}
	entries, _ := NewBin(filepath.Join(m.home, "bin"), nil).Entries()
	if !slices.ContainsFunc(entries, func(e BinEntry) bool { return e.Command == "sling" && e.Stub && e.Tool == "sling" }) {
		t.Fatal("no stub for sling")
	}
	if target, _ := NewBin(filepath.Join(m.home, "bin"), nil).target("jq"); target != filepath.Join(m.prefix, "bin", "jq") {
		t.Fatalf("jq link = %q", target)
	}
}

func TestDoctorExtra(t *testing.T) {
	t.Parallel()
	m := newVersionMachine(t, nil)
	ran := false
	extra := Check{Area: "shell", Run: func(context.Context) ([]Finding, error) {
		f := Finding{Subject: "~/.bashrc", Level: LevelProblem, Text: "two blocks", Fix: "toolbed hook add"}
		return []Finding{f.WithFix(func(context.Context) error { ran = true; return nil })}, nil
	}}
	rep, err := m.open(Options{}).Doctor(t.Context(), DoctorOptions{Extra: []Check{extra}})
	if err != nil {
		t.Fatal(err)
	}
	last := rep.Findings[len(rep.Findings)-1]
	if last.Area != "shell" || last.Text != "two blocks" || !last.Fixable || ran {
		t.Fatalf("last finding = %+v, ran %v", last, ran)
	}
	if _, err := m.open(Options{}).Doctor(t.Context(), DoctorOptions{Extra: []Check{extra}, Fix: true}); err != nil || !ran {
		t.Fatalf("the fix of an extra check did not run: %v", err)
	}
}

func TestDoctorDryRun(t *testing.T) {
	t.Parallel()
	m := newDoctorMachine(t)
	rep, err := m.open(Options{}).Doctor(t.Context(), DoctorOptions{Fix: true, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	fixable := 0
	for _, f := range rep.Findings {
		if f.Fixable {
			fixable++
		}
	}
	if fixable != 3 || len(rep.Fixed) != 0 {
		t.Fatalf("fixable %d, fixed %+v", fixable, rep.Fixed)
	}
	if _, err := os.Lstat(filepath.Join(m.home, "bin", "sling")); err == nil {
		t.Fatal("a dry run wrote a stub")
	}
	if target, _ := os.Readlink(filepath.Join(m.home, "bin", "jq")); target != filepath.Join(m.prefix, "bin", "gone") {
		t.Fatalf("a dry run changed the jq link: %q", target)
	}
	if _, err := os.Stat(filepath.Join(m.home, "cache", "machine.json")); err == nil {
		t.Fatal("a dry run wrote the machine state")
	}
}

func TestDoctorJSON(t *testing.T) {
	t.Parallel()
	m := newDoctorMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  himalaya:\n  jq:\n  sling:\n    state: ~/.sling\n  gh:\n    state: ~/.config/gh\n")
	m.write(filepath.Join(m.user, ".sling", "env.yaml"), "x: 1\n")
	m.write(filepath.Join(m.home, "managers", "broken.yaml"), "name: [\n")
	b := m.open(Options{Logger: slog.New(slog.DiscardHandler), Getenv: func(string) string { return "" }})
	b.build = "1.0.0"
	b.lock.WrittenBy = "toolbed 0.1.0"
	rep, err := b.Doctor(t.Context(), DoctorOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = bytes.ReplaceAll(got, []byte(m.root), []byte("$TMP"))
	golden := filepath.Join("testdata", "doctor.golden.json")
	if *update {
		if err := os.WriteFile(golden, append(got, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if want := readFile(t, golden); string(got)+"\n" != want {
		t.Fatalf("Doctor =\n%s\nwant\n%s", got, want)
	}
}

func TestLockWrittenBy(t *testing.T) {
	t.Parallel()
	l, err := LoadLock(filepath.Join(t.TempDir(), "toolbed.lock"))
	if err != nil {
		t.Fatal(err)
	}
	l.build = "0.2.0"
	if err := l.Save(); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, l.Path()); got != "version: 1\nwritten_by: toolbed 0.2.0\ntools: {}\n" {
		t.Fatalf("lock = %q", got)
	}
}

// newDoctorMachine has himalaya 3.0.0 against a lock of 1.2.0, sling with
// no copy, and a link of jq to a missing file.
func newDoctorMachine(t *testing.T) *versionMachine { //nolint:funcorder // helper after the tests
	t.Helper()
	m := newVersionMachine(t, map[string]string{"himalaya": "3.0.0"})
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  himalaya:\n  jq:\n  sling:\n")
	m.write(filepath.Join(m.home, "toolbed.lock"), himalayaLock+slingLock)
	m.symlink(filepath.Join(m.prefix, "bin", "gone"), filepath.Join(m.home, "bin", "jq"))
	return m
}

func TestDoctorLogins(t *testing.T) {
	t.Parallel()
	m := newVersionMachine(t, nil)
	m.write(filepath.Join(m.home, "toolbed.yaml"), `version: 1
tools:
  badcheck:
    login: [badcli, auth, login]
    check: [badcli, auth, status]
  github-mcp:
    mcp:
      command: [github-mcp-server, stdio]
      env: [GH_TOKEN]
  ended:
    mcp: {url: https://mcp.ended.example/mcp, auth: oauth}
  linear:
    mcp: {url: https://mcp.linear.app/mcp, auth: oauth}
  soon:
    mcp: {url: https://mcp.soon.example/mcp, auth: oauth}
`)
	d := fakebin.New(t)
	m.path = append(m.path, d.Path())
	d.Program("badcli", "echo 'no login'; exit 1\n")
	b := m.open(Options{})
	st, err := b.store()
	if err != nil {
		t.Fatal(err)
	}
	endedKey, _ := mcpauth.KeyFor("https://mcp.ended.example/mcp")
	if err := st.Save(endedKey, mcpauth.Record{Tool: "ended", Ended: &mcpauth.Ended{
		At: time.Now(), Reason: "the server refused the refresh"}}); err != nil {
		t.Fatal(err)
	}
	linearKey, _ := mcpauth.KeyFor("https://mcp.linear.app/mcp")
	if err := st.Save(linearKey, mcpauth.Record{Tool: "linear", Token: &mcpauth.Token{
		AccessToken: "a", RefreshToken: "r", Expiry: time.Now().Add(48 * time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	soonKey, _ := mcpauth.KeyFor("https://mcp.soon.example/mcp")
	if err := st.Save(soonKey, mcpauth.Record{Tool: "soon", Token: &mcpauth.Token{
		AccessToken: "a", Expiry: time.Now().Add(2 * time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	rep, err := m.open(Options{}).Doctor(t.Context(), DoctorOptions{})
	if err != nil {
		t.Fatal(err)
	}
	sawProblem, sawNote, sawEnded := false, false, false
	for _, f := range rep.Findings {
		if f.Area != "Logins" {
			continue
		}
		switch f.Level {
		case LevelProblem:
			sawProblem = true
		case LevelNote:
			sawNote = true
		}
		if f.Subject == "ended" {
			sawEnded = true
			if f.Level != LevelProblem || f.Text != "the server refused the refresh" || f.Fix != "toolbed mcp login ended" {
				t.Fatalf("ended finding = %+v", f)
			}
		}
	}
	if !sawProblem || !sawNote || !sawEnded {
		t.Fatalf("findings = %+v", rep.Findings)
	}
}

// problems gives "<area> <subject>" of each problem.
func problems(r Report) []string { //nolint:funcorder // test helper before the tests
	var out []string
	for _, f := range r.Findings {
		if f.Level == LevelProblem {
			out = append(out, strings.TrimSpace(f.Area+" "+f.Subject))
		}
	}
	return out
}

func TestDoctorUnmanagedSkills(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	installHarnesses(t, m, harness.Claude, harness.Codex)
	writeSkillAt(t, m.user, ".claude/skills", "solo", "# Solo\n")
	b := m.open(Options{})
	if _, err := b.ImportSkills(t.Context(), ImportSkillsOptions{Select: []string{"solo"},
		Decisions: map[string]SkillDecision{"solo": {Choice: ChoiceOnly}}}); err != nil {
		t.Fatal(err)
	}
	newSkill := filepath.Join(m.user, ".claude", "skills", "newbie")
	m.write(filepath.Join(newSkill, "SKILL.md"), "# New\n")
	vendor := filepath.Join(m.user, ".claude", "skills", "synced")
	m.write(filepath.Join(vendor, "SKILL.md"), "# Vendor\n")
	rep, err := m.open(Options{}).Doctor(t.Context(), DoctorOptions{})
	if err != nil {
		t.Fatal(err)
	}
	notes := 0
	for _, f := range rep.Findings {
		if f.Area != "skills" || f.Level != LevelNote || !strings.Contains(f.Text, "new skill folder") {
			continue
		}
		notes++
		if strings.Contains(f.Text, vendor) || strings.Contains(f.Text, "synced") {
			t.Fatalf("a vendor folder gave a note: %+v", f)
		}
		if !strings.Contains(f.Text, newSkill) || !strings.Contains(f.Text, "import --from harnesses") {
			t.Fatalf("note = %+v", f)
		}
	}
	if notes != 1 {
		t.Fatalf("notes = %d, findings = %+v", notes, rep.Findings)
	}
}

func TestDoctorUnmanagedFast(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	installHarnesses(t, m, harness.Claude)
	file := filepath.Join(m.user, ".claude", "skills", "locked", "SKILL.md")
	m.write(file, "# Locked\n")
	if err := os.Chmod(file, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(file, 0o600) })
	rep, err := m.open(Options{}).Doctor(t.Context(), DoctorOptions{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range rep.Findings {
		if f.Area == "skills" && f.Level == LevelNote && strings.Contains(f.Text, "skill folders are not managed") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no unmanaged count note: %+v", rep.Findings)
	}
}

func TestDoctorNotesUntrustedSource(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	r := m.repo()
	m.write(filepath.Join(r, RepoFileName), "needs: [jq, yq]\ntools:\n  jq:\n    from: \"github:jqlang/jq@1.7.1\"\n  yq:\n    from: \"github:mikefarah/yq\"\n")
	b := m.open(Options{WorkDir: r})
	untrusted := func(t *testing.T) []string {
		t.Helper()
		rep, err := b.Doctor(t.Context(), DoctorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, f := range rep.Findings {
			if f.Text != "names a source in the repository file; trust the repository to use it" {
				continue
			}
			if f.Level != LevelNote || f.Fix != "toolbed trust "+b.tilde(r) {
				t.Errorf("finding = %+v", f)
			}
			out = append(out, f.Subject)
		}
		return out
	}
	if got := untrusted(t); !slices.Equal(got, []string{"jq", "yq"}) {
		t.Fatalf("notes = %q, want jq and yq", got)
	}
	tr, err := LoadTrust(b.Home().Trust())
	if err != nil {
		t.Fatal(err)
	}
	tr.Set(TrustedRepo{Root: r, Skills: map[string]SkillSource{}, Tools: map[string]Source{"jq": "github:jqlang/jq@1.7.1"}, At: testTime()})
	if err := tr.Save(); err != nil {
		t.Fatal(err)
	}
	if got := untrusted(t); !slices.Equal(got, []string{"yq"}) {
		t.Fatalf("notes = %q, want yq only", got)
	}
}

func TestDoctorSkillOnlyLock(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	installHarnesses(t, m, harness.Claude)
	writeStoreSkill(t, m, "notes", "# Notes\n")
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  notes:\n    skills: own\n")
	if _, err := m.open(Options{}).Sync(t.Context(), SyncOptions{Parts: []Part{PartSkills}}); err != nil {
		t.Fatal(err)
	}
	rep, err := m.open(Options{}).Doctor(t.Context(), DoctorOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range rep.Findings {
		if f.Area == "lock" && f.Subject == "notes" && f.Level == LevelProblem {
			t.Fatalf("skill-only lock finding = %+v", f)
		}
	}
}
