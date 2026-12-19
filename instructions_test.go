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
	"time"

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

func TestImportInstructions(t *testing.T) {
	t.Parallel()
	// newImportMachine has only the Claude file. It gives the machine, the
	// path of the Claude file, and the path of the Codex file.
	newImportMachine := func(t *testing.T, config string) (*fakeMachine, string, string) {
		t.Helper()
		m := newFakeMachine(t)
		installHarnesses(t, m, harness.Claude, harness.Codex)
		claude := m.write(filepath.Join(m.user, ".claude", "CLAUDE.md"), "# Claude\n")
		m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\n"+config+"tools:\n")
		return m, claude, filepath.Join(m.user, ".codex", "AGENTS.md")
	}
	copyPath := func(m *fakeMachine) string { return filepath.Join(m.home, "instructions", "AGENTS.md") }
	configText := func(m *fakeMachine) string { return readFile(t, filepath.Join(m.home, "toolbed.yaml")) }
	fixed := time.Date(2026, 12, 19, 10, 15, 0, 0, time.UTC)
	yes := func(m *fakeMachine, o Options, id harness.ID, opt ImportInstructionsOptions) (InstructionImportReport, error) {
		return m.open(o).ImportInstructions(t.Context(), id, opt)
	}

	t.Run("an answer adopts the file", func(t *testing.T) {
		t.Parallel()
		m, claude, codex := newImportMachine(t, "")
		ask := &pickAsker{}
		var events []Event
		rep, err := yes(m, Options{Asker: ask, Events: func(e Event) { events = append(events, e) }}, harness.Claude,
			ImportInstructionsOptions{Now: fixed})
		if err != nil {
			t.Fatal(err)
		}
		if ask.q.Kind != AskApplyPlan || ask.q.Subject != "instructions" || ask.q.Default {
			t.Fatalf("question = %+v", ask.q)
		}
		if rep.Harness != harness.Claude || rep.From != claude || rep.Copy != copyPath(m) ||
			rep.Backup != filepath.Join(m.home, "backups", "20261219-101500", "instructions") {
			t.Fatalf("report = %+v", rep)
		}
		if got := readFile(t, copyPath(m)); got != "# Claude\n" {
			t.Fatalf("the one copy = %q", got)
		}
		if text := configText(m); text != "version: 1\ninstructions: own\ntools:\n" {
			t.Fatalf("config =\n%s", text)
		}
		if rep.Config == nil || !rep.Config.Changed || string(rep.Config.Before) != "version: 1\ntools:\n" ||
			string(rep.Config.After) != "version: 1\ninstructions: own\ntools:\n" {
			t.Fatalf("config change = %+v", rep.Config)
		}
		// The backup holds the config as it was.
		if got := readFile(t, filepath.Join(rep.Backup, "toolbed.yaml")); got != "version: 1\ntools:\n" {
			t.Fatalf("the config backup = %q", got)
		}
		if _, err := os.Lstat(filepath.Join(rep.Backup, "AGENTS.md")); !os.IsNotExist(err) {
			t.Fatalf("a backup of a copy that was not there: %v", err)
		}
		actions := map[harness.ID]harness.InstructionAction{
			harness.Claude: harness.InstructionReplace, harness.Codex: harness.InstructionLink}
		checkImportChanges(t, rep.Sync, actions)
		for _, p := range []string{claude, codex} {
			if got := readLink(t, p); got != copyPath(m) {
				t.Fatalf("%s links to %q", p, got)
			}
		}
		if n := len(m.placedInstructions(t).Instructions); n != 2 {
			t.Fatalf("%d instruction records", n)
		}
		n := 0
		for _, e := range events {
			if e.Kind == EventInstructionPlaced {
				n++
			}
		}
		if n != 2 {
			t.Fatalf("%d placement events, want 2", n)
		}
		// A second import finds the entry and keeps the links.
		rep, err = yes(m, Options{Asker: yesAsker{}}, harness.Claude, ImportInstructionsOptions{})
		if err != nil || rep.Config != nil || rep.Backup == filepath.Join(m.home, "backups", "20261219-101500", "instructions") {
			t.Fatalf("second import = %+v, %v", rep, err)
		}
		checkImportChanges(t, rep.Sync, map[harness.ID]harness.InstructionAction{
			harness.Claude: harness.InstructionKeep, harness.Codex: harness.InstructionKeep})
	})

	t.Run("a dry run writes nothing", func(t *testing.T) {
		t.Parallel()
		for name, o := range map[string]Options{"option": {}, "bed": {DryRun: true}} {
			m, claude, codex := newImportMachine(t, "")
			before := snapshotDir(t, m.home)
			rep, err := yes(m, o, harness.Claude, ImportInstructionsOptions{DryRun: name == "option"})
			if err != nil {
				t.Fatal(err)
			}
			checkImportChanges(t, rep.Sync, map[harness.ID]harness.InstructionAction{
				harness.Claude: harness.InstructionReplace, harness.Codex: harness.InstructionLink})
			if rep.Config == nil || !rep.Config.Changed {
				t.Fatalf("config change = %+v", rep.Config)
			}
			if after := snapshotDir(t, m.home); !equalMap(before, after) {
				t.Fatalf("a dry run changed the home:\n%v\nvs\n%v", before, after)
			}
			if _, err := os.Lstat(codex); !os.IsNotExist(err) {
				t.Fatalf("codex got a file: %v", err)
			}
			if st, err := os.Lstat(claude); err != nil || st.Mode()&os.ModeSymlink != 0 || readFile(t, claude) != "# Claude\n" {
				t.Fatalf("claude changed: %v, %v", st, err)
			}
		}
	})

	t.Run("a local source is invalid", func(t *testing.T) {
		t.Parallel()
		m, claude, codex := newImportMachine(t, "instructions: local:~/dotfiles/AGENTS.md\n")
		_, err := yes(m, Options{Asker: yesAsker{}}, harness.Claude, ImportInstructionsOptions{})
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "local:~/dotfiles/AGENTS.md") {
			t.Fatalf("err = %v, want ErrInvalid that names the source", err)
		}
		if _, err := os.Lstat(codex); !os.IsNotExist(err) || readFile(t, claude) != "# Claude\n" {
			t.Fatalf("a refused import changed a file: %v", err)
		}
	})

	t.Run("a missing file is not found", func(t *testing.T) {
		t.Parallel()
		m, _, _ := newImportMachine(t, "")
		if _, err := yes(m, Options{Asker: yesAsker{}}, harness.Codex, ImportInstructionsOptions{}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
	})

	t.Run("a harness with no file is invalid", func(t *testing.T) {
		t.Parallel()
		m, _, _ := newImportMachine(t, "")
		if _, err := yes(m, Options{Asker: yesAsker{}}, harness.Cursor, ImportInstructionsOptions{}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("err = %v, want ErrInvalid", err)
		}
	})

	t.Run("no terminal gives ErrNeedsAnswer", func(t *testing.T) {
		t.Parallel()
		m, _, codex := newImportMachine(t, "")
		if _, err := yes(m, Options{}, harness.Claude, ImportInstructionsOptions{}); !errors.Is(err, ErrNeedsAnswer) {
			t.Fatalf("err = %v, want ErrNeedsAnswer", err)
		}
		if _, err := os.Lstat(copyPath(m)); !os.IsNotExist(err) {
			t.Fatalf("a refused import wrote the copy: %v", err)
		}
		if _, err := os.Lstat(codex); !os.IsNotExist(err) {
			t.Fatalf("a refused import made a link: %v", err)
		}
	})

	t.Run("no answer gives ErrCanceled", func(t *testing.T) {
		t.Parallel()
		m, _, _ := newImportMachine(t, "")
		if _, err := yes(m, Options{Asker: &noAsker{}}, harness.Claude, ImportInstructionsOptions{}); !errors.Is(err, ErrCanceled) {
			t.Fatalf("err = %v, want ErrCanceled", err)
		}
		if _, err := os.Lstat(copyPath(m)); !os.IsNotExist(err) {
			t.Fatalf("a refused import wrote the copy: %v", err)
		}
	})

	t.Run("read-only gives ErrReadOnly", func(t *testing.T) {
		t.Parallel()
		m, _, _ := newImportMachine(t, "")
		if _, err := yes(m, Options{ReadOnly: true, Asker: yesAsker{}}, harness.Claude, ImportInstructionsOptions{}); !errors.Is(err, ErrReadOnly) {
			t.Fatalf("err = %v, want ErrReadOnly", err)
		}
		if _, err := os.Lstat(copyPath(m)); !os.IsNotExist(err) {
			t.Fatalf("a refused import wrote the copy: %v", err)
		}
	})
}

func TestSetInstructions(t *testing.T) {
	t.Parallel()
	// newSetMachine has the one copy and no entry.
	newSetMachine := func(t *testing.T) *fakeMachine {
		t.Helper()
		m := newFakeMachine(t)
		installHarnesses(t, m, harness.Claude, harness.Codex)
		m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n")
		m.write(filepath.Join(m.home, "instructions", "AGENTS.md"), "# Rules\n")
		return m
	}
	links := func(t *testing.T, m *fakeMachine) (string, string) {
		t.Helper()
		copyPath := filepath.Join(m.home, "instructions", "AGENTS.md")
		claude, codex := filepath.Join(m.user, ".claude", "CLAUDE.md"), filepath.Join(m.user, ".codex", "AGENTS.md")
		for _, p := range []string{claude, codex} {
			if got := readLink(t, p); got != copyPath {
				t.Fatalf("%s links to %q, want %q", p, got, copyPath)
			}
		}
		return claude, codex
	}
	t.Run("own with two harnesses", func(t *testing.T) {
		t.Parallel()
		m := newSetMachine(t)
		spec := InstructionSpec{From: SkillSource(SkillOwn), Harnesses: []harness.ID{harness.Claude, harness.Codex}}
		rep, err := m.open(Options{}).SetInstructions(t.Context(), spec, SetInstructionsOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if text := readFile(t, filepath.Join(m.home, "toolbed.yaml")); text != "version: 1\ninstructions: {from: own, harnesses: [claude, codex]}\ntools:\n" {
			t.Fatalf("config =\n%s", text)
		}
		if rep.Config == nil || !rep.Config.Changed || rep.Harness != "" || rep.From != "" {
			t.Fatalf("report = %+v", rep)
		}
		checkImportChanges(t, rep.Sync, map[harness.ID]harness.InstructionAction{
			harness.Claude: harness.InstructionLink, harness.Codex: harness.InstructionLink})
		links(t, m)

		// Off removes the entry and turns the links into plain files.
		claude, codex := links(t, m)
		rep, err = m.open(Options{}).SetInstructions(t.Context(), InstructionSpec{}, SetInstructionsOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if text := readFile(t, filepath.Join(m.home, "toolbed.yaml")); text != "version: 1\ntools:\n" {
			t.Fatalf("config =\n%s", text)
		}
		checkImportChanges(t, rep.Sync, map[harness.ID]harness.InstructionAction{
			harness.Claude: harness.InstructionRelease, harness.Codex: harness.InstructionRelease})
		for _, p := range []string{claude, codex} {
			if st, err := os.Lstat(p); err != nil || st.Mode()&os.ModeSymlink != 0 || readFile(t, p) != "# Rules\n" {
				t.Fatalf("%s after off: %v, %v", p, st, err)
			}
		}
		if n := len(m.placedInstructions(t).Instructions); n != 0 {
			t.Fatalf("%d instruction records stay", n)
		}
		// The config backup holds the entry as it was.
		if got := readFile(t, filepath.Join(rep.Backup, "toolbed.yaml")); got != "version: 1\ninstructions: {from: own, harnesses: [claude, codex]}\ntools:\n" {
			t.Fatalf("the config backup = %q", got)
		}
	})

	t.Run("a bad source is invalid", func(t *testing.T) {
		t.Parallel()
		m := newSetMachine(t)
		before := snapshotDir(t, m.home)
		for _, spec := range []InstructionSpec{{From: "set:x"}, {Harnesses: []harness.ID{harness.Claude}}, {From: "local:rel"}} {
			if _, err := m.open(Options{}).SetInstructions(t.Context(), spec, SetInstructionsOptions{}); !errors.Is(err, ErrInvalid) {
				t.Errorf("SetInstructions(%+v) err = %v, want ErrInvalid", spec, err)
			}
		}
		if after := snapshotDir(t, m.home); !equalMap(before, after) {
			t.Fatalf("a refused set changed the home:\n%v\nvs\n%v", before, after)
		}
	})

	t.Run("a dry run writes nothing", func(t *testing.T) {
		t.Parallel()
		for name, o := range map[string]Options{"option": {}, "bed": {DryRun: true}} {
			m := newSetMachine(t)
			before := snapshotDir(t, m.home)
			spec := InstructionSpec{From: SkillSource(SkillOwn), Harnesses: []harness.ID{harness.Claude}}
			rep, err := m.open(o).SetInstructions(t.Context(), spec, SetInstructionsOptions{DryRun: name == "option"})
			if err != nil {
				t.Fatal(err)
			}
			if rep.Config == nil || !rep.Config.Changed || string(rep.Config.After) != "version: 1\ninstructions: {from: own, harnesses: [claude]}\ntools:\n" {
				t.Fatalf("config change = %+v", rep.Config)
			}
			checkImportChanges(t, rep.Sync, map[harness.ID]harness.InstructionAction{harness.Claude: harness.InstructionLink})
			if after := snapshotDir(t, m.home); !equalMap(before, after) {
				t.Fatalf("a dry run changed the home:\n%v\nvs\n%v", before, after)
			}
			if _, err := os.Lstat(filepath.Join(m.user, ".claude", "CLAUDE.md")); !os.IsNotExist(err) {
				t.Fatalf("a dry run made a link: %v", err)
			}
		}
	})

	t.Run("read-only gives ErrReadOnly", func(t *testing.T) {
		t.Parallel()
		m := newSetMachine(t)
		if _, err := m.open(Options{ReadOnly: true}).SetInstructions(t.Context(),
			InstructionSpec{From: SkillSource(SkillOwn)}, SetInstructionsOptions{}); !errors.Is(err, ErrReadOnly) {
			t.Fatalf("err = %v, want ErrReadOnly", err)
		}
	})

	t.Run("a set starts the lock again", func(t *testing.T) {
		t.Parallel()
		m := newSetMachine(t)
		lock, err := LoadLock(filepath.Join(m.home, "toolbed.lock"))
		if err != nil {
			t.Fatal(err)
		}
		lock.Instructions = &LockSkill{SHA256: "sha256:" + strings.Repeat("ab", 32), Commit: strings.Repeat("cd", 20)}
		if err := lock.Save(); err != nil {
			t.Fatal(err)
		}
		if _, err := m.open(Options{}).SetInstructions(t.Context(), InstructionSpec{From: SkillSource(SkillOwn)}, SetInstructionsOptions{}); err != nil {
			t.Fatal(err)
		}
		after, err := LoadLock(filepath.Join(m.home, "toolbed.lock"))
		if err != nil || after.Instructions != nil {
			t.Fatalf("the lock keeps the instructions: %+v, %v", after.Instructions, err)
		}
		// A sync with a source that is not a git source also removes a lock
		// entry that a hand edit left.
		m = newSetMachine(t)
		m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ninstructions: own\ntools:\n")
		lock, err = LoadLock(filepath.Join(m.home, "toolbed.lock"))
		if err != nil {
			t.Fatal(err)
		}
		lock.Instructions = &LockSkill{SHA256: "sha256:" + strings.Repeat("ab", 32)}
		if err := lock.Save(); err != nil {
			t.Fatal(err)
		}
		if _, err := m.open(Options{}).Sync(t.Context(), SyncOptions{}); err != nil {
			t.Fatal(err)
		}
		if after, err := LoadLock(filepath.Join(m.home, "toolbed.lock")); err != nil || after.Instructions != nil {
			t.Fatalf("the lock keeps the instructions after a sync: %+v, %v", after.Instructions, err)
		}
	})
}

func checkImportChanges(t *testing.T, changes []harness.InstructionChange, want map[harness.ID]harness.InstructionAction) {
	t.Helper()
	got := map[harness.ID]harness.InstructionAction{}
	for _, ch := range changes {
		if ch.Err != nil {
			t.Errorf("%s: %v", ch.Harness, ch.Err)
		}
		got[ch.Harness] = ch.Action
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("changes = %v, want %v", got, want)
	}
}

func (m *fakeMachine) placedInstructions(t *testing.T) *harness.Placed {
	t.Helper()
	placed, err := harness.LoadPlaced(filepath.Join(m.home, "cache", "placed.json"))
	if err != nil {
		t.Fatal(err)
	}
	return placed
}

func instructionRow(files []harness.InstructionFile, id harness.ID) harness.InstructionFile {
	for _, f := range files {
		if f.Harness == id {
			return f
		}
	}
	return harness.InstructionFile{}
}
