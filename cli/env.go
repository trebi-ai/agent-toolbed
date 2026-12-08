package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/urfave/cli/v3"

	toolbed "github.com/trebi-ai/agent-toolbed"
	"github.com/trebi-ai/agent-toolbed/internal/hook"
	"github.com/trebi-ai/agent-toolbed/internal/shell"
)

// noticeTimeout limits the version notices at shell start.
const noticeTimeout = 2 * time.Second

func (a *app) envCommand() *cli.Command {
	return &cli.Command{
		Name:  "env",
		Usage: "Print the PATH line and the not-found hint for a shell. The tools folder goes last on PATH",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "shell", Usage: "bash, zsh, fish or pwsh (default: the shell of $SHELL, on Windows pwsh)"},
			&cli.BoolFlag{Name: "claude", Usage: "print only the export line for $CLAUDE_ENV_FILE"},
			&cli.BoolFlag{Name: "strict", Usage: "PATH is only the tools and the system folders"},
			&cli.StringFlag{Name: "needs", Usage: "only the tools of this needs file"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			home := toolbed.NewHome(cmd.String("home"))
			if cmd.Bool("claude") {
				_, err := fmt.Fprintln(a.opts.Stdout, hook.EnvLine(home.Bin()))
				return err
			}
			sh, err := a.shellOf(cmd)
			if err != nil {
				return err
			}
			strict, needs := cmd.Bool("strict"), cmd.String("needs")
			o := shell.EnvOptions{Bin: home.Bin(), Self: a.self(cmd), Hint: !strict, Strict: strict, System: a.systemPath()}
			b, err := a.open(ctx, cmd, false, needs)
			switch {
			case err != nil && needs != "":
				return err
			case err != nil:
				// The PATH line needs no config, so the shell still gets it.
				fmt.Fprintf(a.opts.Stderr, "%s: %v\n", a.opts.Name, err)
			default:
				if o.Bin, err = a.viewOf(ctx, b, needs, home.Bin()); err != nil {
					return err
				}
				if !strict {
					o.Notices = a.notices(ctx, b)
				}
			}
			_, err = fmt.Fprint(a.opts.Stdout, sh.Env(o))
			return err
		},
	}
}

func (a *app) execCommand() *cli.Command {
	stop := 1
	return &cli.Command{
		Name:         "exec",
		Usage:        "Run a command with the tools folder at the end of PATH",
		ArgsUsage:    "-- <command> [args...]",
		StopOnNthArg: &stop,
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "strict", Usage: "PATH is only the tools and the system folders (" + strings.Join(a.systemPath(), string(os.PathListSeparator)) + ")"},
			&cli.StringFlag{Name: "needs", Usage: "only the tools of this needs file"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			argv := cmd.Args().Slice()
			if len(argv) > 0 && argv[0] == "--" {
				argv = argv[1:]
			}
			if len(argv) == 0 {
				return usageError{errors.New("exec: want a command")}
			}
			dir := toolbed.NewHome(cmd.String("home")).Bin()
			if needs := cmd.String("needs"); needs != "" {
				b, err := a.open(ctx, cmd, false, needs)
				if err != nil {
					return err
				}
				if dir, err = a.viewOf(ctx, b, needs, dir); err != nil {
					return err
				}
			}
			path := appendPath(a.opts.Getenv("PATH"), dir)
			if cmd.Bool("strict") {
				path = strings.Join(append([]string{dir}, a.systemPath()...), string(os.PathListSeparator))
			}
			prog, ok := lookPath(argv[0], path)
			if !ok {
				fmt.Fprintf(a.opts.Stderr, "%s: %s: not found on PATH\n", a.opts.Name, argv[0])
				return exitError{ExitNotFound}
			}
			code, err := a.opts.Exec(prog, argv, []string{"PATH=" + path})
			if err != nil {
				return err
			}
			if code != 0 {
				return exitError{code}
			}
			return nil
		},
	}
}

// shellOf gives the shell of --shell, else of $SHELL, else pwsh on
// Windows, else bash.
func (a *app) shellOf(cmd *cli.Command) (shell.Shell, error) {
	if s := cmd.String("shell"); s != "" {
		sh, err := shell.Parse(s)
		if err != nil {
			return "", usageError{err}
		}
		return sh, nil
	}
	if sh, ok := a.defaultShell(); ok {
		return sh, nil
	}
	return shell.Bash, nil
}

// viewOf gives the view of the tools of a needs file, else bin.
func (a *app) viewOf(ctx context.Context, b *toolbed.Bed, needs, bin string) (string, error) {
	if needs == "" {
		return bin, nil
	}
	rf, err := toolbed.LoadRepoFile(needs)
	if err != nil {
		return "", err
	}
	return b.View(ctx, rf.Needs)
}

// notices gives the text of each new version mismatch. A slow or failed
// check gives none, so a shell start never waits long.
func (a *app) notices(ctx context.Context, b *toolbed.Bed) []string {
	ctx, cancel := context.WithTimeout(ctx, noticeTimeout)
	defer cancel()
	ns, err := b.Notices(ctx, toolbed.NoticeOptions{Once: true})
	if err != nil {
		return nil
	}
	out := make([]string, len(ns))
	for i, n := range ns {
		out[i] = n.Text
	}
	return out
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

// mergeEnv gives base with the KEY=VALUE entries of set in place of the
// same keys. Keys on Windows have no case.
func mergeEnv(base, set []string) []string {
	if len(set) == 0 {
		return base
	}
	same := func(a, b string) bool {
		ka, _, _ := strings.Cut(a, "=")
		kb, _, _ := strings.Cut(b, "=")
		return ka == kb || (runtime.GOOS == "windows" && strings.EqualFold(ka, kb))
	}
	out := slices.DeleteFunc(slices.Clone(base), func(e string) bool {
		return slices.ContainsFunc(set, func(s string) bool { return same(e, s) })
	})
	return append(out, set...)
}
