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
			b, err := a.open(ctx, cmd, dry)
			if err != nil {
				return err
			}
			sel, err := a.hookSelect(cmd, b.Hooks())
			if err != nil {
				return err
			}
			rep, err := b.Setup(ctx, toolbed.SetupOptions{Shells: sel.Shells, Harnesses: sel.Harnesses,
				NoHooks: cmd.Bool("no-hooks"), DryRun: dry})
			if err != nil {
				if errors.Is(err, harness.ErrUnknownShell) {
					return usageError{errors.New("$SHELL names no known shell; use --shell bash, zsh, fish or pwsh")}
				}
				return err
			}
			return a.printSetup(cmd, rep)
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
			b, err := a.open(ctx, cmd, dry)
			if err != nil {
				return err
			}
			rep, err := b.Uninstall(ctx, toolbed.UninstallOptions{Purge: purge, DryRun: dry})
			if err != nil {
				return err
			}
			view := uninstallView{Hooks: rep.Hooks, UninstallReport: rep, DryRun: dry}
			if view.Hooks == nil {
				view.Hooks = []harness.HookStatus{}
			}
			failed := slices.ContainsFunc(rep.Hooks, func(st harness.HookStatus) bool { return st.Error != "" })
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

func (a *app) printSetup(cmd *cli.Command, rep toolbed.SetupReport) error {
	view := setupView{Managers: rep.Managers, Hooks: rep.Hooks, Notes: rep.Notes, Bin: rep.Bin, DryRun: rep.DryRun}
	if view.Managers == nil {
		view.Managers = []string{}
	}
	if view.Hooks == nil {
		view.Hooks = []harness.HookStatus{}
	}
	var lines []string
	line := "Managers  ✓ " + strings.Join(view.Managers, "  ")
	if len(view.Managers) == 0 {
		line = "Managers  · none found"
	}
	lines = append(lines, line)
	failed := false
	for _, st := range view.Hooks {
		if st.Error != "" {
			failed = true
		}
		mark, text := a.hookText("add", st, view.DryRun)
		lines = append(lines, fmt.Sprintf("%-10s%s %s", targetLabel(st.Target), mark, text))
	}
	lines = append(lines, view.Notes...)
	p := a.out(cmd)
	var err error
	if p.json {
		err = p.JSON(view)
	} else {
		out := append([]string{fmt.Sprintf("%s %s · %s", a.opts.Name, cmp.Or(a.opts.Build, "devel"), toolbed.CurrentPlatform()), ""}, lines...)
		n := view.Bin
		out = append(out, fmt.Sprintf("Bin       ✓ %d linked · %d stubbed · %d removed", len(n.Linked), len(n.Stubbed), len(n.Removed)))
		if slices.ContainsFunc(view.Hooks, func(r harness.HookStatus) bool { return r.Target == "claude" && r.Error == "" }) {
			out = append(out, fmt.Sprintf("Skills    ✓ the Claude hook names `%s skills`", a.opts.Name))
		}
		switch {
		case view.DryRun:
			out = append(out, "dry run: nothing changed")
		case a.goos() == "windows":
			out = append(out, "Open a new terminal to use the tools.")
		}
		for _, l := range out {
			if err = p.Line("%s", l); err != nil {
				break
			}
		}
	}
	if err == nil && failed {
		return exitError{ExitError}
	}
	return err
}

func (a *app) printUninstall(cmd *cli.Command, v uninstallView, home toolbed.Home, purge bool) error {
	p := a.out(cmd)
	if p.json {
		return p.JSON(v)
	}
	if purge && len(v.Hooks) == 0 && len(v.Removed) == 0 && len(v.Kept) == 0 {
		return p.Line("nothing removed")
	}
	for _, l := range a.uninstallLines(v, home, purge) {
		if err := p.Line("%s", l); err != nil {
			return err
		}
	}
	return nil
}

// uninstallLines gives the text lines of uninstall.
func (a *app) uninstallLines(v uninstallView, home toolbed.Home, purge bool) []string {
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
	return lines
}
