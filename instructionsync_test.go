package toolbed

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/trebi-ai/agent-toolbed/harness"
)

// instructionMachine has claude, codex, grok and cursor on it, and the one
// copy of the instructions.
type instructionMachine struct {
	*fakeMachine
	copyPath string
}

func (f *instructionMachine) setConfig(config string) {
	f.t.Helper()
	f.write(filepath.Join(f.home, "toolbed.yaml"), "version: 1\n"+config+"tools:\n")
}

func (f *instructionMachine) path(id harness.ID) string {
	f.t.Helper()
	path, ok := harness.NewFacts(f.user, "darwin", nil).InstructionPath(id)
	if !ok {
		f.t.Fatalf("no instruction file for %s", id)
	}
	return path
}

func (f *instructionMachine) placed() *harness.Placed {
	f.t.Helper()
	placed, err := harness.LoadPlaced(filepath.Join(f.home, "cache", "placed.json"))
	if err != nil {
		f.t.Fatal(err)
	}
	return placed
}

func TestSyncInstructionsStates(t *testing.T) {
	t.Parallel()
	own := "instructions: own\n"
	tests := []struct {
		name     string
		config   string
		files    map[harness.ID]string
		actions  map[harness.ID]harness.InstructionAction
		backups  []harness.ID
		states   map[harness.ID]harness.InstructionState
		keptText map[harness.ID]string
		notes    []string
	}{
		{
			name:   "missing gives link",
			config: own,
			actions: map[harness.ID]harness.InstructionAction{
				harness.Claude: harness.InstructionLink, harness.Codex: harness.InstructionLink, harness.Grok: harness.InstructionLink},
		},
		{
			name:   "same gives replace and a backup",
			config: own,
			files:  map[harness.ID]string{harness.Claude: "# Rules\n"},
			actions: map[harness.ID]harness.InstructionAction{
				harness.Claude: harness.InstructionReplace, harness.Codex: harness.InstructionLink, harness.Grok: harness.InstructionLink},
			backups: []harness.ID{harness.Claude},
		},
		{
			name:   "differs gives leave",
			config: own,
			files:  map[harness.ID]string{harness.Grok: "# Mine\n"},
			actions: map[harness.ID]harness.InstructionAction{harness.Claude: harness.InstructionLink, harness.Codex: harness.InstructionLink,
				harness.Grok: harness.InstructionLeave},
			states:   map[harness.ID]harness.InstructionState{harness.Grok: harness.InstructionDiffers},
			keptText: map[harness.ID]string{harness.Grok: "# Mine\n"},
			notes:    []string{"other text than the one copy", "instructions diff grok"},
		},
		{
			name:    "a listed cursor gives a note",
			config:  "instructions:\n  from: own\n  harnesses: [claude, cursor]\n",
			actions: map[harness.ID]harness.InstructionAction{harness.Claude: harness.InstructionLink},
			states: map[harness.ID]harness.InstructionState{harness.Claude: harness.InstructionLinked,
				harness.Codex: harness.InstructionMissing, harness.Cursor: harness.InstructionUnsupported},
			notes: []string{"cursor is in instructions: harnesses, but it has no global instruction file"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newInstructionMachine(t, tt.config)
			for id, text := range tt.files {
				f.write(f.path(id), text)
			}
			var events []Event
			b := f.open(Options{Events: func(e Event) { events = append(events, e) }})
			rep, err := b.Sync(t.Context(), SyncOptions{})
			if err != nil {
				t.Fatal(err)
			}
			checkInstructionChanges(t, rep, tt.actions)
			for _, ch := range rep.Instructions {
				if slices.Contains(tt.backups, ch.Harness) {
					if ch.Backup == "" || !strings.HasPrefix(ch.Backup, filepath.Join(f.home, "backups")) ||
						readFile(t, ch.Backup) != tt.files[ch.Harness] {
						t.Errorf("backup of %s = %q", ch.Harness, ch.Backup)
					}
				} else if ch.Backup != "" {
					t.Errorf("%s has a backup %q", ch.Harness, ch.Backup)
				}
			}
			for _, note := range tt.notes {
				if !slices.ContainsFunc(rep.InstructionNotes, func(n string) bool { return strings.Contains(n, note) }) {
					t.Errorf("notes %q miss %q", rep.InstructionNotes, note)
				}
			}
			st, err := b.Instructions(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			for id, state := range tt.states {
				if got := instructionRow(st.Files, id).State; got != state {
					t.Errorf("%s state = %s, want %s", id, got, state)
				}
			}
			placed := f.placed()
			for _, row := range st.Files {
				_, recorded := placed.Instruction(row.Path)
				switch row.State {
				case harness.InstructionLinked:
					if !recorded || readFile(t, row.Path) != "# Rules\n" {
						t.Errorf("%s is linked, but the record is %v or the text differs", row.Harness, recorded)
					}
				default:
					if recorded {
						t.Errorf("%s is %s and has a record", row.Harness, row.State)
					}
				}
				if want := tt.keptText[row.Harness]; want != "" && readFile(t, row.Path) != want {
					t.Errorf("%s text changed: %q", row.Harness, readFile(t, row.Path))
				}
			}
			n := 0
			for _, e := range events {
				if e.Kind == EventInstructionPlaced {
					n++
					if e.Part != PartInstructions || e.Command != "sync" || !strings.HasPrefix(e.Text, "instructions "+string(e.Harness)+": ") {
						t.Errorf("event = %+v", e)
					}
				}
			}
			if n != len(tt.actions) {
				t.Errorf("%d instruction events, want %d", n, len(tt.actions))
			}

			// A second sync keeps each link and leaves each file again.
			again := map[harness.ID]harness.InstructionAction{}
			for id, action := range tt.actions {
				switch action {
				case harness.InstructionLink, harness.InstructionReplace:
					again[id] = harness.InstructionKeep
				default:
					again[id] = action
				}
			}
			rep, err = f.open(Options{}).Sync(t.Context(), SyncOptions{})
			if err != nil {
				t.Fatal(err)
			}
			checkInstructionChanges(t, rep, again)
		})
	}
}

func TestSyncInstructionsNotManaged(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	installHarnesses(t, m, harness.Claude, harness.Codex)
	claude := m.write(filepath.Join(m.user, ".claude", "CLAUDE.md"), "# Claude\n")
	codex := m.write(filepath.Join(m.user, ".codex", "AGENTS.md"), "# Codex\n")
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n")
	before := snapshotDir(t, m.user)
	b := m.open(Options{})
	rep, err := b.Sync(t.Context(), SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Instructions) != 0 || len(rep.InstructionNotes) != 0 {
		t.Fatalf("a sync with no entry changed the instructions: %+v %q", rep.Instructions, rep.InstructionNotes)
	}
	if after := snapshotDir(t, m.user); !equalMap(before, after) {
		t.Fatalf("a sync with no entry changed a harness file:\n%v\nvs\n%v", before, after)
	}
	if st, err := b.Instructions(t.Context()); err != nil || !slices.Equal(st.Notes, []string{"not managed"}) || st.Source != "" {
		t.Fatalf("status = %+v, %v", st, err)
	}
	for _, p := range []string{claude, codex} {
		if st, err := os.Lstat(p); err != nil || st.Mode()&os.ModeSymlink != 0 {
			t.Fatalf("%s changed: %v, %v", p, st, err)
		}
	}

	// With old records, each link becomes a plain file with the same text.
	copyPath := m.write(filepath.Join(m.home, "instructions", "AGENTS.md"), "# Rules\n")
	for _, p := range []string{claude, codex} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
		m.symlink(copyPath, p)
	}
	placed, err := harness.LoadPlaced(filepath.Join(m.home, "cache", "placed.json"))
	if err != nil {
		t.Fatal(err)
	}
	placed.SetInstruction(harness.PlacedInstruction{Harness: harness.Claude, Link: claude, Target: copyPath})
	placed.SetInstruction(harness.PlacedInstruction{Harness: harness.Codex, Link: codex, Target: copyPath})
	if err := placed.Save(); err != nil {
		t.Fatal(err)
	}
	rep, err = m.open(Options{}).Sync(t.Context(), SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	checkInstructionChanges(t, rep, map[harness.ID]harness.InstructionAction{
		harness.Claude: harness.InstructionRelease, harness.Codex: harness.InstructionRelease})
	for _, p := range []string{claude, codex} {
		if st, err := os.Lstat(p); err != nil || st.Mode()&os.ModeSymlink != 0 {
			t.Fatalf("%s is still a link: %v, %v", p, st, err)
		}
		if got := readFile(t, p); got != "# Rules\n" {
			t.Fatalf("%s = %q", p, got)
		}
	}
	// The copy itself is not removed: the harness files now hold its text.
	if _, err := os.Lstat(copyPath); err != nil {
		t.Fatal(err)
	}
	placed, err = harness.LoadPlaced(filepath.Join(m.home, "cache", "placed.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(placed.Instructions) != 0 {
		t.Fatalf("the records stay: %+v", placed.Instructions)
	}
}

func TestSyncInstructionsHarnessDropped(t *testing.T) {
	t.Parallel()
	f := newInstructionMachine(t, "instructions:\n  from: own\n  harnesses: [claude, codex]\n")
	if _, err := f.open(Options{}).Sync(t.Context(), SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	claude, codex, grok := f.path(harness.Claude), f.path(harness.Codex), f.path(harness.Grok)
	if readLink(t, codex) != f.copyPath {
		t.Fatalf("codex links to %q", readLink(t, codex))
	}
	if _, err := os.Lstat(grok); !os.IsNotExist(err) {
		t.Fatalf("grok has a file: %v", err)
	}

	// Codex leaves harnesses: its link becomes a plain file.
	f.setConfig("instructions:\n  from: own\n  harnesses: [claude, grok]\n")
	rep, err := f.open(Options{}).Sync(t.Context(), SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	checkInstructionChanges(t, rep, map[harness.ID]harness.InstructionAction{
		harness.Claude: harness.InstructionKeep, harness.Codex: harness.InstructionRelease, harness.Grok: harness.InstructionLink})
	if st, err := os.Lstat(codex); err != nil || st.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("codex is still a link: %v, %v", st, err)
	}
	if got := readFile(t, codex); got != "# Rules\n" {
		t.Fatalf("codex = %q", got)
	}
	if _, ok := f.placed().Instruction(codex); ok {
		t.Fatal("the record of codex stays")
	}
	if readLink(t, claude) != f.copyPath {
		t.Fatalf("claude links to %q", readLink(t, claude))
	}
}

func TestSyncInstructionsToolsOnly(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		o      SyncOptions
		linked bool
	}{
		{"tools", SyncOptions{Tools: []string{"jq"}}, false},
		{"skills part", SyncOptions{Parts: []Part{PartSkills}}, false},
		{"commands and mcp", SyncOptions{Parts: []Part{PartCommands, PartMCP}}, false},
		{"instructions part", SyncOptions{Parts: []Part{PartInstructions}}, true},
		{"all parts", SyncOptions{}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newInstructionMachine(t, "instructions: own\ntools:\n  jq:\n")
			f.write(filepath.Join(f.home, "toolbed.lock"),
				"version: 1\ntools:\n  jq:\n    version: 1.7.1\n    source: system\n    bins: [jq]\n    system: {brew: jq}\n")
			codex := f.path(harness.Codex)
			rep, err := f.open(Options{}).Sync(t.Context(), tt.o)
			if err != nil {
				t.Fatal(err)
			}
			_, statErr := os.Lstat(codex)
			records := len(f.placed().Instructions)
			if tt.linked {
				if statErr != nil || records != 3 || len(rep.Instructions) != 3 {
					t.Fatalf("the instructions part did not link: %v, %d records, %+v", statErr, records, rep.Instructions)
				}
				return
			}
			if !os.IsNotExist(statErr) || records != 0 || len(rep.Instructions) != 0 {
				t.Fatalf("a limited sync changed the instructions: %v, %d records, %+v", statErr, records, rep.Instructions)
			}
		})
	}
}

func TestSyncInstructionsDryRun(t *testing.T) {
	t.Parallel()
	f := newInstructionMachine(t, "instructions: own\n")
	claude, codex := f.path(harness.Claude), f.path(harness.Codex)
	f.write(claude, "# Rules\n")
	beforeHome, beforeUser := snapshotDir(t, f.home), snapshotDir(t, f.user)
	for _, o := range []Options{{}, {DryRun: true}} {
		rep, err := f.open(o).Sync(t.Context(), SyncOptions{DryRun: true})
		if err != nil {
			t.Fatal(err)
		}
		checkInstructionChanges(t, rep, map[harness.ID]harness.InstructionAction{
			harness.Claude: harness.InstructionReplace, harness.Codex: harness.InstructionLink, harness.Grok: harness.InstructionLink})
		if len(rep.Instructions[0].Backup) != 0 {
			t.Fatalf("a dry run plans a backup: %+v", rep.Instructions[0])
		}
	}
	if after := snapshotDir(t, f.home); !equalMap(beforeHome, after) {
		t.Fatalf("a dry run changed the home:\n%v\nvs\n%v", beforeHome, after)
	}
	if after := snapshotDir(t, f.user); !equalMap(beforeUser, after) {
		t.Fatalf("a dry run changed a harness file:\n%v\nvs\n%v", beforeUser, after)
	}
	if st, err := os.Lstat(claude); err != nil || st.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("claude became a link: %v, %v", st, err)
	}
	if _, err := os.Lstat(codex); !os.IsNotExist(err) {
		t.Fatalf("codex got a file: %v", err)
	}
}

func TestSyncInstructionsLocal(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	installHarnesses(t, m, harness.Claude, harness.Codex)
	local := m.write(filepath.Join(m.user, "dotfiles", "AGENTS.md"), "# Dot\n")
	m.write(filepath.Join(m.home, "instructions", "AGENTS.md"), "# Old copy\n")
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ninstructions: local:~/dotfiles/AGENTS.md\ntools:\n")
	if _, err := m.open(Options{}).Sync(t.Context(), SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	copyPath := filepath.Join(m.home, "instructions", "AGENTS.md")
	if got := readLink(t, copyPath); got != local {
		t.Fatalf("the one copy links to %q, want %q", got, local)
	}
	codex := filepath.Join(m.user, ".codex", "AGENTS.md")
	if got := readLink(t, codex); got != copyPath {
		t.Fatalf("codex links to %q, want the one copy %q", got, copyPath)
	}
	// A write through a harness file changes the local file.
	if err := os.WriteFile(codex, []byte("# New\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, local); got != "# New\n" {
		t.Fatalf("the local file = %q", got)
	}
	// The old plain copy is in the backups. A second sync changes nothing
	// and adds no backup.
	backups := filepath.Join(m.home, "backups")
	if got := snapshotDir(t, backups); len(got) != 1 {
		t.Fatalf("backups = %v", got)
	}
	rep, err := m.open(Options{}).Sync(t.Context(), SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	checkInstructionChanges(t, rep, map[harness.ID]harness.InstructionAction{
		harness.Claude: harness.InstructionKeep, harness.Codex: harness.InstructionKeep})
	if got := snapshotDir(t, backups); len(got) != 1 {
		t.Fatalf("a second sync added a backup: %v", got)
	}

	// A missing local file is an error that names the source.
	if err := os.Remove(local); err != nil {
		t.Fatal(err)
	}
	_, err = m.open(Options{}).Sync(t.Context(), SyncOptions{})
	if err == nil || !strings.Contains(err.Error(), "local:~/dotfiles/AGENTS.md") {
		t.Fatalf("err = %v, want an error that names the local source", err)
	}
}

func TestSyncInstructionsRenameBreaksLink(t *testing.T) {
	t.Parallel()
	f := newInstructionMachine(t, "instructions: own\n")
	if _, err := f.open(Options{}).Sync(t.Context(), SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	claude := f.path(harness.Claude)
	if err := os.Remove(claude); err != nil {
		t.Fatal(err)
	}
	f.write(claude, "# Mine now\n")
	rep, err := f.open(Options{}).Sync(t.Context(), SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	checkInstructionChanges(t, rep, map[harness.ID]harness.InstructionAction{
		harness.Claude: harness.InstructionLeave, harness.Codex: harness.InstructionKeep, harness.Grok: harness.InstructionKeep})
	if got := readFile(t, claude); got != "# Mine now\n" {
		t.Fatalf("the file of the user changed: %q", got)
	}
	if st, err := os.Lstat(claude); err != nil || st.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("the file became a link: %v, %v", st, err)
	}
	if _, ok := f.placed().Instruction(claude); ok {
		t.Fatal("the record of a file with other text stays")
	}
	st, err := f.open(Options{}).Instructions(t.Context())
	if err != nil || instructionRow(st.Files, harness.Claude).State != harness.InstructionDiffers {
		t.Fatalf("claude = %+v, %v; want differs", instructionRow(st.Files, harness.Claude), err)
	}
}

// instructionGit is a git API with one commit and one raw file.
type instructionGit struct {
	mu     sync.Mutex
	uris   []string
	commit string
	body   string
}

func (g *instructionGit) serve(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.uris = append(g.uris, r.URL.RequestURI())
		g.mu.Unlock()
		switch {
		case strings.Contains(r.URL.Path, "/commits/"):
			_, _ = w.Write([]byte(g.commit))
		case strings.Contains(r.URL.Path, "/contents/"):
			if r.Header.Get("Accept") != "application/vnd.github.raw" {
				http.Error(w, "want the raw media type", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(g.body))
		default:
			http.NotFound(w, r)
		}
	}))
}

func (g *instructionGit) requests() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.uris)
}

func TestSyncInstructionsGitHub(t *testing.T) {
	t.Parallel()
	commit := strings.Repeat("ab", 20)
	g := &instructionGit{commit: commit, body: "# From git\n"}
	srv := g.serve(t)
	defer srv.Close()
	f := newInstructionMachine(t, "instructions: github:owner/repo/AGENTS.md@v1\n")
	if err := os.Remove(f.copyPath); err != nil {
		t.Fatal(err)
	}
	github := Options{GitHubAPI: srv.URL, HTTPClient: srv.Client()}
	rep, err := f.open(github).Sync(t.Context(), SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, f.copyPath); got != "# From git\n" || !rep.LockChanged {
		t.Fatalf("copy = %q, lock changed %v", got, rep.LockChanged)
	}
	lock, err := LoadLock(filepath.Join(f.home, "toolbed.lock"))
	if err != nil {
		t.Fatal(err)
	}
	want := &LockSkill{SHA256: "sha256:" + sha256HexText([]byte("# From git\n")), Commit: commit}
	if !reflect.DeepEqual(lock.Instructions, want) {
		t.Fatalf("lock instructions = %+v, want %+v", lock.Instructions, want)
	}
	if text := readFile(t, filepath.Join(f.home, "toolbed.lock")); !strings.Contains(text, "instructions: {sha256:") ||
		!strings.Contains(text, want.SHA256) || !strings.Contains(text, "commit: "+commit+"}") {
		t.Fatalf("lock text =\n%s", text)
	}
	uris := g.requests()
	if want := []string{"/repos/owner/repo/commits/v1", "/repos/owner/repo/contents/AGENTS.md?ref=" + commit}; !slices.Equal(uris, want) {
		t.Fatalf("requests = %q, want %q", uris, want)
	}
	checkInstructionChanges(t, rep, map[harness.ID]harness.InstructionAction{
		harness.Claude: harness.InstructionLink, harness.Codex: harness.InstructionLink, harness.Grok: harness.InstructionLink})

	// The second sync asks for the locked commit, and the lock does not change.
	lockBefore := readFile(t, filepath.Join(f.home, "toolbed.lock"))
	rep, err = f.open(github).Sync(t.Context(), SyncOptions{})
	if err != nil || rep.LockChanged {
		t.Fatalf("second sync: %v, lock changed %v", err, rep.LockChanged)
	}
	if uris = g.requests(); len(uris) != 3 || uris[2] != "/repos/owner/repo/contents/AGENTS.md?ref="+commit {
		t.Fatalf("requests = %q, want one more at the locked commit", uris)
	}
	if got := readFile(t, filepath.Join(f.home, "toolbed.lock")); got != lockBefore {
		t.Fatalf("the lock changed:\n%s", got)
	}

	// An edited copy stays and gives a note.
	if err := os.WriteFile(f.copyPath, []byte("# Edited\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rep, err = f.open(github).Sync(t.Context(), SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, f.copyPath); got != "# Edited\n" {
		t.Fatalf("the edited copy changed: %q", got)
	}
	if !slices.ContainsFunc(rep.InstructionNotes, func(n string) bool { return strings.Contains(n, "differs from the lock") }) {
		t.Fatalf("notes = %q", rep.InstructionNotes)
	}

	// A dry run fetches nothing.
	if err := os.Remove(f.copyPath); err != nil {
		t.Fatal(err)
	}
	rep, err = f.open(github).Sync(t.Context(), SyncOptions{DryRun: true})
	if err != nil || len(rep.Instructions) != 0 || len(g.requests()) != 4 {
		t.Fatalf("dry run: %v, changes %+v, requests %d", err, rep.Instructions, len(g.requests()))
	}
	if !slices.Contains(rep.InstructionNotes, "dry run: sync fetches the git source into the one copy") {
		t.Fatalf("notes = %q", rep.InstructionNotes)
	}
	if _, err := os.Lstat(f.copyPath); !os.IsNotExist(err) {
		t.Fatalf("a dry run wrote the copy: %v", err)
	}
	// The next sync writes the copy again from the locked commit.
	rep, err = f.open(github).Sync(t.Context(), SyncOptions{})
	if err != nil || readFile(t, f.copyPath) != "# From git\n" {
		t.Fatalf("sync with a missing copy: %v, %q", err, readFile(t, f.copyPath))
	}
	if !slices.Contains(rep.InstructionNotes, "the one copy was missing; sync wrote it again from commit "+commit) {
		t.Fatalf("notes = %q", rep.InstructionNotes)
	}

	// A source with no path uses AGENTS.md, and the lock keeps the new commit.
	f.setConfig("instructions: github:owner/repo\ntools:\n")
	g.commit = strings.Repeat("cd", 20)
	if err := os.Remove(f.copyPath); err != nil {
		t.Fatal(err)
	}
	lock, err = LoadLock(filepath.Join(f.home, "toolbed.lock"))
	if err != nil {
		t.Fatal(err)
	}
	lock.Instructions = nil
	if err := lock.Save(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.open(github).Sync(t.Context(), SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	uris = g.requests()
	if last := uris[len(uris)-2:]; !slices.Equal(last, []string{"/repos/owner/repo/commits/HEAD", "/repos/owner/repo/contents/AGENTS.md?ref=" + g.commit}) {
		t.Fatalf("requests = %q", uris)
	}
}

func TestSyncInstructionsEvents(t *testing.T) {
	t.Parallel()
	f := newInstructionMachine(t, "instructions:\n  from: own\n  harnesses: [claude, cursor]\n")
	f.write(f.path(harness.Grok), "# Mine\n")
	var got []Event
	if _, err := f.open(Options{Events: func(e Event) { got = append(got, e) }}).Sync(t.Context(), SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	var kinds []EventKind
	for _, e := range got {
		if e.Part == PartInstructions {
			kinds = append(kinds, e.Kind)
			if e.At.IsZero() {
				t.Fatal("an instruction event has no time")
			}
		}
	}
	if !slices.Equal(kinds, []EventKind{EventNote, EventInstructionPlaced}) {
		t.Fatalf("instruction events = %v, want a note for cursor then one placement", kinds)
	}
}

func TestDoctorInstructions(t *testing.T) {
	t.Parallel()
	t.Run("not managed", func(t *testing.T) {
		t.Parallel()
		f := newInstructionMachine(t, "")
		fs := instructionFindings(t, f.open(Options{}))
		if want := []Finding{{Area: "instructions", Level: LevelOK, Text: "not managed"}}; !reflect.DeepEqual(fs, want) {
			t.Fatalf("findings = %+v, want %+v", fs, want)
		}
	})
	t.Run("a differing file", func(t *testing.T) {
		t.Parallel()
		f := newInstructionMachine(t, "instructions: own\n")
		f.write(f.path(harness.Grok), "# Mine\n")
		if _, err := f.open(Options{}).Sync(t.Context(), SyncOptions{}); err != nil {
			t.Fatal(err)
		}
		fs := instructionFindings(t, f.open(Options{}))
		want := []Finding{
			{Area: "instructions", Subject: filepath.Join("~", ".grok", "AGENTS.md"), Level: LevelNote,
				Text: "the file has other text than the one copy; it stays", Fix: "toolbed instructions diff grok"},
			{Area: "instructions", Level: LevelOK, Text: "2 of 3 harnesses linked"},
		}
		if !reflect.DeepEqual(fs, want) {
			t.Fatalf("findings = %+v, want %+v", fs, want)
		}
	})
	t.Run("all linked", func(t *testing.T) {
		t.Parallel()
		f := newInstructionMachine(t, "instructions: own\n")
		if _, err := f.open(Options{}).Sync(t.Context(), SyncOptions{}); err != nil {
			t.Fatal(err)
		}
		fs := instructionFindings(t, f.open(Options{}))
		if want := []Finding{{Area: "instructions", Level: LevelOK, Text: "3 of 3 harnesses linked"}}; !reflect.DeepEqual(fs, want) {
			t.Fatalf("findings = %+v, want %+v", fs, want)
		}
	})
	t.Run("a product layer sets instructions", func(t *testing.T) {
		t.Parallel()
		f := newInstructionMachine(t, "")
		layer := f.write(filepath.Join(f.home, "layers", "product.yaml"), "version: 1\ninstructions: own\ntools:\n")
		fs := instructionFindings(t, f.open(Options{}))
		want := []Finding{
			{Area: "instructions", Subject: layer, Level: LevelNote, Text: "instructions: has no effect here; only the user file counts"},
			{Area: "instructions", Level: LevelOK, Text: "not managed"},
		}
		if !reflect.DeepEqual(fs, want) {
			t.Fatalf("findings = %+v, want %+v", fs, want)
		}
	})
	t.Run("a listed harness with no file and a missing copy", func(t *testing.T) {
		t.Parallel()
		f := newInstructionMachine(t, "instructions:\n  from: own\n  harnesses: [claude, cursor]\n")
		if err := os.Remove(f.copyPath); err != nil {
			t.Fatal(err)
		}
		fs := instructionFindings(t, f.open(Options{}))
		want := []Finding{
			{Area: "instructions", Subject: "cursor", Level: LevelNote,
				Text: "it is in instructions: harnesses, but it has no global instruction file"},
			{Area: "instructions", Subject: f.copyPath, Level: LevelNote, Text: "the one copy of the instructions is missing",
				Fix: "toolbed instructions import <harness>"},
			{Area: "instructions", Level: LevelOK, Text: "0 of 1 harnesses linked"},
		}
		if !reflect.DeepEqual(fs, want) {
			t.Fatalf("findings = %+v, want %+v", fs, want)
		}
	})
}

func TestUninstallReleasesInstructions(t *testing.T) {
	t.Parallel()
	f := newInstructionMachine(t, "instructions: own\n")
	if _, err := f.open(Options{}).Sync(t.Context(), SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	claude, codex := f.path(harness.Claude), f.path(harness.Codex)
	if len(f.placed().Instructions) != 3 {
		t.Fatalf("records = %+v", f.placed().Instructions)
	}
	rep, err := f.open(Options{}).Uninstall(t.Context(), UninstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{claude, codex} {
		if st, err := os.Lstat(p); err != nil || st.Mode()&os.ModeSymlink != 0 {
			t.Fatalf("%s is still a link: %v, %v", p, st, err)
		}
		if got := readFile(t, p); got != "# Rules\n" {
			t.Fatalf("%s = %q", p, got)
		}
		if !slices.Contains(rep.Kept, p) {
			t.Fatalf("kept %q misses %s", rep.Kept, p)
		}
	}
	if got := f.placed(); len(got.Instructions) != 0 {
		t.Fatalf("the records stay: %+v", got.Instructions)
	}
	// A purge after the release keeps the text in each harness file.
	f.setConfig("instructions: own\n")
	if _, err := f.open(Options{}).Sync(t.Context(), SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.open(Options{Asker: yesAsker{}}).Uninstall(t.Context(), UninstallOptions{Purge: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(f.home, "instructions")); !os.IsNotExist(err) {
		t.Fatalf("the one copy stays after a purge: %v", err)
	}
	for _, p := range []string{claude, codex} {
		if got := readFile(t, p); got != "# Rules\n" {
			t.Fatalf("%s = %q after a purge", p, got)
		}
	}
}

func TestInstructionsNoRealHome(t *testing.T) {
	t.Parallel()
	f := newInstructionMachine(t, "instructions: own\n")
	inside := func(p string) bool {
		rel, err := filepath.Rel(f.root, p)
		return p != "" && err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	var events []Event
	rep, err := f.open(Options{Events: func(e Event) { events = append(events, e) }}).Sync(t.Context(), SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Instructions) == 0 {
		t.Fatal("no instruction changes")
	}
	for _, ch := range rep.Instructions {
		if !inside(ch.Path) || (ch.Backup != "" && !inside(ch.Backup)) {
			t.Errorf("change outside the temp folders: %+v", ch)
		}
	}
	for _, e := range events {
		if e.Kind == EventInstructionPlaced && !strings.Contains(e.Text, f.root) {
			t.Errorf("event text has no path of the temp folders: %+v", e)
		}
	}
	for _, rec := range f.placed().Instructions {
		if !inside(rec.Link) || !inside(rec.Target) {
			t.Errorf("record outside the temp folders: %+v", rec)
		}
	}
}

func newInstructionMachine(t *testing.T, config string) *instructionMachine {
	t.Helper()
	m := newFakeMachine(t)
	installHarnesses(t, m, harness.Claude, harness.Codex, harness.Grok, harness.Cursor)
	f := &instructionMachine{fakeMachine: m,
		copyPath: m.write(filepath.Join(m.home, "instructions", "AGENTS.md"), "# Rules\n")}
	f.setConfig(config)
	return f
}

func checkInstructionChanges(t *testing.T, rep SyncReport, want map[harness.ID]harness.InstructionAction) {
	t.Helper()
	got := map[harness.ID]harness.InstructionAction{}
	for _, ch := range rep.Instructions {
		if ch.Err != nil {
			t.Errorf("%s: %v", ch.Harness, ch.Err)
		}
		got[ch.Harness] = ch.Action
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("changes = %v, want %v", got, want)
	}
}

func instructionFindings(t *testing.T, b *Bed) []Finding {
	t.Helper()
	rep, err := b.Doctor(t.Context(), DoctorOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var out []Finding
	for _, f := range rep.Findings {
		if f.Area == "instructions" {
			out = append(out, f)
		}
	}
	return out
}
