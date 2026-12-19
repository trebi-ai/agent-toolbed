package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/urfave/cli/v3"

	toolbed "github.com/trebi-ai/agent-toolbed"
	"github.com/trebi-ai/agent-toolbed/harness"
)

// lockView is the JSON of lock.
type lockView struct {
	toolbed.LockReport
	DryRun bool `json:"dry_run"`
}

func (a *app) lockCommand() *cli.Command {
	return &cli.Command{
		Name:      "lock",
		Usage:     "Find the source of each tool and lock the download of each platform",
		ArgsUsage: "[tool...]",
		Flags: []cli.Flag{
			&cli.StringSliceFlag{Name: "platform", Usage: "the platforms to lock, for example darwin-arm64,linux-amd64 (default: the platforms in the lock, else all)"},
			&cli.BoolFlag{Name: "dry-run", Usage: "show the changes and write nothing"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := a.writer(cmd); err != nil {
				return err
			}
			o := toolbed.LockOptions{Tools: cmd.Args().Slice(), DryRun: cmd.Bool("dry-run")}
			for _, s := range cmd.StringSlice("platform") {
				for _, f := range strings.Split(s, ",") {
					p, err := toolbed.ParsePlatform(strings.TrimSpace(f))
					if err != nil {
						return usageError{err}
					}
					o.Platforms = append(o.Platforms, p)
				}
			}
			b, err := a.open(ctx, cmd, o.DryRun)
			if err != nil {
				return err
			}
			rep, err := b.LockTools(ctx, o)
			if err != nil {
				return err
			}
			p := a.out(cmd)
			if p.json {
				return p.JSON(lockView{LockReport: rep, DryRun: o.DryRun})
			}
			return a.printLock(p, rep, o.DryRun)
		},
	}
}

func (a *app) syncCommand() *cli.Command {
	return &cli.Command{
		Name:      "sync",
		Usage:     "Install the declared tools that are not on this machine, and make the links in bin",
		ArgsUsage: "[tool...]",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "locked", Usage: "install only from the lock; fail for a tool with no lock entry"},
			&cli.StringFlag{Name: "needs", Usage: "sync only the tools of this needs file"},
			&cli.BoolFlag{Name: "dry-run", Usage: "show the plan and change nothing"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := a.writer(cmd); err != nil {
				return err
			}
			dry := cmd.Bool("dry-run")
			b, err := a.open(ctx, cmd, dry, cmd.String("needs"))
			if err != nil {
				return err
			}
			rep, err := b.Sync(ctx, toolbed.SyncOptions{Locked: cmd.Bool("locked"), Needs: cmd.String("needs"),
				Tools: cmd.Args().Slice(), DryRun: dry})
			if err != nil {
				return err
			}
			p := a.out(cmd)
			if p.json {
				err = p.JSON(rep)
			} else {
				err = a.printSync(p, b, rep, dry)
			}
			if err != nil {
				return err
			}
			return syncExit(rep, dry)
		},
	}
}

// stubCommand is the command that each stub in bin runs.
func (a *app) stubCommand() *cli.Command {
	return &cli.Command{
		Name:            "stub",
		Usage:           "Install the tool of a command at its first call, then run it. With --no-run, only install it",
		ArgsUsage:       "[--no-run] <command> -- [args...]",
		Hidden:          true,
		SkipFlagParsing: true,
		Action: func(ctx context.Context, cmd *cli.Command) error {
			argv := cmd.Args().Slice()
			// The shim of Windows runs the target itself, with the raw
			// command line.
			noRun := len(argv) > 0 && argv[0] == "--no-run"
			if noRun {
				argv = argv[1:]
			}
			if len(argv) == 0 || strings.HasPrefix(argv[0], "-") {
				return usageError{errors.New("stub: want a command")}
			}
			command, rest := argv[0], argv[1:]
			if len(rest) > 0 && rest[0] == "--" {
				rest = rest[1:]
			}
			b, err := a.open(ctx, cmd, false)
			if err != nil {
				return err
			}
			out, err := b.RunStub(ctx, command)
			if err != nil {
				return err
			}
			if out.Line != "" {
				fmt.Fprintln(a.opts.Stderr, out.Line)
			}
			if out.Exit != 0 {
				return exitError{out.Exit}
			}
			if noRun {
				return nil
			}
			code, err := a.opts.Exec(out.Path, append([]string{command}, rest...), nil)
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

// hintCommand is the hint of the not-found handler of a shell.
func (a *app) hintCommand() *cli.Command {
	return &cli.Command{
		Name:      "hint",
		Usage:     "Tell where a command that is not on this machine is. Never install it",
		ArgsUsage: "<command>",
		Hidden:    true,
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := args(cmd, 1, "one command"); err != nil {
				return err
			}
			b, err := a.open(ctx, cmd, false)
			if err != nil {
				return err
			}
			h, err := b.Hint(ctx, cmd.Args().First())
			if err != nil {
				return err
			}
			if p := a.out(cmd); p.json {
				if err := p.JSON(h); err != nil {
					return err
				}
				return exitError{ExitNotFound}
			}
			for _, l := range h.Text(a.opts.Name) {
				fmt.Fprintln(a.opts.Stderr, l)
			}
			return exitError{ExitNotFound}
		},
	}
}

func (a *app) printLock(p printer, rep toolbed.LockReport, dry bool) error {
	if len(rep.Changes) == 0 && len(rep.Warnings) == 0 {
		return p.Line("lock: no change")
	}
	for _, c := range rep.Changes {
		line := fmt.Sprintf("✓ lock: %s %s %s", c.Tool, c.To, c.Source)
		if c.From != "" && c.From != c.To {
			line = fmt.Sprintf("✓ lock: %s %s → %s %s", c.Tool, c.From, c.To, c.Source)
		}
		if c.Platforms > 0 {
			line += fmt.Sprintf(" (%d platforms)", c.Platforms)
		}
		if err := p.Line("%s", line); err != nil {
			return err
		}
	}
	for _, w := range rep.Warnings {
		if err := p.Line("! %s", w); err != nil {
			return err
		}
	}
	if dry {
		return p.Line("dry run: nothing written")
	}
	return nil
}

func (a *app) printSync(p printer, b *toolbed.Bed, rep toolbed.SyncReport, dry bool) error { //nolint:gocyclo // one branch per report part
	empty := len(rep.Results) == 0 && len(rep.Skills) == 0 && len(rep.SkillNotes) == 0 && len(rep.MCP) == 0 &&
		len(rep.Instructions) == 0 && len(rep.InstructionNotes) == 0
	if empty {
		if err := p.Line("no tools yet: %s add <tool>", a.opts.Name); err != nil {
			return err
		}
		return a.printLoginsToDo(p, b)
	}
	if len(rep.Results) > 0 {
		t := p.Table()
		for _, r := range rep.Results {
			t.Row(syncRow(b, r)...)
		}
		if err := t.Flush(); err != nil {
			return err
		}
	}
	for _, w := range rep.Warnings {
		if err := p.Line("! %s", w); err != nil {
			return err
		}
	}
	if err := printSkillReport(p, rep.Skills, rep.SkillNotes); err != nil {
		return err
	}
	if err := printSyncMCP(p, rep.MCP); err != nil {
		return err
	}
	if err := a.printSyncInstructions(p, rep.Instructions, rep.InstructionNotes); err != nil {
		return err
	}
	if dry {
		if err := p.Line("dry run: nothing installed"); err != nil {
			return err
		}
		return a.printLoginsToDo(p, b)
	}
	if n := rep.Bin; len(n.Linked)+len(n.Stubbed)+len(n.Removed) > 0 {
		if err := p.Line("bin: %d linked · %d stubbed · %d removed", len(n.Linked), len(n.Stubbed), len(n.Removed)); err != nil {
			return err
		}
	}
	return a.printLoginsToDo(p, b)
}

// printLoginsToDo writes the pending login line at the end of sync.
func (a *app) printLoginsToDo(p printer, b *toolbed.Bed) error {
	n, err := b.Logins().Pending()
	if err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	return p.Line("! logins to do: %d → %s login", n, a.opts.Name)
}

// printSyncInstructions writes one line for each instruction change and
// note. A link that stays gives no line.
func (a *app) printSyncInstructions(p printer, changes []harness.InstructionChange, notes []string) error {
	for _, ch := range changes {
		if ch.Action == harness.InstructionKeep {
			continue
		}
		if err := p.Line("%s", a.instructionLine(ch)); err != nil {
			return err
		}
	}
	for _, n := range notes {
		if err := p.Line("! %s", n); err != nil {
			return err
		}
	}
	return nil
}

// syncRow is one line of sync: a mark, the tool, how it gets here, and the
// outcome.
func syncRow(b *toolbed.Bed, r toolbed.Result) []string {
	s := r.Step
	tool := strings.TrimSpace(s.Tool + " " + s.Version)
	how := b.ManagerLabel(s.Manager)
	switch s.Source.Backend() {
	case "github":
		how = "github release"
	case "aqua", "go", "cargo", "npm", "pypi", "conda":
		how = s.Source.Backend()
	}
	if s.Action == toolbed.ActionUseCopy {
		how = b.ManagerLabel(s.Manager)
		if s.Manager == "" {
			how = "no manager"
		}
	}
	if r.Err != nil {
		return []string{"✗", tool, how, r.Err.Error()}
	}
	switch s.Action {
	case toolbed.ActionUseCopy:
		return []string{"✓", tool, how, "your copy"}
	case toolbed.ActionInstall:
		return []string{"✓", tool, how, "exact"}
	case toolbed.ActionSystem:
		if s.Close {
			return []string{"✓", s.Tool, how, "close version"}
		}
		return []string{"✓", tool, how, "exact"}
	case toolbed.ActionNeedsRoot:
		return []string{"!", s.Tool, how, "run: " + strings.Join(s.Argv, " ")}
	}
	return []string{"!", s.Tool, "", s.Note}
}

// syncExit gives exit code 1 when a step failed, and 127 when a tool needs
// root or has no source.
func syncExit(rep toolbed.SyncReport, dry bool) error {
	code := ExitOK
	for _, r := range rep.Results {
		switch {
		case r.Err != nil:
			return exitError{ExitError}
		case dry:
		case r.Step.Action == toolbed.ActionNeedsRoot || r.Step.Action == toolbed.ActionNoSource:
			code = ExitNotFound
		}
	}
	if code != ExitOK {
		return exitError{code}
	}
	return nil
}
