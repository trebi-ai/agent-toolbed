package cli

import (
	"context"
	"fmt"
	"os"

	"github.com/urfave/cli/v3"
	"golang.org/x/term"

	toolbed "github.com/trebi-ai/agent-toolbed"
)

func (a *app) loginCommand() *cli.Command {
	return &cli.Command{
		Name:      "login",
		Usage:     "Run the login check of each tool and log in to each tool that needs it",
		ArgsUsage: "[tool...]",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			b, err := a.open(ctx, cmd, false)
			if err != nil {
				return err
			}
			o := toolbed.LoginOptions{Tools: cmd.Args().Slice()}
			if f, ok := a.opts.Stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
				o.In, o.Out, o.Err = a.opts.Stdin, a.opts.Stdout, a.opts.Stderr
			}
			results, err := b.Logins().Login(ctx, o)
			if err != nil {
				return err
			}
			p := a.out(cmd)
			if p.json {
				if err := p.JSON(results); err != nil {
					return err
				}
			} else if err := a.printLogins(p, results); err != nil {
				return err
			}
			for _, r := range results {
				if r.State == toolbed.LoginFailed || r.State == toolbed.LoginNeeded {
					return exitError{ExitError}
				}
			}
			return nil
		},
	}
}

func (a *app) printLogins(p printer, results []toolbed.LoginResult) error {
	todo := 0
	for _, r := range results {
		mark := "✓"
		switch r.State {
		case toolbed.LoginFailed, toolbed.LoginNeeded, toolbed.LoginEnded:
			mark = "✗"
		case toolbed.LoginSkipped:
			mark = "-"
		}
		line := fmt.Sprintf("%s %s  %s", mark, r.Tool, loginKindLabel(r.Kind))
		if r.Detail != "" {
			line += "  " + r.Detail
		}
		if r.Fix != "" && r.State != toolbed.LoginOK {
			line += " → " + r.Fix
		}
		if err := p.Line("%s", line); err != nil {
			return err
		}
		if r.State != toolbed.LoginOK && r.State != toolbed.LoginSkipped {
			todo++
		}
	}
	if todo == 0 {
		return p.Line("All %d logins done.", len(results))
	}
	return p.Line("%d logins to do", todo)
}

func loginKindLabel(k toolbed.LoginKind) string {
	switch k {
	case toolbed.LoginOAuth:
		return "OAuth"
	case toolbed.LoginEnv:
		return "env token"
	}
	return "check"
}
