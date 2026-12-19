package cli

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	toolbed "github.com/trebi-ai/agent-toolbed"
	"github.com/trebi-ai/agent-toolbed/harness"
)

// stampPattern is the time stamp of a backup folder.
var stampPattern = regexp.MustCompile(`\d{8}-\d{6}`)

func TestInstructionsText(t *testing.T) {
	t.Parallel()
	m := instructionsMachine(t)
	code, out, errOut := m.run("instructions")
	if code != 0 || errOut != "" {
		t.Fatalf("instructions: code %d, stdout %q, stderr %q", code, out, errOut)
	}
	golden(t, filepath.Join("testdata", "instructions.txt"), []byte(out), *updateContract)
	for _, want := range []string{"source: own\n", "HARNESS", "linked", "missing", "same", "differs", "unsupported"} {
		if !strings.Contains(out, want) {
			t.Errorf("instructions has no %q:\n%s", want, out)
		}
	}
}

func TestInstructionsJSON(t *testing.T) {
	t.Parallel()
	m := instructionsMachine(t)
	code, out, errOut := m.run("instructions", "--json")
	if code != 0 || errOut != "" {
		t.Fatalf("instructions --json: code %d, %s", code, errOut)
	}
	golden(t, filepath.Join("testdata", "instructions.json"), []byte(out), *updateContract)

	// With no entry, no row is a target.
	m2 := newMachine(t)
	code, out, errOut = m2.run("instructions", "--json")
	if code != 0 || !strings.Contains(out, `"notes": [
    "not managed"
  ]`) || strings.Contains(out, `"target": true`) {
		t.Fatalf("instructions --json with no entry: code %d, %s %s", code, out, errOut)
	}
}

func TestInstructionsDiffText(t *testing.T) {
	t.Parallel()
	m := instructionsMachine(t)
	code, out, errOut := m.run("instructions", "diff")
	if code != 0 || errOut != "" {
		t.Fatalf("instructions diff: code %d, %s", code, errOut)
	}
	golden(t, filepath.Join("testdata", "instructions-diff.golden"), []byte(out), *updateContract)
	if code, out, errOut = m.run("instructions", "diff", "claude"); code != 0 || out != "no file differs\n" || errOut != "" {
		t.Fatalf("instructions diff claude: code %d, %q %q", code, out, errOut)
	}
	if code, out, errOut = m.run("instructions", "diff", "omp", "--json"); code != 0 ||
		!strings.Contains(out, `"harness": "omp"`) || !strings.Contains(out, `"state": "differs"`) ||
		!strings.Contains(out, `"before": "IyBSdWxlcwo="`) || !strings.Contains(out, `"after": "IyBPdGhlcgo="`) {
		t.Fatalf("instructions diff omp --json: code %d, %s %s", code, out, errOut)
	}
	if code, _, errOut = m.run("instructions", "diff", "nope"); code != ExitUsage || !strings.Contains(errOut, "unknown harness") {
		t.Fatalf("instructions diff nope: code %d, %q; want exit 2", code, errOut)
	}
	if code, _, errOut = m.run("instructions", "diff", "claude", "codex"); code != ExitUsage {
		t.Fatalf("instructions diff with two harnesses: code %d, %q; want exit 2", code, errOut)
	}
	m2 := newMachine(t)
	if code, _, errOut = m2.run("instructions", "diff"); code != ExitError || !strings.Contains(errOut, "not found") {
		t.Fatalf("instructions diff with no copy: code %d, %q; want exit 1", code, errOut)
	}
}

func TestInstructionsImportDryRun(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	user := m.env["HOME"]
	writeTestFile(t, filepath.Join(user, ".claude", "CLAUDE.md"), "# Claude\n")
	mkdirTest(t, filepath.Join(user, ".codex"))
	before := cliTree(t, m.root)
	code, out, errOut := m.run("instructions", "import", "claude", "--dry-run")
	want := "instructions: would adopt ~/.claude/CLAUDE.md as the one copy\n" +
		"--- toolbed.yaml\n+++ toolbed.yaml\n@@ -1,2 +1,3 @@\n version: 1\n+instructions: own\n tools:\n" +
		"instructions: claude: replace ~/.claude/CLAUDE.md\ninstructions: codex: link ~/.codex/AGENTS.md\n" +
		"dry run: nothing written\n"
	if code != 0 || out != want || errOut != "" {
		t.Fatalf("instructions import --dry-run: code %d, stdout\n%s\nstderr %q\nwant\n%s", code, out, errOut, want)
	}
	if after := cliTree(t, m.root); !equalTrees(before, after) {
		t.Fatalf("a dry run changed files:\n%v\nvs\n%v", before, after)
	}
	for _, p := range []string{filepath.Join(m.root, "home", "instructions"), filepath.Join(m.root, "home", "backups"), filepath.Join(user, ".codex", "AGENTS.md")} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatalf("a dry run made %s: %v", p, err)
		}
	}
}

func TestInstructionsImport(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	user := m.env["HOME"]
	claude := filepath.Join(user, ".claude", "CLAUDE.md")
	writeTestFile(t, claude, "# Claude\n")
	mkdirTest(t, filepath.Join(user, ".codex"))
	// With no terminal and no --yes, nothing is written.
	if code, _, errOut := m.run("instructions", "import", "claude"); code != ExitUsage || !strings.Contains(errOut, "--yes") {
		t.Fatalf("instructions import with no terminal: code %d, %q; want exit 2", code, errOut)
	}
	if _, err := os.Lstat(filepath.Join(m.root, "home", "instructions")); !os.IsNotExist(err) {
		t.Fatalf("an import with no answer wrote the copy: %v", err)
	}
	code, out, errOut := m.run("instructions", "import", "claude", "--yes")
	out = stampPattern.ReplaceAllString(out, "<stamp>")
	want := "instructions: adopted ~/.claude/CLAUDE.md as the one copy\n" +
		"copy: $TMP/home/instructions/AGENTS.md\n" +
		"config: + instructions: own\n" +
		"instructions: claude: replace ~/.claude/CLAUDE.md\ninstructions: codex: link ~/.codex/AGENTS.md\n"
	if code != 0 || out != want || errOut != "" {
		t.Fatalf("instructions import: code %d, stdout\n%s\nstderr %q\nwant\n%s", code, out, errOut, want)
	}
	for _, p := range []string{claude, filepath.Join(user, ".codex", "AGENTS.md")} {
		if st, err := os.Lstat(p); err != nil || st.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("%s is not a link: %v, %v", p, st, err)
		}
	}
	if got := readTestFile(t, filepath.Join(m.root, "home", "instructions", "AGENTS.md")); got != "# Claude\n" {
		t.Fatalf("the one copy = %q", got)
	}
	if got := readTestFile(t, filepath.Join(m.root, "home", "toolbed.yaml")); got != "version: 1\ninstructions: own\ntools:\n" {
		t.Fatalf("config =\n%s", got)
	}
	// A second import changes no config and keeps the links. Its backup
	// holds the old copy.
	code, out, errOut = m.run("instructions", "import", "claude", "--yes", "--json")
	if code != 0 || strings.Contains(out, `"config"`) || strings.Count(out, `"action": "keep"`) != 2 ||
		!strings.Contains(out, `"backup": "$TMP/home/backups/`) {
		t.Fatalf("second import: code %d, %s %s", code, out, errOut)
	}
	// Usage errors and a source that is not own.
	if code, _, errOut = m.run("instructions", "import", "nope"); code != ExitUsage || !strings.Contains(errOut, "unknown harness") {
		t.Fatalf("instructions import nope: code %d, %q; want exit 2", code, errOut)
	}
	if code, _, errOut = m.run("instructions", "import", "cursor", "--yes"); code != ExitError || !strings.Contains(errOut, "no global instruction file") {
		t.Fatalf("instructions import cursor: code %d, %q; want exit 1", code, errOut)
	}
}

func TestInstructionsImportReadOnly(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	user := m.env["HOME"]
	writeTestFile(t, filepath.Join(user, ".claude", "CLAUDE.md"), "# Claude\n")
	m.env["TOOLBED_READ_ONLY"] = "1"
	if code, _, errOut := m.run("instructions", "import", "claude", "--yes"); code != ExitError ||
		!strings.Contains(errOut, toolbed.ErrReadOnly.Error()) {
		t.Fatalf("instructions import in the read-only mode: code %d, %q; want exit 1 and %q", code, errOut, toolbed.ErrReadOnly)
	}
	if code, _, errOut := m.run("instructions", "set", "own"); code != ExitError || !strings.Contains(errOut, toolbed.ErrReadOnly.Error()) {
		t.Fatalf("instructions set in the read-only mode: code %d, %q; want exit 1 and %q", code, errOut, toolbed.ErrReadOnly)
	}
	if _, err := os.Lstat(filepath.Join(m.root, "home", "instructions")); !os.IsNotExist(err) {
		t.Fatalf("the read-only mode wrote the copy: %v", err)
	}
	// A dry run works in the read-only mode.
	if code, out, errOut := m.run("instructions", "import", "claude", "--dry-run"); code != 0 || !strings.Contains(out, "would adopt") {
		t.Fatalf("instructions import --dry-run in the read-only mode: code %d, %s %s", code, out, errOut)
	}
}

func TestInstructionsSetDryRun(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	user := m.env["HOME"]
	home := filepath.Join(m.root, "home")
	mkdirTest(t, filepath.Join(user, ".claude"))
	writeTestFile(t, filepath.Join(home, "instructions", "AGENTS.md"), "# Rules\n")
	before := cliTree(t, m.root)
	code, out, errOut := m.run("instructions", "set", "own", "--harness", "claude", "--dry-run")
	want := "--- toolbed.yaml\n+++ toolbed.yaml\n@@ -1,2 +1,3 @@\n version: 1\n" +
		"+instructions: {from: own, harnesses: [claude]}\n tools:\n" +
		"instructions: claude: link ~/.claude/CLAUDE.md\ndry run: nothing written\n"
	if code != 0 || out != want || errOut != "" {
		t.Fatalf("instructions set --dry-run: code %d, stdout\n%s\nstderr %q\nwant\n%s", code, out, errOut, want)
	}
	if after := cliTree(t, m.root); !equalTrees(before, after) {
		t.Fatalf("a dry run changed files:\n%v\nvs\n%v", before, after)
	}
	if _, err := os.Lstat(filepath.Join(user, ".claude", "CLAUDE.md")); !os.IsNotExist(err) {
		t.Fatalf("a dry run made a link: %v", err)
	}
	code, out, errOut = m.run("instructions", "set", "own", "--harness", "claude", "--dry-run", "--json")
	if code != 0 || errOut != "" {
		t.Fatalf("instructions set --dry-run --json: code %d, %s", code, errOut)
	}
	golden(t, filepath.Join("testdata", "instructions-set.json"), []byte(out), *updateContract)
}

func TestInstructionsSet(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	user := m.env["HOME"]
	home := filepath.Join(m.root, "home")
	mkdirTest(t, filepath.Join(user, ".claude"))
	mkdirTest(t, filepath.Join(user, ".codex"))
	writeTestFile(t, filepath.Join(home, "instructions", "AGENTS.md"), "# Rules\n")
	code, out, errOut := m.run("instructions", "set", "own", "--harness", "claude", "--harness", "codex")
	want := "config: + instructions: {from: own, harnesses: [claude, codex]}\n" +
		"instructions: claude: link ~/.claude/CLAUDE.md\ninstructions: codex: link ~/.codex/AGENTS.md\n"
	if code != 0 || out != want || errOut != "" {
		t.Fatalf("instructions set: code %d, stdout\n%s\nstderr %q\nwant\n%s", code, out, errOut, want)
	}
	if got := readTestFile(t, filepath.Join(home, "toolbed.yaml")); got != "version: 1\ninstructions: {from: own, harnesses: [claude, codex]}\ntools:\n" {
		t.Fatalf("config =\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(home, "backups")); !os.IsNotExist(err) {
		t.Fatalf("a set with no file to back up made a backup: %v", err)
	}
	// The same set again changes nothing.
	if code, out, errOut = m.run("instructions", "set", "own", "--harness", "claude", "--harness", "codex"); code != 0 || out != "instructions: no change\n" || errOut != "" {
		t.Fatalf("a second set: code %d, %q %q", code, out, errOut)
	}
	// Off removes the entry, and each link becomes a plain file.
	code, out, errOut = m.run("instructions", "set", "--off")
	out = stampPattern.ReplaceAllString(out, "<stamp>")
	want = "config: - instructions: {from: own, harnesses: [claude, codex]}\n" +
		"backup: $TMP/home/backups/<stamp>/instructions\n" +
		"instructions: claude: release ~/.claude/CLAUDE.md\ninstructions: codex: release ~/.codex/AGENTS.md\n"
	if code != 0 || out != want || errOut != "" {
		t.Fatalf("instructions set --off: code %d, stdout\n%s\nstderr %q\nwant\n%s", code, out, errOut, want)
	}
	for _, p := range []string{filepath.Join(user, ".claude", "CLAUDE.md"), filepath.Join(user, ".codex", "AGENTS.md")} {
		if st, err := os.Lstat(p); err != nil || st.Mode()&os.ModeSymlink != 0 || readTestFile(t, p) != "# Rules\n" {
			t.Fatalf("%s after --off: %v, %v", p, st, err)
		}
	}
	if got := readTestFile(t, filepath.Join(home, "toolbed.yaml")); got != "version: 1\ntools:\n" {
		t.Fatalf("config =\n%s", got)
	}
}

func TestInstructionsSetUsage(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"instructions", "set"}, "one source"},
		{[]string{"instructions", "set", "set:x"}, "use own"},
		{[]string{"instructions", "set", "local:rel"}, "a local path starts with"},
		{[]string{"instructions", "set", "own", "--harness", "nope"}, "unknown harness"},
		{[]string{"instructions", "set", "own", "--off"}, "--off takes no source"},
		{[]string{"instructions", "set", "--off", "--harness", "claude"}, "--off takes no source"},
		{[]string{"instructions", "set", "own", "local:~/d/AGENTS.md"}, "one source"},
		{[]string{"instructions", "import"}, "one harness"},
		{[]string{"instructions", "import", "claude", "codex"}, "one harness"},
		{[]string{"instructions", "diff", "claude", "codex"}, "at most one harness"},
		{[]string{"instructions", "diff", "nope"}, "unknown harness"},
		{[]string{"instructions", "nope"}, "no arguments"},
	}
	for _, tt := range tests {
		code, out, errOut := m.run(tt.args...)
		if code != ExitUsage || !strings.Contains(errOut, tt.want) {
			t.Errorf("%v: code %d, stdout %q, stderr %q; want exit 2 and %q", tt.args, code, out, errOut, tt.want)
		}
	}
	if _, err := os.Stat(filepath.Join(m.root, "home", "toolbed.yaml")); !os.IsNotExist(err) {
		t.Fatalf("a usage error wrote the config: %v", err)
	}
}

func TestSyncInstructionsLines(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	home := filepath.Join(m.root, "home")
	user := m.env["HOME"]
	writeTestFile(t, filepath.Join(home, "toolbed.yaml"), "version: 1\ninstructions: own\ntools:\n")
	writeTestFile(t, filepath.Join(home, "instructions", "AGENTS.md"), "# Rules\n")
	for _, dir := range []string{".claude", ".codex", ".omp/agent"} {
		mkdirTest(t, filepath.Join(user, dir))
	}
	writeTestFile(t, filepath.Join(user, ".grok", "AGENTS.md"), "# Mine\n")
	code, out, errOut := m.run("sync")
	want := "instructions: claude: link ~/.claude/CLAUDE.md\ninstructions: codex: link ~/.codex/AGENTS.md\n" +
		"instructions: omp: link ~/.omp/agent/AGENTS.md\n! instructions: grok: leave ~/.grok/AGENTS.md\n" +
		"! ~/.grok/AGENTS.md has other text than the one copy; run `toolbed instructions diff grok` to see it\n"
	if code != 0 || errOut != "" || !strings.HasPrefix(out, want) {
		t.Fatalf("sync: code %d, stdout\n%s\nstderr %q\nwant a start with\n%s", code, out, errOut, want)
	}
	// A second sync keeps each link. The file with other text is a note
	// again.
	keep := "! instructions: grok: leave ~/.grok/AGENTS.md\n" +
		"! ~/.grok/AGENTS.md has other text than the one copy; run `toolbed instructions diff grok` to see it\n"
	if code, out, errOut = m.run("sync"); code != 0 || out != keep || errOut != "" {
		t.Fatalf("second sync: code %d, stdout\n%s\nstderr %q\nwant\n%s", code, out, errOut, keep)
	}
}

func TestInstructionsScan(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	root := filepath.Join(m.root, "src")
	writeTestFile(t, filepath.Join(root, "AGENTS.md"), "# Rules\n")
	writeTestFile(t, filepath.Join(root, "CLAUDE.md"), "@AGENTS.md\n")
	writeTestFile(t, filepath.Join(root, "web", "AGENTS.md"), "# Web\nKeep\n")
	writeTestFile(t, filepath.Join(root, "web", "CLAUDE.md"), "@AGENTS.md\nKeep\nMine\n")
	writeTestFile(t, filepath.Join(root, "docs", "GEMINI.md"), "@AGENTS.md\n")
	writeTestFile(t, filepath.Join(root, "node_modules", "pkg", "CLAUDE.md"), "# Skipped\n")

	// The scan reads and writes nothing, and it names the command that fixes.
	code, out, errOut := m.run("instructions", "scan", root)
	want := "stub     CLAUDE.md\n" +
		"alone    docs/GEMINI.md  (no AGENTS.md next to it)\n" +
		"differs  web/CLAUDE.md  (+1 line not in AGENTS.md)\n" +
		"Run: toolbed instructions scan --fix\n"
	if code != 0 || out != want || errOut != "" {
		t.Fatalf("instructions scan: code %d, stdout\n%s\nstderr %q\nwant\n%s", code, out, errOut, want)
	}
	golden(t, filepath.Join("testdata", "instructions-scan.txt"), []byte(out), *updateContract)
	if code, out, errOut = m.run("instructions", "scan", root, "--json"); code != 0 || errOut != "" ||
		!strings.Contains(out, `"path": "web/CLAUDE.md"`) || !strings.Contains(out, `"state": "differs"`) || !strings.Contains(out, `"extra": 1`) {
		t.Fatalf("instructions scan --json: code %d, %s %s", code, out, errOut)
	}
	// With no root, the scan reads the work folder.
	if code, _, errOut = m.run("instructions", "scan"); code != 0 || errOut != "" {
		t.Fatalf("instructions scan with no root: code %d, %s", code, errOut)
	}
	if code, _, errOut = m.run("instructions", "scan", filepath.Join(root, "nope")); code != ExitUsage || !strings.Contains(errOut, "not found") {
		t.Fatalf("instructions scan with a root that is not a folder: code %d, %q; want exit 2", code, errOut)
	}

	drift := filepath.Join(root, "web", "CLAUDE.md")
	fixed := "fixed    $TMP/src/web/CLAUDE.md\n"
	// A dry run lists the fix and writes nothing.
	before := cliTree(t, m.root)
	code, out, errOut = m.run("instructions", "scan", root, "--fix", "--dry-run")
	if code != 0 || !strings.HasSuffix(out, fixed+"dry run: nothing written\n") || strings.Contains(out, "Run:") || errOut != "" {
		t.Fatalf("instructions scan --fix --dry-run: code %d, stdout\n%s\nstderr %q", code, out, errOut)
	}
	if after := cliTree(t, m.root); !equalTrees(before, after) {
		t.Fatal("a dry run changed files")
	}
	// With no terminal and no --yes, nothing is written.
	if code, _, errOut = m.run("instructions", "scan", root, "--fix"); code != ExitUsage || !strings.Contains(errOut, "--yes") {
		t.Fatalf("instructions scan --fix with no terminal: code %d, %q; want exit 2", code, errOut)
	}
	if got := readTestFile(t, drift); got != "@AGENTS.md\nKeep\nMine\n" {
		t.Fatalf("a fix with no answer wrote the file: %q", got)
	}
	m.env["TOOLBED_READ_ONLY"] = "1"
	if code, _, errOut = m.run("instructions", "scan", root, "--fix", "--yes"); code != ExitError ||
		!strings.Contains(errOut, toolbed.ErrReadOnly.Error()) {
		t.Fatalf("instructions scan --fix in the read-only mode: code %d, %q; want exit 1 and %q", code, errOut, toolbed.ErrReadOnly)
	}
	delete(m.env, "TOOLBED_READ_ONLY")
	// With --yes, the file with other text becomes the stub, and the old
	// text is in a backup. The other files do not change.
	code, out, errOut = m.run("instructions", "scan", root, "--fix", "--yes")
	if code != 0 || !strings.Contains(out, fixed) || strings.Contains(out, "Run:") || errOut != "" {
		t.Fatalf("instructions scan --fix --yes: code %d, stdout\n%s\nstderr %q", code, out, errOut)
	}
	if got := readTestFile(t, drift); got != "@AGENTS.md\n" {
		t.Fatalf("the fixed file = %q", got)
	}
	if got := readTestFile(t, filepath.Join(root, "docs", "GEMINI.md")); got != "@AGENTS.md\n" {
		t.Fatalf("an alone file changed: %q", got)
	}
	// The file is below no user home, so its backup is below root/.
	var backups []string
	backupRoot := filepath.Join(m.root, "home", "backups")
	if err := filepath.WalkDir(backupRoot, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() == "CLAUDE.md" {
			backups = append(backups, p)
		}
		return err
	}); err != nil || len(backups) != 1 {
		t.Fatalf("backups of the fix = %v, %v", backups, err)
	}
	if got := readTestFile(t, backups[0]); got != "@AGENTS.md\nKeep\nMine\n" {
		t.Fatalf("the backup of the fix = %q", got)
	}
	// A second scan finds no file with other text, so it names no command.
	if code, out, errOut = m.run("instructions", "scan", root); code != 0 || strings.Contains(out, "Run:") || errOut != "" {
		t.Fatalf("second scan: code %d, stdout\n%s\nstderr %q", code, out, errOut)
	}
}

// instructionsMachine has the one copy, an own entry for claude, codex and
// grok, and one harness file in each state.
func instructionsMachine(t *testing.T) *machine {
	t.Helper()
	m := newMachine(t)
	home := filepath.Join(m.root, "home")
	user := m.env["HOME"]
	writeTestFile(t, filepath.Join(home, "toolbed.yaml"),
		"version: 1\ninstructions:\n  from: own\n  harnesses: [claude, codex, grok]\ntools:\n")
	copyPath := filepath.Join(home, "instructions", "AGENTS.md")
	writeTestFile(t, copyPath, "# Rules\n")
	// Claude has a link to the copy, with a record.
	claude := filepath.Join(user, ".claude", "CLAUDE.md")
	mkdirTest(t, filepath.Join(user, ".claude"))
	if err := os.Symlink(copyPath, claude); err != nil {
		t.Fatal(err)
	}
	placed, err := harness.LoadPlaced(filepath.Join(home, "cache", "placed.json"))
	if err != nil {
		t.Fatal(err)
	}
	placed.SetInstruction(harness.PlacedInstruction{Harness: harness.Claude, Link: claude, Target: copyPath})
	if err := placed.Save(); err != nil {
		t.Fatal(err)
	}
	// Codex has no file, OMP has other text, Grok has the same text, and
	// Cursor has no global instruction file.
	mkdirTest(t, filepath.Join(user, ".codex"))
	writeTestFile(t, filepath.Join(user, ".omp", "agent", "AGENTS.md"), "# Other\n")
	writeTestFile(t, filepath.Join(user, ".grok", "AGENTS.md"), "# Rules\n")
	mkdirTest(t, filepath.Join(user, ".cursor"))
	return m
}

// cliTree gives each file below root with its text, and each link with its
// target.
func cliTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			out[p] = "-> " + target
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[p] = string(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func equalTrees(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
