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
func newDoctorMachine(t *testing.T) *versionMachine {
	t.Helper()
	m := newVersionMachine(t, map[string]string{"himalaya": "3.0.0"})
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  himalaya:\n  jq:\n  sling:\n")
	m.write(filepath.Join(m.home, "toolbed.lock"), himalayaLock+slingLock)
	m.symlink(filepath.Join(m.prefix, "bin", "gone"), filepath.Join(m.home, "bin", "jq"))
	return m
}

// problems gives "<area> <subject>" of each problem.
func problems(r Report) []string {
	var out []string
	for _, f := range r.Findings {
		if f.Level == LevelProblem {
			out = append(out, strings.TrimSpace(f.Area+" "+f.Subject))
		}
	}
	return out
}
