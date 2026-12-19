package toolbed

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/trebi-ai/agent-toolbed/harness"
)

func TestInstructionSpecParse(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		text string
		want InstructionSpec
		err  string
		line int
	}{
		{name: "own", text: "instructions: own\n", want: InstructionSpec{From: SkillSource(SkillOwn)}},
		{name: "local", text: "instructions: local:~/d/AGENTS.md\n", want: InstructionSpec{From: "local:~/d/AGENTS.md"}},
		{name: "github", text: "instructions: github:o/r/AGENTS.md@v1\n", want: InstructionSpec{From: "github:o/r/AGENTS.md@v1"}},
		{name: "mapping", text: "instructions:\n  from: own\n  harnesses: [claude, codex]\n",
			want: InstructionSpec{From: SkillSource(SkillOwn), Harnesses: []harness.ID{harness.Claude, harness.Codex}}},
		{name: "set", text: "instructions: set:x\n", err: `instructions: from "set:x": use own, local:<path>`, line: 2},
		{name: "command", text: "instructions:\n  command: [x]\n", err: `instructions: unknown key "command"`, line: 3},
		{name: "relative local", text: "instructions: local:rel\n", err: `instructions: from "local:rel": use own`, line: 2},
		{name: "unknown harness", text: "instructions:\n  from: own\n  harnesses: [nope]\n",
			err: `instructions: harnesses: harness: unknown harness: "nope"`, line: 3},
		{name: "unknown key", text: "instructions:\n  from: own\n  nope: 1\n", err: `instructions: unknown key "nope"`, line: 3},
		{name: "no from", text: "instructions:\n  harnesses: [claude]\n", err: "instructions: set from", line: 3},
		{name: "list", text: "instructions: [own]\n", err: "instructions: use a source or a mapping", line: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, err := LoadConfig(writeTemp(t, "toolbed.yaml", "version: 1\n"+tt.text+"tools:\n"))
			if tt.err == "" {
				if err != nil || c.Instructions == nil || !reflect.DeepEqual(*c.Instructions, tt.want) {
					t.Fatalf("Instructions = %+v, %v; want %+v", c.Instructions, err, tt.want)
				}
				return
			}
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tt.err) ||
				!strings.Contains(err.Error(), "line "+strconv.Itoa(tt.line)+":") {
				t.Fatalf("err = %v, want ErrInvalid with %q at line %d", err, tt.err, tt.line)
			}
		})
	}
}

func TestInstructionCopy(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	c := m.open(Options{}).InstructionCopy()
	if want := filepath.Join(m.home, "instructions", "AGENTS.md"); c.Path() != want {
		t.Fatalf("Path = %q, want %q", c.Path(), want)
	}
	if _, err := c.Read(); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Read of a missing copy = %v, want fs.ErrNotExist", err)
	}
	if _, err := c.Hash(); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Hash of a missing copy = %v, want fs.ErrNotExist", err)
	}
	backups := filepath.Join(m.home, "backups")
	if backup, err := c.Write([]byte("# One\n"), backups); err != nil || backup != "" {
		t.Fatalf("first Write = %q, %v; want no backup", backup, err)
	}
	if got := readFile(t, c.Path()); got != "# One\n" {
		t.Fatalf("copy = %q", got)
	}
	hash, err := c.Hash()
	if err != nil || !strings.HasPrefix(hash, "sha256:") {
		t.Fatalf("Hash = %q, %v", hash, err)
	}
	backup, err := c.Write([]byte("# Two\n"), backups)
	if err != nil || backup == "" || !strings.HasPrefix(backup, backups) {
		t.Fatalf("second Write = %q, %v; want a backup", backup, err)
	}
	if got := readFile(t, backup); got != "# One\n" {
		t.Fatalf("backup = %q", got)
	}
	if got := readFile(t, c.Path()); got != "# Two\n" {
		t.Fatalf("copy = %q", got)
	}
	if got, err := c.Hash(); err != nil || got == hash {
		t.Fatalf("Hash did not change: %q, %v", got, err)
	}

	// A local source makes the copy a link.
	src := m.write(filepath.Join(m.user, "dotfiles", "AGENTS.md"), "# Dot\n")
	backup, err = c.LinkTo(src, backups)
	if err != nil || backup == "" || !strings.HasPrefix(backup, backups) {
		t.Fatalf("LinkTo = %q, %v; want a backup", backup, err)
	}
	if got := readLink(t, c.Path()); got != src {
		t.Fatalf("the copy links to %q, want %q", got, src)
	}
	if got := readFile(t, backup); got != "# Two\n" {
		t.Fatalf("backup = %q", got)
	}
	if got, err := c.Read(); err != nil || string(got) != "# Dot\n" {
		t.Fatalf("Read through the link = %q, %v", got, err)
	}
	if backup, err = c.LinkTo(src, backups); err != nil || backup != "" {
		t.Fatalf("a second LinkTo = %q, %v; want no change", backup, err)
	}
	if backup, err = c.LinkTo(filepath.Join(m.user, "none"), backups); err == nil || backup != "" {
		t.Fatalf("LinkTo a missing file = %q, %v; want an error", backup, err)
	}
}

func TestInstructionsStatus(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	installHarnesses(t, m, harness.Claude, harness.Codex, harness.Cursor)
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n")

	// With no entry, no row is a target.
	st, err := m.open(Options{}).Instructions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.Source != "" || st.Hash != "" || !slices.Equal(st.Notes, []string{"not managed"}) {
		t.Fatalf("status = %+v", st)
	}
	want := []harness.InstructionFile{
		{Harness: harness.Claude, Path: filepath.Join(m.user, ".claude", "CLAUDE.md"), State: harness.InstructionMissing, Installed: true},
		{Harness: harness.Codex, Path: filepath.Join(m.user, ".codex", "AGENTS.md"), State: harness.InstructionMissing, Installed: true},
		{Harness: harness.Cursor, State: harness.InstructionUnsupported, Installed: true, Note: "no global instruction file"},
	}
	if !slices.Equal(st.Files, want) {
		t.Fatalf("files =\n%+v\nwant\n%+v", st.Files, want)
	}

	// With an entry, a listed harness is a target and a missing copy is a note.
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ninstructions:\n  from: own\n  harnesses: [claude, pi]\ntools:\n")
	st, err = m.open(Options{}).Instructions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.Source != SkillSource(SkillOwn) || st.Hash != "" ||
		!slices.Equal(st.Notes, []string{"no copy; run `toolbed instructions import <harness>`"}) {
		t.Fatalf("status = %+v", st)
	}
	pi := harness.InstructionFile{Harness: harness.Pi, Path: filepath.Join(m.user, ".pi", "agent", "AGENTS.md"),
		State: harness.InstructionMissing, Note: "not installed"}
	if !st.Files[0].Target || st.Files[0].State != harness.InstructionMissing || instructionRow(st.Files, harness.Pi) != pi {
		t.Fatalf("files = %+v", st.Files)
	}

	// With the copy, the hash is set and a file with other text differs.
	m.write(filepath.Join(m.home, "instructions", "AGENTS.md"), "# Rules\n")
	m.write(filepath.Join(m.user, ".codex", "AGENTS.md"), "# Codex\n")
	st, err = m.open(Options{}).Instructions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if hash, err := m.open(Options{}).InstructionCopy().Hash(); err != nil || st.Hash != hash || st.Notes != nil {
		t.Fatalf("status = %+v, %v; hash %q", st, err, hash)
	}
	codex := instructionRow(st.Files, harness.Codex)
	if codex.State != harness.InstructionDiffers || codex.Target || codex.Note != "the file has other text; it stays" {
		t.Fatalf("codex = %+v", codex)
	}
}

func TestInstructionDiff(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	installHarnesses(t, m, harness.Claude, harness.Codex)
	copyPath := m.write(filepath.Join(m.home, "instructions", "AGENTS.md"), "# Rules\n")
	m.write(filepath.Join(m.user, ".claude", "CLAUDE.md"), "# Rules\n")
	m.write(filepath.Join(m.user, ".codex", "AGENTS.md"), "# Codex\n")
	b := m.open(Options{})
	diffs, err := b.InstructionDiff(t.Context(), "")
	if err != nil || len(diffs) != 1 {
		t.Fatalf("diffs = %+v, %v", diffs, err)
	}
	want := InstructionDiff{Harness: harness.Codex, Path: filepath.Join(m.user, ".codex", "AGENTS.md"),
		State: harness.InstructionDiffers, Before: []byte("# Rules\n"), After: []byte("# Codex\n")}
	if !reflect.DeepEqual(diffs[0], want) {
		t.Fatalf("diff = %+v, want %+v", diffs[0], want)
	}
	if diffs, err := b.InstructionDiff(t.Context(), harness.Claude); err != nil || len(diffs) != 0 {
		t.Fatalf("diff of a file with the same text = %+v, %v", diffs, err)
	}
	if diffs, err := b.InstructionDiff(t.Context(), harness.Codex); err != nil || len(diffs) != 1 {
		t.Fatalf("diff of codex = %+v, %v", diffs, err)
	}
	if _, err := b.InstructionDiff(t.Context(), "nope"); !errors.Is(err, harness.ErrUnknownHarness) {
		t.Fatalf("err = %v, want ErrUnknownHarness", err)
	}

	// A link gives no diff, and a missing copy is not found.
	if err := os.Remove(want.Path); err != nil {
		t.Fatal(err)
	}
	m.symlink(copyPath, want.Path)
	if diffs, err := b.InstructionDiff(t.Context(), harness.Codex); err != nil || len(diffs) != 0 {
		t.Fatalf("diff of a link = %+v, %v", diffs, err)
	}
	if err := os.Remove(copyPath); err != nil {
		t.Fatal(err)
	}
	if _, err := b.InstructionDiff(t.Context(), ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func instructionRow(files []harness.InstructionFile, id harness.ID) harness.InstructionFile {
	for _, f := range files {
		if f.Harness == id {
			return f
		}
	}
	return harness.InstructionFile{}
}
