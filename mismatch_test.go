package toolbed

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trebi-ai/agent-toolbed/internal/fakebin"
)

// versionMachine is a fake machine with a Homebrew that logs each call to
// .out/brew.calls and a fake mise that locks himalaya 3.0.0.
type versionMachine struct {
	*fakeMachine
	formulae map[string]string
}

// himalayaLock has himalaya 1.2.0 for four platforms and jq 1.7.1 from a
// system manager.
const himalayaLock = `version: 1
tools:
  himalaya:
    version: 1.2.0
    source: github:pimalaya/himalaya
    bins: [himalaya]
    assets:
      darwin-arm64: {url: "https://example.com/himalaya-1.2.0-darwin-arm64.tgz", sha256: ` + sum1 + `}
      darwin-amd64: {url: "https://example.com/himalaya-1.2.0-darwin-amd64.tgz", sha256: ` + sum1 + `}
      linux-amd64: {url: "https://example.com/himalaya-1.2.0-linux-amd64.tgz", sha256: ` + sum1 + `}
      linux-arm64: {url: "https://example.com/himalaya-1.2.0-linux-arm64.tgz", sha256: ` + sum1 + `}
  jq:
    version: 1.7.1
    source: system
    bins: [jq]
    system: {brew: jq}
`

// himalayaMiseLock is the mise.lock of himalaya 3.0.0.
var himalayaMiseLock = "lockfile_version = 5\n\n[[tools.\"github:pimalaya/himalaya\"]]\nversion = \"3.0.0\"\nbackend = \"github:pimalaya/himalaya\"\n" +
	misePlatform("macos-arm64") + misePlatform("macos-x64") + misePlatform("linux-x64") + misePlatform("linux-arm64")

func TestMachineChangedCheap(t *testing.T) {
	t.Parallel()
	m := newVersionMachine(t, map[string]string{"himalaya": "3.0.0"})
	if _, err := m.open(Options{}).Mismatches(t.Context()); err != nil {
		t.Fatal(err)
	}
	if m.calls() == "" {
		t.Fatal("the first call ran no owner lookup")
	}
	m.resetCalls()
	if _, err := m.open(Options{}).Mismatches(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := m.calls(); got != "" {
		t.Fatalf("an unchanged stamp ran brew: %q", got)
	}
	real := filepath.Join(m.prefix, "Cellar", "himalaya", "3.0.0", "bin", "himalaya")
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(real, later, later); err != nil {
		t.Fatal(err)
	}
	if _, err := m.open(Options{}).Mismatches(t.Context()); err != nil {
		t.Fatal(err)
	}
	if m.calls() == "" {
		t.Fatal("a new mtime ran no owner lookup")
	}
	m.resetCalls()
	if _, err := m.open(Options{}).Mismatches(t.Context()); err != nil || m.calls() != "" {
		t.Fatalf("second call after the change: %v, calls %q", err, m.calls())
	}
	st, err := loadMachine(filepath.Join(m.home, "cache", "machine.json"))
	if err != nil || !st.Links["himalaya"].MTime.Equal(later.Truncate(0)) || st.Links["himalaya"].Version != "3.0.0" {
		t.Fatalf("stamp = %+v, %v", st.Links["himalaya"], err)
	}
}

func TestMismatches(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		tools   map[string]string
		config  string
		lock    string
		kept    bool
		nvmrc   string
		want    []string
		wantKep bool
	}{
		{name: "brew upgrade with minor", tools: map[string]string{"himalaya": "3.0.0"}, want: []string{"himalaya 1.2.0→3.0.0"}},
		{name: "a patch with minor", tools: map[string]string{"himalaya": "1.2.5"}},
		{name: "a patch with exact", tools: map[string]string{"himalaya": "1.2.5"},
			config: "  himalaya:\n    version_match: exact\n", want: []string{"himalaya 1.2.0→1.2.5"}},
		{name: "kept", tools: map[string]string{"himalaya": "3.0.0"}, kept: true, want: []string{"himalaya 1.2.0→3.0.0"}, wantKep: true},
		{name: "a runtime with a folder pin", tools: map[string]string{"node": "22.1.0"}, config: "  node:\n",
			lock: "  node:\n    version: 20.11.0\n    source: aqua:nodejs/node\n", nvmrc: "22\n"},
		{name: "a runtime with no folder pin", tools: map[string]string{"node": "22.1.0"}, config: "  node:\n",
			lock: "  node:\n    version: 20.11.0\n    source: aqua:nodejs/node\n", want: []string{"node 20.11.0→22.1.0"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := newVersionMachine(t, tt.tools)
			if tt.config != "" {
				m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  jq:\n"+tt.config)
			}
			if tt.lock != "" {
				m.write(filepath.Join(m.home, "toolbed.lock"), himalayaLock+tt.lock)
			}
			if tt.kept {
				m.write(filepath.Join(m.home, "cache", "machine.json"), `{"version": 1, "kept": {"himalaya": "1.2.0"}}`)
			}
			r := m.repo()
			if tt.nvmrc != "" {
				m.write(filepath.Join(r, ".nvmrc"), tt.nvmrc)
			}
			got, err := m.open(Options{WorkDir: filepath.Join(r, "sub")}).Mismatches(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, mm := range got {
				ids = append(ids, mm.ID())
				if mm.Kept != tt.wantKep || mm.Manager != "brew" || mm.Path != filepath.Join(m.prefix, "bin", mm.Tool) {
					t.Errorf("mismatch = %+v", mm)
				}
			}
			if !slices.Equal(ids, tt.want) {
				t.Fatalf("mismatches = %q, want %q", ids, tt.want)
			}
		})
	}
}

func TestNoticesOnce(t *testing.T) {
	t.Parallel()
	m := newVersionMachine(t, map[string]string{"himalaya": "3.0.0"})
	now := time.Date(2026, 12, 7, 10, 14, 0, 0, time.UTC)
	notices := func(once bool) []Notice {
		t.Helper()
		ns, err := m.open(Options{}).Notices(t.Context(), NoticeOptions{Once: once, Now: now})
		if err != nil {
			t.Fatal(err)
		}
		return ns
	}
	first := notices(true)
	want := "toolbed: himalaya is 3.0.0 here, the lock says 1.2.0. Run: toolbed pin himalaya (or pin --keep)"
	if len(first) != 1 || first[0].Text != want || first[0].ID != "himalaya 1.2.0→3.0.0" {
		t.Fatalf("first = %+v", first)
	}
	if again := notices(true); len(again) != 0 {
		t.Fatalf("second call = %+v", again)
	}
	if all := notices(false); len(all) != 1 {
		t.Fatalf("without once = %+v", all)
	}
	mms, err := m.open(Options{}).Mismatches(t.Context())
	if err != nil || len(mms) != 1 || !mms[0].Since.Equal(now) {
		t.Fatalf("mismatches = %+v, %v", mms, err)
	}
	m.brewInstall("himalaya", "3.1.0")
	if next := notices(true); len(next) != 1 || next[0].ID != "himalaya 1.2.0→3.1.0" {
		t.Fatalf("after a new change = %+v", next)
	}
}

func TestNoticesFast(t *testing.T) {
	t.Parallel()
	tools := map[string]string{}
	var cfg, lock strings.Builder
	cfg.WriteString("version: 1\ntools:\n")
	lock.WriteString("version: 1\ntools:\n")
	for i := range 30 {
		n := fmt.Sprintf("tool%02d", i)
		tools[n] = "2.0.0"
		fmt.Fprintf(&cfg, "  %s:\n", n)
		fmt.Fprintf(&lock, "  %s:\n    version: 1.0.0\n    source: system\n    system: {brew: %s}\n", n, n)
	}
	m := newVersionMachine(t, tools)
	m.write(filepath.Join(m.home, "toolbed.yaml"), cfg.String())
	m.write(filepath.Join(m.home, "toolbed.lock"), lock.String())
	if ns, err := m.open(Options{}).Notices(t.Context(), NoticeOptions{}); err != nil || len(ns) != 30 {
		t.Fatalf("notices = %d, %v", len(ns), err)
	}
	m.resetCalls()
	start := time.Now()
	ns, err := m.open(Options{}).Notices(t.Context(), NoticeOptions{})
	if err != nil || len(ns) != 30 {
		t.Fatalf("notices = %d, %v", len(ns), err)
	}
	if got := m.calls(); got != "" {
		t.Fatalf("fresh stamps ran brew: %q", got)
	}
	t.Logf("30 tools with fresh stamps: %v", time.Since(start))
}

func TestListMismatch(t *testing.T) {
	t.Parallel()
	m := newVersionMachine(t, map[string]string{"himalaya": "3.0.0"})
	rows, err := m.open(Options{}).List(t.Context(), ListOptions{Tools: []string{"himalaya"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Status != StatusMismatch || rows[0].Locked != "1.2.0" || rows[0].Mismatch == nil || rows[0].Mismatch.Local != "3.0.0" {
		t.Fatalf("rows = %+v", rows)
	}
}

// brewInstall puts a formula version in the Cellar and links it, as brew
// upgrade does.
func (m *versionMachine) brewInstall(name, version string) {
	m.t.Helper()
	m.exe(filepath.Join(m.prefix, "Cellar", name, version, "bin", name))
	link := filepath.Join(m.prefix, "bin", name)
	if err := os.Remove(link); err != nil && !os.IsNotExist(err) {
		m.t.Fatal(err)
	}
	m.symlink(filepath.Join("..", "Cellar", name, version, "bin", name), link)
	m.formulae[name] = version
	m.writeBrewJSON()
}

func (m *versionMachine) writeBrewJSON() {
	m.t.Helper()
	type formula struct {
		Name      string              `json:"name"`
		Installed []map[string]string `json:"installed"`
	}
	var fs []formula
	for _, n := range slices.Sorted(maps.Keys(m.formulae)) {
		fs = append(fs, formula{Name: n, Installed: []map[string]string{{"version": m.formulae[n]}}})
	}
	data, err := json.Marshal(map[string]any{"formulae": fs})
	if err != nil {
		m.t.Fatal(err)
	}
	m.bin.File("brew.json", string(data))
}

func (m *versionMachine) calls() string { return m.out("brew.calls") }

func (m *versionMachine) resetCalls() {
	m.t.Helper()
	if err := os.Remove(filepath.Join(m.bin.Path(), ".out", "brew.calls")); err != nil && !os.IsNotExist(err) {
		m.t.Fatal(err)
	}
}

func TestNoticeSkill(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  report-style:\n    skills: own\n")
	oldHash := "sha256:" + strings.Repeat("a", 64)
	newHash := "sha256:" + strings.Repeat("b", 64)
	m.write(filepath.Join(m.home, "toolbed.lock"), "version: 1\ntools:\n  report-style:\n    version: 1.0.0\n    skills:\n      report-style: "+oldHash+"\n")
	m.write(filepath.Join(m.home, "cache", "machine.json"), `{"version": 1, "skills": {"report-style": {"tool": "report-style", "fresh": "`+newHash+`", "version": "1.0.0"}}}`)
	ns, err := m.open(Options{}).Notices(t.Context(), NoticeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := "toolbed: the skill report-style changed (same version 1.0.0). Run: toolbed diff report-style --skill, then toolbed pin report-style"
	if len(ns) != 1 || ns[0].Kind != NoticeSkill || ns[0].Tool != "report-style" || ns[0].Text != want || ns[0].ID == "" {
		t.Fatalf("notices = %+v", ns)
	}
	if again, err := m.open(Options{}).Notices(t.Context(), NoticeOptions{Once: true, Now: time.Now()}); err != nil || len(again) != 1 {
		t.Fatalf("first once = %+v, %v", again, err)
	}
	if again, err := m.open(Options{}).Notices(t.Context(), NoticeOptions{Once: true, Now: time.Now()}); err != nil || len(again) != 0 {
		t.Fatalf("second once = %+v, %v", again, err)
	}
}

func TestNoticeVersionSkillToo(t *testing.T) {
	t.Parallel()
	m := newVersionMachine(t, map[string]string{"himalaya": "3.0.0"})
	oldHash := "sha256:" + strings.Repeat("a", 64)
	newHash := "sha256:" + strings.Repeat("b", 64)
	lock := strings.Replace(himalayaLock, "    bins: [himalaya]\n", "    bins: [himalaya]\n    skills:\n      notes: "+oldHash+"\n", 1)
	m.write(filepath.Join(m.home, "toolbed.lock"), lock)
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  himalaya:\n  jq:\n")
	m.write(filepath.Join(m.home, "cache", "machine.json"), `{"version": 1, "skills": {"notes": {"tool": "himalaya", "fresh": "`+newHash+`", "version": "3.0.0"}}}`)
	ns, err := m.open(Options{}).Notices(t.Context(), NoticeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(ns) != 1 || ns[0].Kind != NoticeVersion || ns[0].Tool != "himalaya" || !strings.Contains(ns[0].Text, "(the skill changed too)") {
		t.Fatalf("notices = %+v", ns)
	}
}

func TestNoticeRepoSkills(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	root := m.repo()
	m.write(filepath.Join(root, RepoFileName), "tools:\n  notes:\n    skills: {from: \"local:./skills/notes\"}\n")
	m.write(filepath.Join(root, "skills", "notes", "SKILL.md"), "# Notes\n")
	b := m.open(Options{WorkDir: root})
	now := time.Date(2026, 12, 7, 10, 14, 0, 0, time.UTC)
	ns, err := b.Notices(t.Context(), NoticeOptions{Once: true, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	want := "toolbed: this repository asks for 1 skill(s). Run: toolbed sync"
	if len(ns) != 1 || ns[0].Kind != NoticeRepoSkills || ns[0].Text != want {
		t.Fatalf("notices = %+v", ns)
	}
	firstID := ns[0].ID
	if again, err := m.open(Options{WorkDir: root}).Notices(t.Context(), NoticeOptions{Once: true, Now: now}); err != nil || len(again) != 0 {
		t.Fatalf("second once = %+v, %v", again, err)
	}
	m.write(filepath.Join(root, RepoFileName), "tools:\n  notes:\n    skills: {from: \"local:./skills/notes\"}\n  other:\n    skills: {from: \"local:./skills/other\"}\n")
	m.write(filepath.Join(root, "skills", "other", "SKILL.md"), "# Other\n")
	ns, err = m.open(Options{WorkDir: root}).Notices(t.Context(), NoticeOptions{Once: true, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if len(ns) != 1 || ns[0].Kind != NoticeRepoSkills || ns[0].ID == firstID || !strings.Contains(ns[0].Text, "asks for 2 skill(s)") {
		t.Fatalf("after a new skill = %+v", ns)
	}
}

func TestNoticesNoCommand(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	d := fakebin.New(t)
	m.path = append(m.path, d.Path())
	d.Program("badcli", "echo \"$@\" >>\"$FAKE_DIR/.out/called\"\nexit 2\n")
	oldHash := "sha256:" + strings.Repeat("a", 64)
	newHash := "sha256:" + strings.Repeat("b", 64)
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  tool:\n    skills: {command: [badcli, skills, --setup, \"{dir}\"]}\n")
	m.write(filepath.Join(m.home, "toolbed.lock"), "version: 1\ntools:\n  tool:\n    version: 1.0.0\n    skills:\n      notes: "+oldHash+"\n")
	m.write(filepath.Join(m.home, "cache", "machine.json"), `{"version": 1, "skills": {"notes": {"tool": "tool", "fresh": "`+newHash+`", "version": "1.0.0"}}}`)
	if _, err := m.open(Options{}).Notices(t.Context(), NoticeOptions{}); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(d.Path(), ".out", "called")); err == nil && len(data) > 0 {
		t.Fatalf("Notices ran the command: %q", data)
	}
}

// newVersionMachine has the formulae of tools in Homebrew, himalaya and jq
// in the config, and himalayaLock.
func newVersionMachine(t *testing.T, tools map[string]string) *versionMachine {
	t.Helper()
	m := &versionMachine{fakeMachine: newFakeMachine(t), formulae: map[string]string{"imagemagick": "7.1.1-41", "jq": "1.7.1", "rg": "14.1.0"}}
	m.bin.Program("brew", `echo "$*" >>"$FAKE_DIR/.out/brew.calls"
case "$1" in
--prefix) echo '`+m.prefix+`';;
info) /bin/cat "$FAKE_DIR/.out/brew.json";;
*) exit 1;;
esac`)
	for _, n := range slices.Sorted(maps.Keys(tools)) {
		m.brewInstall(n, tools[n])
	}
	m.writeBrewJSON()
	m.fakeMise(himalayaMiseLock)
	m.miseBin.File("registry.himalaya", "github:pimalaya/himalaya\n")
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  himalaya:\n  jq:\n")
	m.write(filepath.Join(m.home, "toolbed.lock"), himalayaLock)
	return m
}

func misePlatform(name string) string {
	return fmt.Sprintf("\n[tools.\"github:pimalaya/himalaya\".\"platforms.%s\"]\nchecksum = \"sha256:%s\"\nurl = \"https://example.com/himalaya-3.0.0-%s.tgz\"\n", name, sum2, name)
}
