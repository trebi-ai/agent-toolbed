package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/urfave/cli/v3"

	toolbed "github.com/trebi-ai/agent-toolbed"
	"github.com/trebi-ai/agent-toolbed/harness"
)

// setupView is the JSON of setup.
type setupView struct {
	Managers []string             `json:"managers"`
	Hooks    []harness.HookStatus `json:"hooks"`
	Notes    []string             `json:"notes,omitempty"`
	Bin      toolbed.BinReport    `json:"bin"`
	DryRun   bool                 `json:"dry_run"`
}

// uninstallView is the JSON of uninstall.
type uninstallView struct {
	Hooks []harness.HookStatus `json:"hooks"`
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
			run := &setupRun{view: setupView{DryRun: dry, Managers: []string{}, Hooks: []harness.HookStatus{}}}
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
			h := a.hooks(cmd, dry)
			sts, err := h.RemoveAll(ctx)
			if err != nil {
				return err
			}
			view := uninstallView{DryRun: dry, Hooks: sts}
			if view.Hooks == nil {
				view.Hooks = []harness.HookStatus{}
			}
			failed := slices.ContainsFunc(sts, func(st harness.HookStatus) bool { return st.Error != "" })
			b, err := a.open(ctx, cmd, dry)
			if err != nil {
				return err
			}
			if view.UninstallReport, err = b.Uninstall(ctx, toolbed.UninstallOptions{Purge: purge}); err != nil {
				return err
			}
			if err := a.printUninstall(cmd, view, home, purge); err != nil {
				return err
			}
			if failed {
				return exitError{ExitError}
			}
			return nil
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
	h := a.hooks(cmd, dry)
	sel, err := a.hookSelect(cmd, h)
	if err != nil {
		return err
	}
	setup, err := h.Setup(ctx, sel)
	if err != nil {
		if errors.Is(err, harness.ErrUnknownShell) {
			return usageError{errors.New("$SHELL names no known shell; use --shell bash, zsh, fish or pwsh")}
		}
		return err
	}
	for _, st := range setup.Statuses {
		run.addStatus(a, st, dry)
	}
	for _, n := range setup.Notes {
		run.note("%s", n)
	}
	return nil
}

// addStatus records the hook status of one target and its line.
func (r *setupRun) addStatus(a *app, st harness.HookStatus, dry bool) {
	if st.Error != "" {
		r.fail = true
	}
	r.view.Hooks = append(r.view.Hooks, st)
	mark, text := a.hookText("add", st, dry)
	r.lines = append(r.lines, fmt.Sprintf("%-10s%s %s", targetLabel(st.Target), mark, text))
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
		if slices.ContainsFunc(run.view.Hooks, func(r harness.HookStatus) bool { return r.Target == "claude" && r.Error == "" }) {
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
