package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/urfave/cli/v3"

	toolbed "github.com/trebi-ai/agent-toolbed"
	"github.com/trebi-ai/agent-toolbed/harness"
)

// shellUsage is the help of --shell.
const shellUsage = "bash, zsh, fish or pwsh; repeat or use commas (default: the shell of $SHELL, on Windows pwsh and the user PATH)"

// hookOp runs one hook command on a Hooks value.
type hookOp func(*harness.Hooks, context.Context, harness.HookSelect) ([]harness.HookStatus, error)

func (a *app) hookCommand() *cli.Command {
	targets := []cli.Flag{
		&cli.StringSliceFlag{Name: "shell", Usage: shellUsage},
		&cli.StringSliceFlag{Name: "harness", Usage: "claude, codex; repeat or use commas"},
	}
	dry := &cli.BoolFlag{Name: "dry-run", Usage: "show the change and write nothing"}
	return &cli.Command{
		Name:  "hook",
		Usage: "Manage the marked block in shell files and the entry in each harness config",
		Commands: []*cli.Command{
			{
				Name: "add", Usage: "Add the block or the entry. A second add changes nothing",
				Flags:  append(slices.Clone(targets), dry),
				Action: a.hookAction((*harness.Hooks).Add),
			},
			{
				Name: "remove", Usage: "Remove only the marked lines or the entry",
				Flags:  append(slices.Clone(targets), dry),
				Action: a.hookAction((*harness.Hooks).Remove),
			},
			{
				Name: "status", Usage: "Show the state of each block and entry",
				Flags:  targets,
				Action: a.hookAction((*harness.Hooks).Status),
			},
			a.sessionCommand(),
		},
	}
}

// hookAction runs op on each target and prints one line for each.
func (a *app) hookAction(op hookOp) cli.ActionFunc {
	return func(ctx context.Context, cmd *cli.Command) error {
		dry := cmd.Bool("dry-run")
		if cmd.Name != "status" {
			if err := a.writer(cmd); err != nil {
				return err
			}
		}
		h := a.hooks(cmd, dry)
		sel, err := a.hookSelect(cmd, h)
		if err != nil {
			return err
		}
		rows, err := op(h, ctx, sel)
		if err != nil {
			if errors.Is(err, harness.ErrUnknownShell) {
				return usageError{errors.New("$SHELL names no known shell; use --shell bash, zsh, fish or pwsh")}
			}
			return usageError{err}
		}
		failed := slices.ContainsFunc(rows, func(r harness.HookStatus) bool { return r.Error != "" })
		p := a.out(cmd)
		if p.json {
			err = p.JSON(rows)
		} else {
			err = a.printHooks(p, cmd.Name, rows, dry)
		}
		if err == nil && failed {
			return exitError{ExitError}
		}
		return err
	}
}

func (a *app) hooks(cmd *cli.Command, dry bool) *harness.Hooks {
	home := toolbed.NewHome(cmd.String("home"))
	var tested map[harness.ID]bool
	if a.opts.harnessTested != nil {
		tested = make(map[harness.ID]bool, len(a.opts.harnessTested))
		for k, v := range a.opts.harnessTested {
			tested[harness.ID(k)] = v
		}
	}
	return harness.NewHooks(harness.HookOptions{
		UserHome:  a.userHome(),
		Getenv:    a.opts.Getenv,
		GOOS:      a.goos(),
		Self:      a.self(cmd),
		Bin:       home.Bin(),
		Backups:   home.Backups(),
		DryRun:    dry,
		Documents: a.opts.docs,
		UserPath:  a.opts.userPath,
		Tested:    tested,
	})
}

// hookSelect reads the --shell and --harness flags into a selection.
func (a *app) hookSelect(cmd *cli.Command, h *harness.Hooks) (harness.HookSelect, error) {
	var sel harness.HookSelect
	for _, s := range splitList(cmd.StringSlice("shell")) {
		sh, err := harness.ParseShell(s)
		if err != nil {
			return sel, usageError{err}
		}
		sel.Shells = append(sel.Shells, sh)
	}
	known := h.Harnesses()
	for _, name := range splitList(cmd.StringSlice("harness")) {
		id, err := harness.ParseID(name)
		if err != nil || !slices.Contains(known, id) {
			names := make([]string, len(known))
			for i, id := range known {
				names[i] = string(id)
			}
			return sel, usageError{fmt.Errorf("unknown harness %q; want %s", name, strings.Join(names, ", "))}
		}
		sel.Harnesses = append(sel.Harnesses, id)
	}
	return sel, nil
}

func (a *app) sessionCommand() *cli.Command {
	return &cli.Command{
		Name:      "session",
		Usage:     "The session hook of a harness. It reads the payload on stdin and never fails",
		ArgsUsage: "claude",
		Hidden:    true,
		Action: func(ctx context.Context, cmd *cli.Command) error {
			var errs []error
			in, err := harness.ReadSessionInput(a.opts.Stdin)
			errs = append(errs, err)
			wd, err := a.opts.Getwd()
			wd = cmp.Or(in.Cwd, wd)
			errs = append(errs, err)
			b, err := a.openAt(ctx, cmd, wd, false)
			errs = append(errs, err)
			bin := toolbed.NewHome(cmd.String("home")).Bin()
			if envFile := a.opts.Getenv("CLAUDE_ENV_FILE"); envFile != "" {
				errs = append(errs, harness.AppendEnvLine(envFile, harness.EnvLine(bin)))
			}
			if b != nil {
				nctx, cancel := context.WithTimeout(ctx, 3*time.Second)
				ns, nerr := b.Notices(nctx, toolbed.NoticeOptions{})
				cancel()
				errs = append(errs, nerr)
				for _, n := range ns {
					fmt.Fprintln(a.opts.Stdout, n.Text)
				}
			}
			_, werr := fmt.Fprintf(a.opts.Stdout, "For a missing or changed tool, run `%s skills`.\n", a.opts.Name)
			errs = append(errs, werr)
			if err := errors.Join(errs...); err != nil {
				fmt.Fprintf(a.opts.Stderr, "%s: hook session: %s\n", a.opts.Name, strings.ReplaceAll(err.Error(), "\n", "; "))
			}
			return nil
		},
	}
}

func (a *app) userHome() string { return cmp.Or(a.opts.Getenv("HOME"), a.opts.Getenv("USERPROFILE")) }

// tilde writes a path in the user home with ~.
func (a *app) tilde(p string) string {
	h := a.userHome()
	if h != "" && strings.HasPrefix(p, h+string(filepath.Separator)) {
		return "~" + p[len(h):]
	}
	return p
}

func (a *app) printHooks(p printer, op string, rows []harness.HookStatus, dry bool) error {
	for _, r := range rows {
		mark, text := a.hookText(op, r, dry)
		if err := p.Line("%-10s%s %s", targetLabel(r.Target), mark, text); err != nil {
			return err
		}
		if r.Backup != "" {
			if err := p.Line("%-10s  backup: %s", "", a.tilde(r.Backup)); err != nil {
				return err
			}
		}
	}
	if dry {
		return p.Line("dry run: nothing written")
	}
	return nil
}

// hookText is the mark and the text of one target.
func (a *app) hookText(op string, r harness.HookStatus, dry bool) (string, string) {
	file := a.tilde(r.File)
	entry := entryName(r.Target)
	if r.Error != "" {
		return "✗", file + ": " + r.Error + noteText(r.Note)
	}
	would := ""
	if dry {
		would = "would be "
	}
	switch {
	case op == "add" && r.Changed && r.Target != "claude" && r.Target != "codex":
		return "✓", fmt.Sprintf("%s: %s %sadded at the end. Your copies stay first.", file, entry, would)
	case op == "add" && r.Changed:
		return "✓", fmt.Sprintf("%s: %s %sadded%s", file, entry, would, untestedText(r.State))
	case op == "add":
		return "✓", fmt.Sprintf("%s: the %s is already there%s", file, entry, untestedText(r.State))
	case op == "remove" && r.Changed:
		return "✓", fmt.Sprintf("%s: %sremoved the toolbed %s only", file, strings.TrimSuffix(would, "be "), entry)
	case op == "remove":
		return "·", fmt.Sprintf("%s: no toolbed %s", file, entry)
	}
	return stateMark(r.State), fmt.Sprintf("%s: %s%s", file, r.State, noteText(r.Note))
}

// entryName is what a target adds to its file.
func entryName(target string) string {
	switch target {
	case "claude":
		return "SessionStart hook"
	case "user-path":
		return "tools folder"
	}
	return "block"
}

func targetLabel(target string) string {
	switch target {
	case "claude":
		return "Claude"
	case "codex":
		return "Codex"
	case "user-path":
		return "PATH"
	}
	return "Shell"
}

func stateMark(s harness.HookState) string {
	switch s {
	case harness.HookInstalled:
		return "✓"
	case harness.HookMissing, harness.HookUntested:
		return "·"
	}
	return "✗"
}

func untestedText(s harness.HookState) string {
	if s == harness.HookUntested {
		return " · not tested in a live session yet"
	}
	return ""
}

func noteText(note string) string {
	if note == "" {
		return ""
	}
	return " (" + note + ")"
}

// splitList splits the comma lists of a repeated flag.
func splitList(vals []string) []string {
	var out []string
	for _, v := range vals {
		for _, f := range strings.Split(v, ",") {
			if f = strings.TrimSpace(f); f != "" {
				out = append(out, f)
			}
		}
	}
	return out
}

// hookChecks are the doctor checks of the shell files, the user PATH, and
// the harnesses.
func (a *app) hookChecks(cmd *cli.Command) []toolbed.Check {
	h := a.hooks(cmd, false)
	return []toolbed.Check{{Area: "shell", Run: func(ctx context.Context) ([]toolbed.Finding, error) {
		hfs, err := h.DoctorFindings(ctx)
		if err != nil {
			return nil, err
		}
		var out []toolbed.Finding
		policyDone := false
		addPolicy := func() error {
			if policyDone {
				return nil
			}
			policyDone = true
			for _, c := range a.policyChecks() {
				fs, err := c.Run(ctx)
				if err != nil {
					return err
				}
				for _, f := range fs {
					f.Area = cmp.Or(f.Area, c.Area)
					out = append(out, f)
				}
			}
			return nil
		}
		for _, hf := range hfs {
			if !policyDone && hf.Area != "shell" {
				if err := addPolicy(); err != nil {
					return nil, err
				}
			}
			f := toolbed.Finding{Area: hf.Area, Subject: hf.Subject, Text: hf.Text, Fix: hf.Fix, Level: toolbed.LevelNote}
			if hf.Problem {
				f.Level = toolbed.LevelProblem
			}
			if hf.Fixable() {
				f = f.WithFix(hf.Run)
			}
			out = append(out, f)
		}
		if err := addPolicy(); err != nil {
			return nil, err
		}
		return out, nil
	}}}
}
