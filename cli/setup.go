package cli

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/urfave/cli/v3"

	toolbed "github.com/trebi-ai/agent-toolbed"
	"github.com/trebi-ai/agent-toolbed/internal/hook"
	"github.com/trebi-ai/agent-toolbed/internal/shell"
)

// setupView is the JSON of setup.
type setupView struct {
	Managers []string          `json:"managers"`
	Hooks    []hookRow         `json:"hooks"`
	Notes    []string          `json:"notes,omitempty"`
	Bin      toolbed.BinReport `json:"bin"`
	DryRun   bool              `json:"dry_run"`
}

// uninstallView is the JSON of uninstall.
type uninstallView struct {
	Hooks []hookRow `json:"hooks"`
	toolbed.UninstallReport
	DryRun bool `json:"dry_run"`
}

// setupRun is the state of one setup call.
type setupRun struct {
	view  setupView
	lines []string
	fail  bool
}

func (a *app) setupCommand() *cli.Command {
	return &cli.Command{
		Name:  "setup",
		Usage: "Find the managers, add the hooks and make the links. Safe to run again",
		Flags: []cli.Flag{
			&cli.StringSliceFlag{Name: "shell", Usage: shellUsage},
			&cli.StringSliceFlag{Name: "harness", Usage: "claude, codex; add these hooks also when they are not tested yet"},
			&cli.BoolFlag{Name: "no-hooks", Usage: "add no hook"},
			&cli.BoolFlag{Name: "dry-run", Usage: "show the plan and change nothing"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := a.writer(cmd); err != nil {
				return err
			}
			dry := cmd.Bool("dry-run")
			home := toolbed.NewHome(cmd.String("home"))
			if !dry {
				if err := home.Ensure(); err != nil {
					return err
				}
			}
			b, err := a.open(ctx, cmd, dry)
			if err != nil {
				return err
			}
			run := &setupRun{view: setupView{DryRun: dry, Managers: []string{}, Hooks: []hookRow{}}}
			if err := a.setupManagers(ctx, b, run); err != nil {
				return err
			}
			if !cmd.Bool("no-hooks") {
				if err := a.setupHooks(ctx, cmd, run, dry); err != nil {
					return err
				}
			}
			if run.view.Bin, err = b.Reconcile(ctx); err != nil {
				return err
			}
			return a.printSetup(cmd, run)
		},
	}
}

func (a *app) uninstallCommand() *cli.Command {
	return &cli.Command{
		Name:  "uninstall",
		Usage: "Remove the hooks, the links and the bin folder. Keep the config, the lock and each installed tool",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "purge", Usage: "also remove the home, except backups/; never uninstall a tool"},
			&cli.BoolFlag{Name: "dry-run", Usage: "show the plan and change nothing"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := a.writer(cmd); err != nil {
				return err
			}
			dry, purge := cmd.Bool("dry-run"), cmd.Bool("purge")
			home := toolbed.NewHome(cmd.String("home"))
			if purge && !dry {
				ok, err := a.ask(cmd, fmt.Sprintf("Remove %s, except backups/? Each installed tool stays.", a.tilde(home.Dir())))
				if err != nil {
					return err
				}
				if !ok {
					return a.out(cmd).Line("nothing removed")
				}
			}
			ts, err := a.targets(cmd, a.editor(cmd, dry), pickAll, dry)
			if err != nil {
				return err
			}
			view := uninstallView{DryRun: dry, Hooks: []hookRow{}}
			for _, t := range ts {
				st, err := t.Remove(ctx)
				if err != nil {
					return err
				}
				view.Hooks = append(view.Hooks, hookRow{Status: st})
			}
			b, err := a.open(ctx, cmd, dry)
			if err != nil {
				return err
			}
			if view.UninstallReport, err = b.Uninstall(ctx, toolbed.UninstallOptions{Purge: purge}); err != nil {
				return err
			}
			return a.printUninstall(cmd, view, home, purge)
		},
	}
}

func (a *app) setupManagers(ctx context.Context, b *toolbed.Bed, run *setupRun) error {
	ms, err := b.Managers(ctx)
	if err != nil {
		return err
	}
	for _, m := range ms {
		run.view.Managers = append(run.view.Managers, m.Name())
	}
	line := "Managers  ✓ " + strings.Join(run.view.Managers, "  ")
	if len(ms) == 0 {
		line = "Managers  · none found"
	}
	run.lines = append(run.lines, line)
	return nil
}

// setupHooks adds the block of each shell, and the hook of each harness
// that is on this machine and passed a live test. --harness also adds an
// untested hook. On Windows it also puts the tools folder in the user
// PATH.
func (a *app) setupHooks(ctx context.Context, cmd *cli.Command, run *setupRun, dry bool) error {
	ed := a.editor(cmd, dry)
	if t := a.userPathTarget(cmd, dry); t != nil {
		run.add(ctx, a, t, dry)
	}
	shells := splitList(cmd.StringSlice("shell"))
	if len(shells) == 0 {
		if sh, ok := a.defaultShell(); ok {
			shells = []string{string(sh)}
		} else {
			run.note("Shell     · $SHELL names no known shell; run: %s hook add --shell bash", a.opts.Name)
		}
	}
	for _, s := range shells {
		sh, err := shell.Parse(s)
		if err != nil {
			return usageError{err}
		}
		for _, t := range a.shellTargets(cmd, sh, ed) {
			run.add(ctx, a, t, dry)
		}
	}
	asked := splitList(cmd.StringSlice("harness"))
	for _, h := range harnesses() {
		t, dir := a.harnessTarget(cmd, h, ed)
		switch {
		case slices.Contains(asked, h):
			run.add(ctx, a, t, dry)
		case len(asked) > 0, !dirExists(dir):
		case !a.tested(h):
			run.note("%-10s· not tested yet; run: %s exec -- %s", targetLabel(h), a.opts.Name, h)
		default:
			run.add(ctx, a, t, dry)
		}
	}
	return nil
}

// add adds the hook of one target and records its line.
func (r *setupRun) add(ctx context.Context, a *app, t hook.Target, dry bool) {
	st, err := t.Add(ctx)
	row := hookRow{Status: st}
	if err != nil {
		row.Error, r.fail = err.Error(), true
	}
	r.view.Hooks = append(r.view.Hooks, row)
	mark, text := a.hookText("add", row, dry)
	r.lines = append(r.lines, fmt.Sprintf("%-10s%s %s", targetLabel(row.Target), mark, text))
}

func (r *setupRun) note(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	r.lines = append(r.lines, line)
	r.view.Notes = append(r.view.Notes, line)
}

func (a *app) printSetup(cmd *cli.Command, run *setupRun) error {
	p := a.out(cmd)
	var err error
	if p.json {
		err = p.JSON(run.view)
	} else {
		lines := append([]string{fmt.Sprintf("%s %s · %s", a.opts.Name, cmp.Or(a.opts.Build, "devel"), toolbed.CurrentPlatform()), ""}, run.lines...)
		n := run.view.Bin
		lines = append(lines, fmt.Sprintf("Bin       ✓ %d linked · %d stubbed · %d removed", len(n.Linked), len(n.Stubbed), len(n.Removed)))
		if slices.ContainsFunc(run.view.Hooks, func(r hookRow) bool { return r.Target == "claude" && r.Error == "" }) {
			lines = append(lines, fmt.Sprintf("Skills    ✓ the Claude hook names `%s skills`", a.opts.Name))
		}
		switch {
		case run.view.DryRun:
			lines = append(lines, "dry run: nothing changed")
		case a.goos() == "windows":
			lines = append(lines, "Open a new terminal to use the tools.")
		}
		for _, l := range lines {
			if err = p.Line("%s", l); err != nil {
				break
			}
		}
	}
	if err == nil && run.fail {
		return exitError{ExitError}
	}
	return err
}

func (a *app) printUninstall(cmd *cli.Command, v uninstallView, home toolbed.Home, purge bool) error {
	p := a.out(cmd)
	if p.json {
		return p.JSON(v)
	}
	var removed []string
	for _, r := range v.Hooks {
		if r.Changed {
			removed = append(removed, a.tilde(r.File))
		}
	}
	lines := []string{"  · no hooks to remove"}
	if len(removed) > 0 {
		lines = []string{"  ✓ hooks removed: " + strings.Join(removed, ", ")}
	}
	for _, r := range v.Removed {
		lines = append(lines, "  ✓ "+a.tilde(r)+" removed")
	}
	lines = append(lines, "  · every tool stays where its manager put it")
	var kept []string
	for _, k := range v.Kept {
		kept = append(kept, a.tilde(k))
	}
	if len(kept) > 0 {
		lines = append(lines, "  · kept: "+strings.Join(kept, ", "))
	}
	if purge {
		lines = append(lines, "  · the copies of your shell files stay in "+a.tilde(home.Backups()))
	}
	if v.DryRun {
		lines = append(lines, "dry run: nothing changed")
	}
	for _, l := range lines {
		if err := p.Line("%s", l); err != nil {
			return err
		}
	}
	return nil
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}
