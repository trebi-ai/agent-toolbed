package toolbed

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/trebi-ai/agent-toolbed/internal/fileedit"
)

// RepoInstructionState is the state of one instruction file of a
// repository: CLAUDE.md or GEMINI.md.
type RepoInstructionState string

// RepoInstructionFile is one CLAUDE.md or GEMINI.md that a scan found.
// Path is below Root. Extra counts the text lines of the file that the
// AGENTS.md next to it does not have: the text that a fix drops.
type RepoInstructionFile struct {
	Path  string               `json:"path"`
	Name  string               `json:"name"`
	State RepoInstructionState `json:"state"`
	Extra int                  `json:"extra,omitempty"`
}

// InstructionFix is one file that a fix replaced with the stub. Backup is
// the copy of the old file below the backups of the home. It is empty in
// a dry run, and when the old file was a link with no target.
type InstructionFix struct {
	Path   string `json:"path"`
	Backup string `json:"backup"`
}

// InstructionScanOptions configures ScanInstructions.
type InstructionScanOptions struct {
	// Root is the first folder of the walk. Empty is the work folder.
	Root string
	// Fix replaces each file that differs with the stub, after a question.
	Fix bool
	// DryRun lists the fixes and writes nothing.
	DryRun bool
}

// InstructionScan is the result of ScanInstructions. Root is the absolute
// clean path of the root. Files holds each instruction file in the order
// of the walk. Fixed holds each file that a fix changed.
type InstructionScan struct {
	Root  string                `json:"root"`
	Files []RepoInstructionFile `json:"files"`
	Fixed []InstructionFix      `json:"fixed,omitempty"`
}

// instructionWalker walks one folder tree and classifies each instruction
// file. root is the path that the caller gave, and real is the same folder
// with each link resolved.
type instructionWalker struct {
	root  string
	real  string
	files []RepoInstructionFile
}

// The states of a repository instruction file.
const (
	// RepoInstructionStub: the file holds @AGENTS.md and no other text.
	RepoInstructionStub RepoInstructionState = "stub"
	// RepoInstructionLinked: the file is a link to the AGENTS.md next to it.
	RepoInstructionLinked RepoInstructionState = "linked"
	// RepoInstructionDiffers: the file has other text, and an AGENTS.md is next to it.
	RepoInstructionDiffers RepoInstructionState = "differs"
	// RepoInstructionAlone: no AGENTS.md is next to the file.
	RepoInstructionAlone RepoInstructionState = "alone"
)

// The instruction files of a repository, and the stub.
const (
	repoClaudeFile = "CLAUDE.md"
	repoGeminiFile = "GEMINI.md"
	repoAgentsFile = "AGENTS.md"
	// repoStub is the one line of a stub file.
	repoStub = "@AGENTS.md"
)

// RepoInstructionStates gives each state, in a fixed order.
func RepoInstructionStates() []RepoInstructionState {
	return []RepoInstructionState{RepoInstructionStub, RepoInstructionLinked, RepoInstructionDiffers, RepoInstructionAlone}
}

// ScanInstructions walks Root, or the work folder when Root is empty, and
// gives the state of each CLAUDE.md and GEMINI.md. The walk skips .git,
// node_modules, vendor, each hidden folder below Root, and each folder
// link. A file with no AGENTS.md next to it is alone, also when it holds
// the stub. A file with the text @AGENTS.md is a stub. A link is linked
// only when its target is the AGENTS.md of the same folder. A file with
// other text and an AGENTS.md next to it differs. With Fix, it asks once
// and replaces each file that differs with the stub. It backs up each old
// file. It never changes a stub, a linked file, or an alone file. A dry
// run lists the fixes and writes nothing. Without Fix, it asks nothing
// and writes nothing.
func (b *Bed) ScanInstructions(ctx context.Context, o InstructionScanOptions) (InstructionScan, error) {
	dry := o.DryRun || b.dryRun
	if o.Fix && !dry {
		if err := b.writable(); err != nil {
			return InstructionScan{}, err
		}
	}
	w, err := newInstructionWalker(cmp.Or(o.Root, b.workDir))
	if err != nil {
		return InstructionScan{}, err
	}
	if err := w.walk(ctx); err != nil {
		return InstructionScan{}, err
	}
	scan := InstructionScan{Root: w.root, Files: w.files}
	if !o.Fix {
		return scan, nil
	}
	return scan, b.fixInstructions(ctx, &scan, dry)
}

// fixInstructions asks, then replaces each file that differs with the stub
// through the file editor, so each old file gets a backup. A dry run asks
// nothing, lists the fixes, and writes nothing.
func (b *Bed) fixInstructions(ctx context.Context, scan *InstructionScan, dry bool) error {
	var differs []RepoInstructionFile
	for _, f := range scan.Files {
		if f.State == RepoInstructionDiffers {
			differs = append(differs, f)
		}
	}
	if len(differs) == 0 {
		return nil
	}
	if !dry {
		ok, err := b.confirm(ctx, b.repoInstructionQuestion(scan.Root, differs))
		if err != nil {
			return err
		}
		if !ok {
			return ErrCanceled
		}
	}
	editor := fileedit.NewEditor(b.home.Backups(), b.env.Home, nil)
	if dry {
		editor = editor.DryRun()
	}
	for _, f := range differs {
		p := filepath.Join(scan.Root, filepath.FromSlash(f.Path))
		ed, err := editor.Put(p, []byte(repoStub+"\n"))
		scan.Fixed = append(scan.Fixed, InstructionFix{Path: p, Backup: ed.Backup})
		if err != nil {
			return fmt.Errorf("instructions: %w", err)
		}
	}
	return nil
}

// repoInstructionQuestion is the question before a fix: one detail line
// for each file that differs.
func (b *Bed) repoInstructionQuestion(root string, files []RepoInstructionFile) Question {
	detail := make([]string, len(files))
	for i, f := range files {
		noun := "lines"
		if f.Extra == 1 {
			noun = "line"
		}
		detail[i] = fmt.Sprintf("%s  (+%d %s not in AGENTS.md)", f.Path, f.Extra, noun)
	}
	noun := "files"
	if len(files) == 1 {
		noun = "file"
	}
	return Question{Kind: AskApplyPlan, Subject: "instructions",
		Text:   fmt.Sprintf("Replace %d %s below %s with %s?", len(files), noun, b.tilde(root), repoStub),
		Detail: detail}
}

// newInstructionWalker gives the walker of root. An empty root is an
// error: the scan does not guess a folder. A root that is a link walks
// its target.
func newInstructionWalker(root string) (*instructionWalker, error) {
	if root == "" {
		return nil, fmt.Errorf("%w: no root for the instructions scan; set InstructionScanOptions.Root or the work folder", ErrInvalid)
	}
	root = absPath(root)
	real, err := filepath.EvalSymlinks(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s is not a folder", ErrNotFound, root)
	}
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w", root, err)
	}
	if st, err := os.Stat(real); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("%w: %s is not a folder", ErrNotFound, root)
	}
	return &instructionWalker{root: root, real: real, files: []RepoInstructionFile{}}, nil
}

// walk visits each entry below the root. The root can be a hidden folder.
// WalkDir does not follow a folder link.
func (w *instructionWalker) walk(ctx context.Context) error {
	return filepath.WalkDir(w.real, func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return fmt.Errorf("scan %s: %w", p, err)
		case p != w.real && d.IsDir() && repoSkipDir(d.Name()):
			return fs.SkipDir
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name := d.Name(); name == repoClaudeFile || name == repoGeminiFile {
			rel, err := filepath.Rel(w.real, p)
			if err != nil {
				return err
			}
			w.files = append(w.files, w.classify(p, filepath.ToSlash(rel), d.Type()&os.ModeSymlink != 0))
		}
		return nil
	})
}

// classify gives the state of one instruction file at p, which is rel
// below the root. A file with no AGENTS.md next to it is alone, also when
// it holds the stub. A file link is read as a file. Extra counts the lines
// that the AGENTS.md next to it does not have.
func (w *instructionWalker) classify(p, rel string, link bool) RepoInstructionFile {
	f := RepoInstructionFile{Path: rel, Name: filepath.Base(p)}
	agents := filepath.Join(filepath.Dir(p), repoAgentsFile)
	rules, err := os.ReadFile(agents)
	if err != nil {
		f.State = RepoInstructionAlone // no AGENTS.md next to it
		return f
	}
	data, err := os.ReadFile(p)
	if err == nil && strings.TrimSpace(string(data)) == repoStub {
		f.State = RepoInstructionStub
		return f
	}
	if link && linksTo(p, agents) {
		f.State = RepoInstructionLinked
		return f
	}
	f.State, f.Extra = RepoInstructionDiffers, extraLines(data, rules)
	return f
}

// linksTo gives true when the link at p and the file target are the same
// file, through each link. A link with no target gives false.
func linksTo(p, target string) bool {
	link, err := os.Stat(p)
	if err != nil {
		return false
	}
	real, err := os.Stat(target)
	return err == nil && os.SameFile(link, real)
}

// repoSkipDir gives true for a folder that the walk does not enter: a
// hidden folder such as .git, node_modules, and vendor.
func repoSkipDir(name string) bool {
	return strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor"
}

// extraLines counts the text lines of data that rules does not have. A
// blank line and the line of the stub are no text that a fix drops.
func extraLines(data, rules []byte) int {
	has := map[string]bool{}
	for line := range strings.Lines(string(rules)) {
		has[strings.TrimRight(line, "\r\n")] = true
	}
	n := 0
	for line := range strings.Lines(string(data)) {
		line = strings.TrimRight(line, "\r\n")
		if strings.TrimSpace(line) != "" && strings.TrimSpace(line) != repoStub && !has[line] {
			n++
		}
	}
	return n
}
