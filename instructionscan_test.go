package toolbed

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestScanInstructions(t *testing.T) {
	t.Parallel()
	m, root := scanTree(t)
	scan, err := m.open(Options{WorkDir: root}).ScanInstructions(t.Context(), InstructionScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if scan.Root != root {
		t.Fatalf("Root = %q, want the work folder %q", scan.Root, root)
	}
	if scan.Fixed != nil {
		t.Fatalf("a scan with no fix lists fixes: %+v", scan.Fixed)
	}

	t.Run("each state", func(t *testing.T) {
		t.Parallel()
		links := runtime.GOOS != "windows"
		tests := []struct {
			path  string
			state RepoInstructionState
			extra int
			// link tells that the case needs a file link.
			link bool
		}{
			{"CLAUDE.md", RepoInstructionStub, 0, false},
			{"GEMINI.md", RepoInstructionStub, 0, false},
			{"alone/CLAUDE.md", RepoInstructionAlone, 0, false},
			{"alone/GEMINI.md", RepoInstructionAlone, 0, false},
			{"copy/CLAUDE.md", RepoInstructionDiffers, 0, false},
			{"dangling/CLAUDE.md", RepoInstructionDiffers, 0, true},
			{"dangling/GEMINI.md", RepoInstructionLinked, 0, true},
			{"drift/CLAUDE.md", RepoInstructionDiffers, 2, false},
			{"drift/GEMINI.md", RepoInstructionDiffers, 1, false},
			{"linked/CLAUDE.md", RepoInstructionLinked, 0, true},
			{"linked/GEMINI.md", RepoInstructionLinked, 0, true},
			{"nested/deep/pkg/CLAUDE.md", RepoInstructionStub, 0, false},
			{"orphan/CLAUDE.md", RepoInstructionAlone, 0, true},
			{"other/CLAUDE.md", RepoInstructionDiffers, 1, true},
		}
		// The table is in the order of the walk. node_modules, vendor, .git,
		// .github, and the folder link add no row.
		var want []RepoInstructionFile
		for _, tt := range tests {
			if tt.link && !links {
				continue
			}
			row := RepoInstructionFile{Path: tt.path, Name: filepath.Base(tt.path), State: tt.state, Extra: tt.extra}
			if got := scanRow(scan, tt.path); got != row {
				t.Errorf("%s = %+v, want %+v", tt.path, got, row)
			}
			want = append(want, row)
		}
		if !slices.Equal(scan.Files, want) {
			t.Fatalf("files =\n%+v\nwant\n%+v", scan.Files, want)
		}
	})

	t.Run("a root option", func(t *testing.T) {
		t.Parallel()
		dir := filepath.Join(root, "drift")
		scan, err := m.open(Options{}).ScanInstructions(t.Context(), InstructionScanOptions{Root: dir})
		if err != nil {
			t.Fatal(err)
		}
		want := []RepoInstructionFile{
			{Path: "CLAUDE.md", Name: "CLAUDE.md", State: RepoInstructionDiffers, Extra: 2},
			{Path: "GEMINI.md", Name: "GEMINI.md", State: RepoInstructionDiffers, Extra: 1},
		}
		if scan.Root != dir || !slices.Equal(scan.Files, want) {
			t.Fatalf("scan = %+v", scan)
		}
	})

	t.Run("a root that is not a folder", func(t *testing.T) {
		t.Parallel()
		b := m.open(Options{})
		for _, dir := range []string{filepath.Join(root, "AGENTS.md"), filepath.Join(root, "nope")} {
			if _, err := b.ScanInstructions(t.Context(), InstructionScanOptions{Root: dir}); !errors.Is(err, ErrNotFound) {
				t.Errorf("root %s: err = %v, want ErrNotFound", dir, err)
			}
		}
	})

	t.Run("no root", func(t *testing.T) {
		t.Parallel()
		// With no root and no work folder, the scan does not guess a folder.
		if _, err := m.open(Options{}).ScanInstructions(t.Context(), InstructionScanOptions{}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("err = %v, want ErrInvalid", err)
		}
	})

	t.Run("a root that is a folder link", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" {
			t.Skip("symlinks need a privilege on Windows")
		}
		link := filepath.Join(m.root, "link")
		m.symlink(root, link)
		got, err := m.open(Options{}).ScanInstructions(t.Context(), InstructionScanOptions{Root: link})
		if err != nil || got.Root != link || !slices.Equal(got.Files, scan.Files) {
			t.Fatalf("scan = %+v, %v; want the files of the target", got, err)
		}
	})

	t.Run("a canceled context", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := m.open(Options{}).ScanInstructions(ctx, InstructionScanOptions{Root: root}); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	})
}

func TestScanInstructionsFix(t *testing.T) {
	t.Parallel()
	links := runtime.GOOS != "windows"
	// fixRows holds the files that differ, in the order of the walk. detail
	// is the line of the question, and text is the old text of the file. A
	// link with no target has no old text.
	fixRows := []struct {
		path, detail, text string
		link               bool
	}{
		{"copy/CLAUDE.md", "copy/CLAUDE.md  (+0 lines not in AGENTS.md)", "# Same\n", false},
		{"dangling/CLAUDE.md", "dangling/CLAUDE.md  (+0 lines not in AGENTS.md)", "", true},
		{"drift/CLAUDE.md", "drift/CLAUDE.md  (+2 lines not in AGENTS.md)", "@AGENTS.md\nKeep\nMine one\nMine two\n", false},
		{"drift/GEMINI.md", "drift/GEMINI.md  (+1 line not in AGENTS.md)", "# Gemini\n", false},
		{"other/CLAUDE.md", "other/CLAUDE.md  (+1 line not in AGENTS.md)", "# Read me\n", true},
	}
	fixDetail := []string{}
	oldText := map[string]string{}
	for _, r := range fixRows {
		if r.link && !links {
			continue
		}
		fixDetail = append(fixDetail, r.detail)
		oldText[r.path] = r.text
	}
	kept := map[string]string{"CLAUDE.md": "@AGENTS.md\n", "GEMINI.md": "  @AGENTS.md \n\n",
		"alone/CLAUDE.md": "# Mine\n", "alone/GEMINI.md": "@AGENTS.md\n"}
	// unchanged fails when the tree differs from its snapshot, or when the
	// fix made a backup.
	unchanged := func(t *testing.T, m *fakeMachine, root string, before map[string]string) {
		t.Helper()
		if after := snapshotTree(t, root); !equalMap(before, after) {
			t.Fatalf("the tree changed:\n%v\nvs\n%v", before, after)
		}
		if _, err := os.Stat(filepath.Join(m.home, "backups")); !os.IsNotExist(err) {
			t.Fatalf("the fix made a backup: %v", err)
		}
	}

	t.Run("an answer yes", func(t *testing.T) {
		t.Parallel()
		m, root := scanTree(t)
		ask := &pickAsker{}
		scan, err := m.open(Options{WorkDir: root, Asker: ask}).ScanInstructions(t.Context(), InstructionScanOptions{Fix: true})
		if err != nil {
			t.Fatal(err)
		}
		if ask.q.Kind != AskApplyPlan || ask.q.Subject != "instructions" || ask.q.Default ||
			!strings.HasSuffix(ask.q.Text, "with @AGENTS.md?") || !slices.Equal(ask.q.Detail, fixDetail) {
			t.Fatalf("question = %+v", ask.q)
		}
		if len(scan.Fixed) != len(oldText) {
			t.Fatalf("fixed = %+v, want %d files", scan.Fixed, len(oldText))
		}
		for i, fix := range scan.Fixed {
			rel := filepath.ToSlash(strings.TrimPrefix(fix.Path, root+string(filepath.Separator)))
			text, ok := oldText[rel]
			if !ok || fix.Path != filepath.Join(root, filepath.FromSlash(rel)) {
				t.Errorf("fix %d = %+v, which is not a file of the tree", i, fix)
				continue
			}
			// A backup holds the old bytes. A link with no target has none.
			if text == "" && fix.Backup != "" {
				t.Errorf("%s: a link with no target got a backup %q", rel, fix.Backup)
			}
			if text != "" && (!strings.HasPrefix(fix.Backup, filepath.Join(m.home, "backups")) || readFile(t, fix.Backup) != text) {
				t.Errorf("backup of %s = %q, want %q below the backups", rel, fix.Backup, text)
			}
			if st, err := os.Lstat(fix.Path); err != nil || st.Mode()&os.ModeSymlink != 0 || readFile(t, fix.Path) != "@AGENTS.md\n" {
				t.Errorf("%s is not a plain stub: %v, %v", rel, st, err)
			}
		}
		for rel, text := range kept {
			if got := readFile(t, filepath.Join(root, filepath.FromSlash(rel))); got != text {
				t.Errorf("%s = %q; a stub or an alone file changed", rel, got)
			}
		}
		if links {
			// The old target of a link that differs keeps its bytes. A linked
			// file stays a link, and an alone link stays as it was.
			if got := readFile(t, filepath.Join(root, "README.md")); got != "# Read me\n" {
				t.Errorf("the old target of a link = %q", got)
			}
			for _, p := range []string{filepath.Join(root, "linked", "CLAUDE.md"), filepath.Join(root, "linked", "GEMINI.md")} {
				if got := readLink(t, p); got != filepath.Join(root, "linked", "AGENTS.md") {
					t.Errorf("%s links to %q; want the AGENTS.md next to it", p, got)
				}
			}
			if got := readLink(t, filepath.Join(root, "orphan", "CLAUDE.md")); got != filepath.Join(root, "orphan", "AGENTS.md") {
				t.Errorf("the alone link changed: it links to %q", got)
			}
		}

		// A second scan finds no file to fix, so it asks nothing.
		no := &noAsker{}
		again, err := m.open(Options{WorkDir: root, Asker: no}).ScanInstructions(t.Context(), InstructionScanOptions{Fix: true})
		if err != nil || len(again.Fixed) != 0 || no.q.Kind != "" {
			t.Fatalf("second fix = %+v, %v, question %+v", again.Fixed, err, no.q)
		}
		for _, f := range again.Files {
			if f.State == RepoInstructionDiffers {
				t.Errorf("%s still differs", f.Path)
			}
		}
	})

	t.Run("a dry run writes nothing", func(t *testing.T) {
		t.Parallel()
		for name, o := range map[string]Options{"option": {}, "bed": {DryRun: true}} {
			m, root := scanTree(t)
			before := snapshotTree(t, root)
			ask := &noAsker{}
			o.WorkDir, o.Asker = root, ask
			scan, err := m.open(o).ScanInstructions(t.Context(), InstructionScanOptions{Fix: true, DryRun: name == "option"})
			if err != nil {
				t.Fatal(err)
			}
			if ask.q.Kind != "" || len(scan.Fixed) != len(oldText) {
				t.Fatalf("%s: question %+v, fixed %+v", name, ask.q, scan.Fixed)
			}
			for _, fix := range scan.Fixed {
				if fix.Backup != "" {
					t.Errorf("%s: a dry run plans a backup: %+v", name, fix)
				}
			}
			unchanged(t, m, root, before)
		}
	})

	t.Run("no fix asks nothing", func(t *testing.T) {
		t.Parallel()
		m, root := scanTree(t)
		before := snapshotTree(t, root)
		ask := &noAsker{}
		scan, err := m.open(Options{WorkDir: root, Asker: ask}).ScanInstructions(t.Context(), InstructionScanOptions{})
		if err != nil || ask.q.Kind != "" || len(scan.Fixed) != 0 {
			t.Fatalf("scan = %+v, %v, question %+v", scan.Fixed, err, ask.q)
		}
		unchanged(t, m, root, before)
	})

	t.Run("no terminal gives ErrNeedsAnswer", func(t *testing.T) {
		t.Parallel()
		m, root := scanTree(t)
		before := snapshotTree(t, root)
		if _, err := m.open(Options{WorkDir: root}).ScanInstructions(t.Context(), InstructionScanOptions{Fix: true}); !errors.Is(err, ErrNeedsAnswer) {
			t.Fatalf("err = %v, want ErrNeedsAnswer", err)
		}
		unchanged(t, m, root, before)
	})

	t.Run("no answer gives ErrCanceled", func(t *testing.T) {
		t.Parallel()
		m, root := scanTree(t)
		before := snapshotTree(t, root)
		ask := &noAsker{}
		if _, err := m.open(Options{WorkDir: root, Asker: ask}).ScanInstructions(t.Context(), InstructionScanOptions{Fix: true}); !errors.Is(err, ErrCanceled) {
			t.Fatalf("err = %v, want ErrCanceled", err)
		}
		if ask.q.Kind != AskApplyPlan {
			t.Fatalf("question = %+v", ask.q)
		}
		unchanged(t, m, root, before)
	})

	t.Run("read-only gives ErrReadOnly", func(t *testing.T) {
		t.Parallel()
		m, root := scanTree(t)
		before := snapshotTree(t, root)
		o := Options{WorkDir: root, ReadOnly: true, Asker: yesAsker{}}
		if _, err := m.open(o).ScanInstructions(t.Context(), InstructionScanOptions{Fix: true}); !errors.Is(err, ErrReadOnly) {
			t.Fatalf("err = %v, want ErrReadOnly", err)
		}
		unchanged(t, m, root, before)
		// A dry run works in the read-only mode.
		scan, err := m.open(o).ScanInstructions(t.Context(), InstructionScanOptions{Fix: true, DryRun: true})
		if err != nil || len(scan.Fixed) != len(oldText) {
			t.Fatalf("a dry run in the read-only mode = %+v, %v", scan.Fixed, err)
		}
		unchanged(t, m, root, before)
	})
}

// scanTree makes a folder tree below the user home with one instruction
// file in each state. The root is a hidden folder. It gives the machine
// and the root.
func scanTree(t *testing.T) (*fakeMachine, string) {
	t.Helper()
	m := newFakeMachine(t)
	root := filepath.Join(m.user, "src", ".config", "app")
	m.write(filepath.Join(root, "AGENTS.md"), "# Rules\n\nRule two\n")
	m.write(filepath.Join(root, "CLAUDE.md"), "@AGENTS.md\n")
	m.write(filepath.Join(root, "GEMINI.md"), "  @AGENTS.md \n\n")
	// Other text and a stub with no AGENTS.md next to it: both are alone.
	m.write(filepath.Join(root, "alone", "CLAUDE.md"), "# Mine\n")
	m.write(filepath.Join(root, "alone", "GEMINI.md"), "@AGENTS.md\n")
	// A copy of the AGENTS.md next to it, and other text next to it.
	m.write(filepath.Join(root, "copy", "AGENTS.md"), "# Same\n")
	m.write(filepath.Join(root, "copy", "CLAUDE.md"), "# Same\n")
	m.write(filepath.Join(root, "drift", "AGENTS.md"), "# Rules\nKeep\n")
	m.write(filepath.Join(root, "drift", "CLAUDE.md"), "@AGENTS.md\nKeep\nMine one\nMine two\n")
	m.write(filepath.Join(root, "drift", "GEMINI.md"), "# Gemini\n")
	// A stub in a nested folder.
	m.write(filepath.Join(root, "nested", "deep", "pkg", "AGENTS.md"), "# Pkg\n")
	m.write(filepath.Join(root, "nested", "deep", "pkg", "CLAUDE.md"), "@AGENTS.md\n")
	// Files in folders that the walk skips.
	for _, dir := range []string{".git", ".github", filepath.Join("node_modules", "pkg"), filepath.Join("vendor", "lib")} {
		m.write(filepath.Join(root, dir, "AGENTS.md"), "# Skipped\n")
		m.write(filepath.Join(root, dir, "CLAUDE.md"), "# Skipped text\n")
	}
	if runtime.GOOS == "windows" {
		return m, root
	}
	// Links: to the AGENTS.md next to it, to another file, and to no file.
	// A link to an AGENTS.md that is not there is alone.
	m.write(filepath.Join(root, "linked", "AGENTS.md"), "# Linked\n")
	m.symlink("AGENTS.md", filepath.Join(root, "linked", "CLAUDE.md"))
	m.symlink("."+string(filepath.Separator)+"AGENTS.md", filepath.Join(root, "linked", "GEMINI.md"))
	m.symlink("AGENTS.md", filepath.Join(root, "orphan", "CLAUDE.md"))
	m.write(filepath.Join(root, "README.md"), "# Read me\n")
	m.write(filepath.Join(root, "other", "AGENTS.md"), "# Other\n")
	m.symlink(".."+string(filepath.Separator)+"README.md", filepath.Join(root, "other", "CLAUDE.md"))
	m.write(filepath.Join(root, "dangling", "AGENTS.md"), "# Dangling\n")
	m.symlink(".."+string(filepath.Separator)+"nope.md", filepath.Join(root, "dangling", "CLAUDE.md"))
	m.symlink("AGENTS.md", filepath.Join(root, "dangling", "GEMINI.md"))
	// A folder link. The walk does not follow it.
	m.symlink(filepath.Join("nested", "deep"), filepath.Join(root, "linked-folder"))
	return m, root
}

// scanRow gives the file of the scan at path, or an empty file.
func scanRow(scan InstructionScan, path string) RepoInstructionFile {
	for _, f := range scan.Files {
		if f.Path == path {
			return f
		}
	}
	return RepoInstructionFile{}
}
