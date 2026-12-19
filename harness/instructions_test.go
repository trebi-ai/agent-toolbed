package harness

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

// instructionMachine is a user home with the folder of each harness that has
// a global instruction file, and the one copy.
type instructionMachine struct {
	home    string
	copy    string
	backups string
	facts   Facts
	placed  *Placed
}

func (m *instructionMachine) file(t *testing.T, id ID) string {
	t.Helper()
	path, ok := m.facts.InstructionPath(id)
	if !ok {
		t.Fatalf("no instruction file for %s", id)
	}
	return path
}

func (m *instructionMachine) placer(dry bool) *InstructionPlacer {
	return NewInstructionPlacer(InstructionPlacerOptions{Facts: m.facts, Placed: m.placed, Copy: m.copy,
		Backups: m.backups, UserHome: m.home, DryRun: dry, Now: fixedNow})
}

func TestInstructionPlacerStatus(t *testing.T) {
	t.Parallel()
	m := newInstructionMachine(t)
	claude, codex, grok := m.file(t, Claude), m.file(t, Codex), m.file(t, Grok)
	omp, openCode, pi := m.file(t, OMP), m.file(t, OpenCode), m.file(t, Pi)
	mcpWrite(t, claude, "# Rules\n")
	instructionLink(t, m.copy, codex)
	mcpWrite(t, grok, "# Mine\n")
	other := filepath.Join(m.home, "dotfiles", "AGENTS.md")
	mcpWrite(t, other, "# Rules\n")
	instructionLink(t, other, pi)
	// A copy with the recorded hash is linked, as a Windows copy is.
	mcpWrite(t, openCode, "# Rules\n")
	m.placed.SetInstruction(PlacedInstruction{Harness: OpenCode, Link: openCode, Target: m.copy, Copy: true, SHA256: bytesHash([]byte("# Rules\n"))})
	ids := []ID{Cursor, Pi, OMP, Grok, OpenCode, Codex, Claude}
	files, err := m.placer(false).Status(ids, []ID{Claude, Codex, Pi})
	if err != nil {
		t.Fatal(err)
	}
	want := []InstructionFile{
		{Harness: Claude, Path: claude, State: InstructionSame, Installed: true, Target: true},
		{Harness: Codex, Path: codex, State: InstructionLinked, Installed: true, Target: true},
		{Harness: OpenCode, Path: openCode, State: InstructionLinked, Installed: true, Copy: true},
		{Harness: OMP, Path: omp, State: InstructionMissing, Installed: true},
		{Harness: Grok, Path: grok, State: InstructionDiffers, Installed: true, Note: "the file has other text; it stays"},
		{Harness: Pi, Path: pi, State: InstructionSame, Installed: true, Target: true},
		{Harness: Cursor, State: InstructionUnsupported, Installed: true, Note: "no global instruction file"},
	}
	if !slices.Equal(files, want) {
		t.Fatalf("Status =\n%+v\nwant\n%+v", files, want)
	}

	// With no copy, a file with text differs. With an empty copy, an empty
	// file is the same, and a link to the copy stays linked.
	if err := os.Remove(m.copy); err != nil {
		t.Fatal(err)
	}
	if files, err := m.placer(false).Status([]ID{Claude}, nil); err != nil || files[0].State != InstructionDiffers {
		t.Fatalf("Status with no copy = %+v, %v", files, err)
	}
	mcpWrite(t, m.copy, "")
	mcpWrite(t, omp, "")
	files, err = m.placer(false).Status([]ID{Claude, OMP, Codex, ClaudeDesktop}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want = []InstructionFile{
		{Harness: Claude, Path: claude, State: InstructionDiffers, Installed: true, Note: "the file has other text; it stays"},
		{Harness: ClaudeDesktop, State: InstructionUnsupported, Note: "no global instruction file"},
		{Harness: Codex, Path: codex, State: InstructionLinked, Installed: true},
		{Harness: OMP, Path: omp, State: InstructionSame, Installed: true},
	}
	if !slices.Equal(files, want) {
		t.Fatalf("Status with an empty copy =\n%+v\nwant\n%+v", files, want)
	}
}

func TestInstructionPlacerApply(t *testing.T) {
	t.Parallel()
	m := newInstructionMachine(t)
	claude, codex, grok, omp := m.file(t, Claude), m.file(t, Codex), m.file(t, Grok), m.file(t, OMP)
	mcpWrite(t, claude, "# Rules\n")
	mcpWrite(t, grok, "# Mine\n")
	p := m.placer(false)
	files, err := p.Status([]ID{Claude, Codex, Grok, OMP}, []ID{Claude, Codex, Grok})
	if err != nil {
		t.Fatal(err)
	}
	changes, err := p.Apply(t.Context(), files)
	if err != nil {
		t.Fatal(err)
	}
	want := []InstructionChange{
		{Harness: Claude, Path: claude, From: InstructionSame, Action: InstructionReplace,
			Backup: filepath.Join(m.backups, "2026-12-07T10-00-00", ".claude", "CLAUDE.md")},
		{Harness: Codex, Path: codex, From: InstructionMissing, Action: InstructionLink},
		{Harness: Grok, Path: grok, From: InstructionDiffers, Action: InstructionLeave},
	}
	if !slices.Equal(changes, want) {
		t.Fatalf("Apply =\n%+v\nwant\n%+v", changes, want)
	}
	if got := readTestFile(t, want[0].Backup); got != "# Rules\n" {
		t.Fatalf("backup = %q", got)
	}
	for _, link := range []string{claude, codex} {
		if rec, ok := m.placed.Instruction(link); !ok || rec.Target != m.copy || rec.Copy {
			t.Fatalf("record of %s = %+v, %v", link, rec, ok)
		}
		if got := readTestFile(t, link); got != "# Rules\n" {
			t.Fatalf("%s = %q", link, got)
		}
	}
	if _, ok := m.placed.Instruction(grok); ok {
		t.Fatal("a file with other text has a record")
	}
	if got := readTestFile(t, grok); got != "# Mine\n" {
		t.Fatalf("the file with other text changed: %q", got)
	}
	if _, err := os.Lstat(omp); !os.IsNotExist(err) {
		t.Fatalf("a row that is not a target got a file: %v", err)
	}
	files, err = p.Status([]ID{Claude, Codex, Grok, OMP}, []ID{Claude, Codex, Grok})
	if err != nil {
		t.Fatal(err)
	}
	if want := []InstructionState{InstructionLinked, InstructionLinked, InstructionMissing, InstructionDiffers}; !slices.Equal(states(files), want) {
		t.Fatalf("states after Apply = %v, want %v", states(files), want)
	}
	if changes, err := p.Apply(t.Context(), files); err != nil || len(changes) != 3 ||
		changes[0].Action != InstructionKeep || changes[1].Action != InstructionKeep || changes[2].Action != InstructionLeave {
		t.Fatalf("a second Apply = %+v, %v", changes, err)
	}

	t.Run("one failed link stops nothing", func(t *testing.T) {
		t.Parallel()
		m := newInstructionMachine(t)
		codex := m.file(t, Codex)
		// The folder of pi is a file, so its path cannot be made.
		if err := os.RemoveAll(filepath.Join(m.home, ".pi")); err != nil {
			t.Fatal(err)
		}
		mcpWrite(t, filepath.Join(m.home, ".pi"), "not a folder")
		pi := m.file(t, Pi)
		rows := []InstructionFile{
			{Harness: Pi, Path: pi, State: InstructionMissing, Installed: true, Target: true},
			{Harness: Codex, Path: codex, State: InstructionMissing, Installed: true, Target: true},
		}
		p := m.placer(false)
		changes, err := p.Apply(t.Context(), rows)
		if err == nil || changes[0].Err == nil || changes[0].Action != "" {
			t.Fatalf("Apply = %+v, %v; want an error for pi", changes, err)
		}
		if changes[1].Action != InstructionLink || changes[1].Err != nil {
			t.Fatalf("codex change = %+v", changes[1])
		}
		if got := readTestFile(t, codex); got != "# Rules\n" {
			t.Fatalf("codex = %q", got)
		}
		if _, ok := m.placed.Instruction(codex); !ok {
			t.Fatal("the record misses the link that was made")
		}
	})

	t.Run("a dry run writes nothing", func(t *testing.T) {
		t.Parallel()
		m := newInstructionMachine(t)
		claude, codex := m.file(t, Claude), m.file(t, Codex)
		mcpWrite(t, claude, "# Rules\n")
		p := m.placer(true)
		files, err := p.Status([]ID{Claude, Codex}, []ID{Claude, Codex})
		if err != nil {
			t.Fatal(err)
		}
		changes, err := p.Apply(t.Context(), files)
		if err != nil || len(changes) != 2 || changes[0].Action != InstructionReplace || changes[1].Action != InstructionLink {
			t.Fatalf("Apply = %+v, %v", changes, err)
		}
		if _, err := os.Lstat(codex); !os.IsNotExist(err) {
			t.Fatalf("a dry run made a link: %v", err)
		}
		if len(m.placed.Instructions) != 0 {
			t.Fatalf("a dry run changed the record: %+v", m.placed.Instructions)
		}
	})
}

func TestInstructionPlacerRelease(t *testing.T) {
	t.Parallel()
	m := newInstructionMachine(t)
	claude, codex, omp := m.file(t, Claude), m.file(t, Codex), m.file(t, OMP)
	instructionLink(t, m.copy, claude)
	mcpWrite(t, codex, "# Mine\n")
	m.placed.SetInstruction(PlacedInstruction{Harness: Claude, Link: claude, Target: m.copy})
	m.placed.SetInstruction(PlacedInstruction{Harness: Codex, Link: codex, Target: m.copy})
	m.placed.SetInstruction(PlacedInstruction{Harness: OMP, Link: omp, Target: m.copy,
		Copy: true, SHA256: bytesHash([]byte("# Rules\n"))})
	p := m.placer(false)
	changes, err := p.Release(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []InstructionChange{
		{Harness: Claude, Path: claude, From: InstructionLinked, Action: InstructionRelease,
			Backup: filepath.Join(m.backups, "2026-12-07T10-00-00", ".claude", "CLAUDE.md")},
		{Harness: Codex, Path: codex, From: InstructionDiffers, Action: InstructionLeave},
	}
	if !slices.Equal(changes, want) {
		t.Fatalf("Release =\n%+v\nwant\n%+v", changes, want)
	}
	if st, err := os.Lstat(claude); err != nil || st.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("the link is still a link: %v, %v", st, err)
	}
	if got := readTestFile(t, claude); got != "# Rules\n" {
		t.Fatalf("the plain file = %q", got)
	}
	if got := readTestFile(t, codex); got != "# Mine\n" {
		t.Fatalf("a file with other text changed: %q", got)
	}
	if len(m.placed.Instructions) != 0 {
		t.Fatalf("the records stay: %+v", m.placed.Instructions)
	}

	// A harness in keep keeps its link and its record.
	m.placed.SetInstruction(PlacedInstruction{Harness: Claude, Link: claude, Target: m.copy})
	if changes, err := p.Release(t.Context(), []ID{Claude}); err != nil || len(changes) != 0 {
		t.Fatalf("Release with keep = %+v, %v", changes, err)
	}
	if _, ok := m.placed.Instruction(claude); !ok {
		t.Fatal("Release dropped the record of a harness in keep")
	}

	// A missing file gives no change, and a missing copy removes the link.
	if err := os.Remove(claude); err != nil {
		t.Fatal(err)
	}
	if changes, err := p.Release(t.Context(), nil); err != nil || len(changes) != 0 {
		t.Fatalf("Release of a missing file = %+v, %v", changes, err)
	}
	m.placed.SetInstruction(PlacedInstruction{Harness: Claude, Link: claude, Target: m.copy})
	if err := os.Remove(m.copy); err != nil {
		t.Fatal(err)
	}
	// A link to a copy that is gone is removed.
	instructionLink(t, m.copy, claude)
	if changes, err := p.Release(t.Context(), nil); err != nil || len(changes) != 1 || changes[0].Action != InstructionRelease {
		t.Fatalf("Release with no copy = %+v, %v", changes, err)
	}
	if _, err := os.Lstat(claude); !os.IsNotExist(err) {
		t.Fatalf("the link to the copy that is gone stays: %v", err)
	}
}

func states(files []InstructionFile) []InstructionState {
	out := make([]InstructionState, len(files))
	for i, f := range files {
		out[i] = f.State
	}
	return out
}

func newInstructionMachine(t *testing.T) *instructionMachine {
	t.Helper()
	base := t.TempDir()
	m := &instructionMachine{home: filepath.Join(base, "user"), copy: filepath.Join(base, "store", "AGENTS.md"),
		backups: filepath.Join(base, "backups")}
	mcpWrite(t, m.copy, "# Rules\n")
	for _, dir := range []string{".claude", ".codex", ".grok", ".omp/agent", ".config/opencode", ".pi/agent", ".cursor"} {
		if err := os.MkdirAll(filepath.Join(m.home, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	m.facts = NewFacts(m.home, "darwin", nil)
	m.placed, _ = LoadPlaced(filepath.Join(base, "cache", "placed.json"))
	return m
}

// instructionLink makes a link, or skips the test when the system refuses one.
func instructionLink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink: %v", err)
		}
		t.Fatal(err)
	}
}
