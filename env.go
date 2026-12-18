package toolbed

import (
	"cmp"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/trebi-ai/agent-toolbed/harness"
)

// EnvOptions configures Env.
type EnvOptions struct {
	Shell  harness.Shell
	Strict bool
	Needs  string
	Claude bool
}

// noticeTimeout limits the version notices at shell start.
const noticeTimeout = 2 * time.Second

// Env gives the text of `toolbed env`: with Claude, the export line only;
// else the view of a needs file as the bin folder, the notices, and the
// shell text. An empty Shell is the shell of $SHELL, else pwsh on Windows,
// else bash.
func (b *Bed) Env(ctx context.Context, o EnvOptions) (string, error) {
	if o.Claude {
		return harness.EnvLine(b.home.Bin()) + "\n", nil
	}
	sh := o.Shell
	if sh == "" {
		sh = b.defaultShell()
	}
	bin := b.home.Bin()
	if o.Needs != "" {
		rf, err := LoadRepoFile(o.Needs)
		if err != nil {
			return "", err
		}
		if bin, err = b.viewFor(ctx, rf.Needs); err != nil {
			return "", err
		}
	}
	var notices []string
	if !o.Strict {
		notices = b.noticeLines(ctx)
	}
	return sh.Env(harness.EnvOptions{Bin: bin, Self: b.self, Hint: !o.Strict, Notices: notices, Strict: o.Strict, System: b.SystemPath()}), nil
}

// defaultShell gives the shell of $SHELL, else pwsh on Windows, else bash.
func (b *Bed) defaultShell() harness.Shell {
	get := b.env.Getenv
	if get != nil {
		if sh, ok := harness.ShellFromEnv(get("SHELL")); ok {
			return sh
		}
	}
	if b.platform.OS() == "windows" {
		return harness.Pwsh
	}
	return harness.Bash
}

// noticeLines gives the text of each new version mismatch. A slow or
// failed check gives none, so a shell start never waits long.
func (b *Bed) noticeLines(ctx context.Context) []string {
	ctx, cancel := context.WithTimeout(ctx, noticeTimeout)
	defer cancel()
	ns, err := b.Notices(ctx, NoticeOptions{Once: true})
	if err != nil {
		return nil
	}
	out := make([]string, len(ns))
	for i, n := range ns {
		out[i] = n.Text
	}
	return out
}

// viewFor gives the view of the tools of a needs file.
func (b *Bed) viewFor(ctx context.Context, names []string) (string, error) {
	return b.viewNamed(ctx, names)
}

// ExecOptions configures ExecPlan.
type ExecOptions struct {
	Strict bool
	Needs  string
}

// ExecPlan is the PATH for an exec and the program file. It does not run
// the program: the caller runs it.
type ExecPlan struct {
	Program string   `json:"program"`
	Argv    []string `json:"argv"`
	Env     []string `json:"env"`
}

// ErrCommandNotFound means that a command is not on PATH. The CLI maps it
// to exit code 127.
var ErrCommandNotFound = errors.New("toolbed: command not found on PATH")

// ExecPlan gives the PATH for a run with the tools folder at the end of
// PATH and the program file of argv[0].
func (b *Bed) ExecPlan(ctx context.Context, argv []string, o ExecOptions) (ExecPlan, error) {
	if len(argv) == 0 {
		return ExecPlan{}, ErrCommandNotFound
	}
	dir := b.home.Bin()
	if o.Needs != "" {
		rf, err := LoadRepoFile(o.Needs)
		if err != nil {
			return ExecPlan{}, err
		}
		if dir, err = b.viewFor(ctx, rf.Needs); err != nil {
			return ExecPlan{}, err
		}
	}
	path := appendPath(b.pathText(), dir)
	if o.Strict {
		path = strings.Join(append([]string{dir}, b.SystemPath()...), string(os.PathListSeparator))
	}
	prog, ok := lookPath(argv[0], path)
	if !ok {
		return ExecPlan{}, ErrCommandNotFound
	}
	return ExecPlan{Program: prog, Argv: slices.Clone(argv), Env: []string{"PATH=" + path}}, nil
}

// pathText gives the PATH of the caller.
func (b *Bed) pathText() string {
	if b.env.Getenv != nil {
		if p := b.env.Getenv("PATH"); p != "" {
			return p
		}
	}
	return strings.Join(b.env.Path, string(os.PathListSeparator))
}

// SystemPath gives the system folders of a strict PATH.
func (b *Bed) SystemPath() []string {
	if b.platform.OS() == "windows" {
		root := cmp.Or(b.getenvValue("SystemRoot"), `C:\Windows`)
		return harness.WindowsSystemPath(root)
	}
	return harness.SystemPath()
}

// getenvValue reads one env var from the caller's Getenv.
func (b *Bed) getenvValue(k string) string {
	if b.env.Getenv == nil {
		return ""
	}
	return b.env.Getenv(k)
}

// appendPath puts dir at the end of path, when path does not have it.
func appendPath(path, dir string) string {
	list := filepath.SplitList(path)
	if slices.Contains(list, dir) {
		return path
	}
	return strings.Join(append(slices.DeleteFunc(list, func(p string) bool { return p == "" }), dir), string(os.PathListSeparator))
}

// lookPath finds a program in the folders of path. A name with a folder
// is the program itself.
func lookPath(name, path string) (string, bool) {
	if strings.ContainsRune(name, filepath.Separator) || strings.ContainsRune(name, '/') {
		p, err := exec.LookPath(name)
		return p, err == nil
	}
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			continue
		}
		if p, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
			return p, true
		}
	}
	return "", false
}
