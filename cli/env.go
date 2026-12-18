package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/urfave/cli/v3"

	toolbed "github.com/trebi-ai/agent-toolbed"
	"github.com/trebi-ai/agent-toolbed/harness"
)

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
				b, err := a.open(ctx, cmd, false)
				if err != nil {
					_, werr := fmt.Fprintln(a.opts.Stdout, harness.EnvLine(home.Bin()))
					return werr
				}
				text, err := b.Env(ctx, toolbed.EnvOptions{Claude: true})
				if err != nil {
					return err
				}
				_, err = fmt.Fprint(a.opts.Stdout, text)
				return err
			}
			sh, err := a.shellOf(cmd)
			if err != nil {
				return err
			}
			strict, needs := cmd.Bool("strict"), cmd.String("needs")
			b, err := a.open(ctx, cmd, false, needs)
			switch {
			case err != nil && needs != "":
				return err
			case err != nil:
				// The PATH line needs no config, so the shell still gets it.
				fmt.Fprintf(a.opts.Stderr, "%s: %v\n", a.opts.Name, err)
				_, werr := fmt.Fprint(a.opts.Stdout, sh.Env(harness.EnvOptions{
					Bin: home.Bin(), Self: a.self(cmd), Hint: !strict, Strict: strict, System: a.systemFolders()}))
				return werr
			default:
				text, err := b.Env(ctx, toolbed.EnvOptions{Shell: sh, Strict: strict, Needs: needs})
				if err != nil {
					return err
				}
				_, err = fmt.Fprint(a.opts.Stdout, text)
				return err
			}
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
			&cli.BoolFlag{Name: "strict", Usage: "PATH is only the tools and the system folders (" + strings.Join(a.systemFolders(), string(os.PathListSeparator)) + ")"},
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
			needs := cmd.String("needs")
			b, err := a.open(ctx, cmd, false, needs)
			if err != nil {
				return err
			}
			plan, err := b.ExecPlan(ctx, argv, toolbed.ExecOptions{Strict: cmd.Bool("strict"), Needs: needs})
			if err != nil {
				return err
			}
			code, err := a.opts.Exec(plan.Program, plan.Argv, plan.Env)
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
func (a *app) shellOf(cmd *cli.Command) (harness.Shell, error) {
	if s := cmd.String("shell"); s != "" {
		sh, err := harness.ParseShell(s)
		if err != nil {
			return "", usageError{err}
		}
		return sh, nil
	}
	if sh, ok := a.defaultShell(); ok {
		return sh, nil
	}
	return harness.Bash, nil
}

// systemFolders gives the system folders of a strict PATH for the help
// text.
func (a *app) systemFolders() []string {
	if a.goos() == "windows" {
		return harness.WindowsSystemPath(cmp.Or(a.opts.Getenv("SystemRoot"), `C:\Windows`))
	}
	return harness.SystemPath()
}
