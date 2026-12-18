package toolbed

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trebi-ai/agent-toolbed/harness"
	"github.com/trebi-ai/agent-toolbed/internal/fakebin"
)

func TestPinFollow(t *testing.T) {
	t.Parallel()
	m := newVersionMachine(t, map[string]string{"himalaya": "3.0.0"})
	m.write(filepath.Join(m.home, "cache", "machine.json"), `{"version": 1, "kept": {"himalaya": "1.2.0"}}`)
	res, err := m.open(Options{}).Pin(t.Context(), "himalaya", PinOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.From != "1.2.0" || res.To != "3.0.0" || res.Platforms != 4 || res.Source != "github:pimalaya/himalaya" || len(res.Warnings) != 0 {
		t.Fatalf("result = %+v", res)
	}
	lock, err := LoadLock(filepath.Join(m.home, "toolbed.lock"))
	if err != nil {
		t.Fatal(err)
	}
	e, _ := lock.Entry("himalaya")
	if e.Version != "3.0.0" || len(e.Assets) != 4 || !strings.Contains(e.Assets[DarwinARM64].URL, "3.0.0") {
		t.Fatalf("lock entry = %+v", e)
	}
	if !strings.Contains(m.out("mise.argv"), "lock --platform") || m.out("installs") != "" {
		t.Fatalf("mise calls = %q, installs %q", m.out("mise.argv"), m.out("installs"))
	}
	st, err := loadMachine(filepath.Join(m.home, "cache", "machine.json"))
	if err != nil || len(st.Kept) != 0 {
		t.Fatalf("kept = %+v, %v", st.Kept, err)
	}
	if target, _ := os.Readlink(filepath.Join(m.home, "bin", "himalaya")); target != filepath.Join(m.prefix, "bin", "himalaya") {
		t.Fatalf("link = %q", target)
	}
}

func TestPinKeep(t *testing.T) {
	t.Parallel()
	m := newVersionMachine(t, map[string]string{"himalaya": "3.0.0"})
	res, err := m.open(Options{}).Pin(t.Context(), "himalaya", PinOptions{Keep: true})
	if err != nil {
		t.Fatal(err)
	}
	lock := readFile(t, filepath.Join(m.home, "toolbed.lock"))
	if lock != himalayaLock {
		t.Fatalf("the lock changed:\n%s", lock)
	}
	if got := m.out("installs"); got != "github:pimalaya/himalaya@1.2.0\n" {
		t.Fatalf("installs = %q", got)
	}
	link := filepath.Join(m.home, "bin", "himalaya")
	target, _ := os.Readlink(link)
	if !strings.HasSuffix(target, filepath.Join("github-pimalaya-himalaya", "1.2.0", "bin", "himalaya")) || res.SecondCopy != target {
		t.Fatalf("link = %q, result %+v", target, res)
	}
	rows, err := m.open(Options{}).List(t.Context(), ListOptions{Tools: []string{"himalaya"}})
	if err != nil || len(rows) != 1 || rows[0].Status != StatusTwoCopies || rows[0].Version != "3.0.0" {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
	if ns, err := m.open(Options{}).Notices(t.Context(), NoticeOptions{}); err != nil || len(ns) != 0 {
		t.Fatalf("a kept tool gives notices %+v, %v", ns, err)
	}
	if _, err := m.open(Options{}).Pin(t.Context(), "himalaya", PinOptions{}); err != nil {
		t.Fatal(err)
	}
	if target, _ := os.Readlink(link); target != filepath.Join(m.prefix, "bin", "himalaya") {
		t.Fatalf("link after pin = %q", target)
	}
	rows, err = m.open(Options{}).List(t.Context(), ListOptions{Tools: []string{"himalaya"}})
	if err != nil || rows[0].Status != StatusPresent {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
}

func TestPinKeepSystem(t *testing.T) {
	t.Parallel()
	m := newVersionMachine(t, nil)
	m.write(filepath.Join(m.home, "toolbed.lock"), strings.Replace(himalayaLock, "version: 1.7.1", "version: 1.6.0", 1))
	_, err := m.open(Options{}).Pin(t.Context(), "jq", PinOptions{Keep: true})
	if !errors.Is(err, ErrSystemOnly) {
		t.Fatalf("err = %v, want ErrSystemOnly", err)
	}
	if m.out("installs") != "" {
		t.Fatal("pin --keep installed a tool")
	}
}

func TestPinNoMismatch(t *testing.T) {
	t.Parallel()
	m := newVersionMachine(t, map[string]string{"himalaya": "1.2.5"})
	for _, tool := range []string{"jq", "himalaya"} {
		if _, err := m.open(Options{}).Pin(t.Context(), tool, PinOptions{}); !errors.Is(err, ErrNoMismatch) {
			t.Fatalf("%s: err = %v, want ErrNoMismatch", tool, err)
		}
	}
	if _, err := m.open(Options{}).Pin(t.Context(), "rg", PinOptions{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rg: err = %v, want ErrNotFound", err)
	}
}

func TestPinDryRun(t *testing.T) {
	t.Parallel()
	m := newVersionMachine(t, map[string]string{"himalaya": "3.0.0"})
	res, err := m.open(Options{}).Pin(t.Context(), "himalaya", PinOptions{DryRun: true})
	if err != nil || res.To != "3.0.0" {
		t.Fatalf("result = %+v, %v", res, err)
	}
	if readFile(t, filepath.Join(m.home, "toolbed.lock")) != himalayaLock {
		t.Fatal("a dry run changed the lock")
	}
}

func TestPinSkillOnly(t *testing.T) {
	t.Parallel()
	m, d := pinSkillMachine(t, "1.2.0", "# Notes v1\n")
	installHarnesses(t, m.fakeMachine, harness.Claude)
	if _, err := m.open(Options{}).Sync(t.Context(), SyncOptions{Parts: []Part{PartSkills}}); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(m.user, ".claude", "skills", "notes")
	oldTarget := readLink(t, link)
	lockBefore, err := LoadLock(filepath.Join(m.home, "toolbed.lock"))
	if err != nil {
		t.Fatal(err)
	}
	e0, _ := lockBefore.Entry("himalaya")
	oldHash := e0.Skills["notes"].SHA256
	d.SkillCLI("mycli", map[string]string{"notes": "# Notes v2\n"})
	res, err := m.open(Options{}).Pin(t.Context(), "himalaya", PinOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.To != "1.2.0" || len(res.Skills) != 1 || res.Skills[0].Skill != "notes" ||
		res.Skills[0].From != oldHash || res.Skills[0].To == oldHash || res.Skills[0].To == "" {
		t.Fatalf("result = %+v", res)
	}
	if got := readFile(t, filepath.Join(m.home, "skills", "notes", "SKILL.md")); got != "# Notes v2\n" {
		t.Fatalf("store copy = %q", got)
	}
	lock, err := LoadLock(filepath.Join(m.home, "toolbed.lock"))
	if err != nil {
		t.Fatal(err)
	}
	e, _ := lock.Entry("himalaya")
	if e.Skills["notes"].SHA256 != res.Skills[0].To {
		t.Fatalf("lock skills = %+v, want %s", e.Skills, res.Skills[0].To)
	}
	if got := readLink(t, link); got != oldTarget {
		t.Fatalf("link = %q, want %q", got, oldTarget)
	}
}

func TestPinVersionAndSkill(t *testing.T) {
	t.Parallel()
	m, d := pinSkillMachine(t, "3.0.0", "# Notes v1\n")
	installHarnesses(t, m.fakeMachine, harness.Claude)
	if _, err := m.open(Options{}).Sync(t.Context(), SyncOptions{Parts: []Part{PartSkills}}); err != nil {
		t.Fatal(err)
	}
	lockBefore, err := LoadLock(filepath.Join(m.home, "toolbed.lock"))
	if err != nil {
		t.Fatal(err)
	}
	e0, _ := lockBefore.Entry("himalaya")
	oldHash := e0.Skills["notes"].SHA256
	d.SkillCLI("mycli", map[string]string{"notes": "# Notes v2\n"})
	res, err := m.open(Options{}).Pin(t.Context(), "himalaya", PinOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.From != "1.2.0" || res.To != "3.0.0" || len(res.Skills) != 1 || res.Skills[0].From != oldHash || res.Skills[0].To == oldHash {
		t.Fatalf("result = %+v", res)
	}
	lock, err := LoadLock(filepath.Join(m.home, "toolbed.lock"))
	if err != nil {
		t.Fatal(err)
	}
	e, _ := lock.Entry("himalaya")
	if e.Version != "3.0.0" || e.Skills["notes"].SHA256 != res.Skills[0].To {
		t.Fatalf("lock entry = %+v", e)
	}
	if got := readFile(t, filepath.Join(m.home, "skills", "notes", "SKILL.md")); got != "# Notes v2\n" {
		t.Fatalf("store copy = %q", got)
	}
}

func TestPinKeepSkill(t *testing.T) {
	t.Parallel()
	m, d := pinSkillMachine(t, "3.0.0", "# Notes v1\n")
	installHarnesses(t, m.fakeMachine, harness.Claude)
	if _, err := m.open(Options{}).Sync(t.Context(), SyncOptions{Parts: []Part{PartSkills}}); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(m.home, "toolbed.lock")
	lockBefore := readFile(t, lockPath)
	d.SkillCLI("mycli", map[string]string{"notes": "# Notes v2\n"})
	res, err := m.open(Options{}).Pin(t.Context(), "himalaya", PinOptions{Keep: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Skills) != 0 || res.To != res.From {
		t.Fatalf("result = %+v", res)
	}
	if got := readLockSkills(t, lockPath); !maps.Equal(got, readLockSkillsFrom(t, lockBefore)) {
		t.Fatalf("lock changed:\n%s", readFile(t, lockPath))
	}
	if got := readFile(t, filepath.Join(m.home, "skills", "notes", "SKILL.md")); got != "# Notes v1\n" {
		t.Fatalf("store copy = %q, want the locked copy", got)
	}
}

func TestPinNothing(t *testing.T) {
	t.Parallel()
	m, _ := pinSkillMachine(t, "1.2.0", "# Notes v1\n")
	if _, err := m.open(Options{}).Sync(t.Context(), SyncOptions{Parts: []Part{PartSkills}}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.open(Options{}).Pin(t.Context(), "himalaya", PinOptions{}); !errors.Is(err, ErrNoMismatch) {
		t.Fatalf("err = %v, want ErrNoMismatch", err)
	}
}

func readLockSkills(t *testing.T, path string) map[string]LockSkill {
	t.Helper()
	l, err := LoadLock(path)
	if err != nil {
		t.Fatal(err)
	}
	e, _ := l.Entry("himalaya")
	return e.Skills
}

func readLockSkillsFrom(t *testing.T, text string) map[string]LockSkill {
	t.Helper()
	path := filepath.Join(t.TempDir(), "toolbed.lock")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return readLockSkills(t, path)
}

func pinSkillMachine(t *testing.T, version, text string) (*versionMachine, *fakebin.Dir) {
	t.Helper()
	m := newVersionMachine(t, map[string]string{"himalaya": version})
	d := fakebin.New(t)
	m.path = append(m.path, d.Path())
	d.SkillCLI("mycli", map[string]string{"notes": text})
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  himalaya:\n    skills: {command: [mycli, skills, --setup, \"{dir}\"]}\n  jq:\n")
	return m, d
}
