package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/urfave/cli/v3"

	toolbed "github.com/trebi-ai/agent-toolbed"
	"github.com/trebi-ai/agent-toolbed/internal/hook"
	"github.com/trebi-ai/agent-toolbed/internal/shell"
)

// pick is which targets a hook command uses with no --shell and no
// --harness.
type pick int

const (
	// pickShell is the shell of $SHELL.
	pickShell pick = iota
	// pickAll is each shell and each harness.
	pickAll
)

// shellUsage is the help of --shell.
const shellUsage = "bash, zsh, fish or pwsh; repeat or use commas (default: the shell of $SHELL, on Windows pwsh and the user PATH)"

// harnesses gives the harnesses with a hook, in a fixed order.
func harnesses() []string { return []string{"claude", "codex"} }

// hookRow is one target in the output of a hook command.
type hookRow struct {
	hook.Status
	Error string `json:"error,omitempty"`
}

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
				Action: a.hookAction(pickShell, hook.Target.Add),
			},
			{
				Name: "remove", Usage: "Remove only the marked lines or the entry",
				Flags:  append(slices.Clone(targets), dry),
				Action: a.hookAction(pickShell, hook.Target.Remove),
			},
			{
				Name: "status", Usage: "Show the state of each block and entry",
				Flags:  targets,
				Action: a.hookAction(pickAll, hook.Target.Status),
			},
			a.sessionCommand(),
		},
	}
}

// hookAction runs op on each target and prints one line for each.
func (a *app) hookAction(def pick, op func(hook.Target, context.Context) (hook.Status, error)) cli.ActionFunc {
	return func(ctx context.Context, cmd *cli.Command) error {
		dry := cmd.Bool("dry-run")
		if cmd.Name != "status" {
			if err := a.writer(cmd); err != nil {
				return err
			}
		}
		ts, err := a.targets(cmd, a.editor(cmd, dry), def, dry)
		if err != nil {
			return err
		}
		var rows []hookRow
		failed := false
		for _, t := range ts {
			st, err := op(t, ctx)
			r := hookRow{Status: st}
			if err != nil {
				r.Error, failed = err.Error(), true
			}
			rows = append(rows, r)
		}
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

func (a *app) sessionCommand() *cli.Command {
	return &cli.Command{
		Name:      "session",
		Usage:     "The session hook of a harness. It reads the payload on stdin and never fails",
		ArgsUsage: "claude",
		Hidden:    true,
		Action: func(ctx context.Context, cmd *cli.Command) error {
			var errs []error
			in, err := hook.ReadSessionInput(a.opts.Stdin)
			errs = append(errs, err)
			wd, err := a.opts.Getwd()
			wd = cmp.Or(in.Cwd, wd)
			errs = append(errs, err)
			b, err := a.openAt(ctx, cmd, wd, false)
			errs = append(errs, err)
			errs = append(errs, hook.Session(ctx, b, a.opts.Stdout, hook.SessionOptions{
				EnvFile: a.opts.Getenv("CLAUDE_ENV_FILE"), Bin: toolbed.NewHome(cmd.String("home")).Bin(), Name: a.opts.Name,
			}))
			if err := errors.Join(errs...); err != nil {
				fmt.Fprintf(a.opts.Stderr, "%s: hook session: %s\n", a.opts.Name, strings.ReplaceAll(err.Error(), "\n", "; "))
			}
			return nil
		},
	}
}

// targets gives the targets of --shell and --harness. With neither, def
// picks them, and on Windows the user PATH also.
func (a *app) targets(cmd *cli.Command, ed *shell.Editor, def pick, dry bool) ([]hook.Target, error) {
	var shells []shell.Shell
	for _, s := range splitList(cmd.StringSlice("shell")) {
		sh, err := shell.Parse(s)
		if err != nil {
			return nil, usageError{err}
		}
		shells = append(shells, sh)
	}
	names := splitList(cmd.StringSlice("harness"))
	for _, h := range names {
		if !slices.Contains(harnesses(), h) {
			return nil, usageError{fmt.Errorf("unknown harness %q; want %s", h, strings.Join(harnesses(), ", "))}
		}
	}
	var out []hook.Target
	if len(shells) == 0 && len(names) == 0 {
		switch def {
		case pickAll:
			shells, names = shell.All(), harnesses()
		case pickShell:
			sh, ok := a.defaultShell()
			if !ok {
				return nil, usageError{errors.New("$SHELL names no known shell; use --shell bash, zsh, fish or pwsh")}
			}
			shells = []shell.Shell{sh}
		}
		if t := a.userPathTarget(cmd, dry); t != nil {
			out = append(out, t)
		}
	}
	for _, sh := range shells {
		out = append(out, a.shellTargets(cmd, sh, ed)...)
	}
	for _, h := range names {
		t, _ := a.harnessTarget(cmd, h, ed)
		out = append(out, t)
	}
	return out, nil
}

func (a *app) shellTarget(cmd *cli.Command, sh shell.Shell, ed *shell.Editor) *hook.ShellFile {
	return hook.NewShellFile(sh, sh.RCFile(a.userHome(), a.opts.Getenv), a.self(cmd), ed)
}

// harnessTarget gives the target of a harness and its config folder.
func (a *app) harnessTarget(cmd *cli.Command, name string, ed *shell.Editor) (hook.Target, string) {
	if name == "codex" {
		dir := cmp.Or(a.opts.Getenv("CODEX_HOME"), filepath.Join(a.userHome(), ".codex"))
		bin := toolbed.NewHome(cmd.String("home")).Bin()
		return hook.NewCodex(dir, appendPath(a.opts.Getenv("PATH"), bin), ed, a.tested(name)), dir
	}
	dir := cmp.Or(a.opts.Getenv("CLAUDE_CONFIG_DIR"), filepath.Join(a.userHome(), ".claude"))
	return hook.NewClaude(dir, a.self(cmd), ed, a.tested(name)), dir
}

// tested gives whether the hook of a harness passed a live test.
func (a *app) tested(harness string) bool {
	if v, ok := a.opts.harnessTested[harness]; ok {
		return v
	}
	switch harness {
	case "claude":
		return hook.ClaudeTested
	case "codex":
		return hook.CodexTested
	}
	return false
}

// editor gives the editor of the shell files and the harness configs.
func (a *app) editor(cmd *cli.Command, dry bool) *shell.Editor {
	ed := shell.NewEditor(toolbed.NewHome(cmd.String("home")).Backups(), a.userHome(), nil)
	if dry {
		return ed.DryRun()
	}
	return ed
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

func (a *app) printHooks(p printer, op string, rows []hookRow, dry bool) error {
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
func (a *app) hookText(op string, r hookRow, dry bool) (string, string) {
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
		return "✓", fmt.Sprintf("%s: %sremoved the agent-toolbed %s only", file, strings.TrimSuffix(would, "be "), entry)
	case op == "remove":
		return "·", fmt.Sprintf("%s: no agent-toolbed %s", file, entry)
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

func stateMark(s hook.State) string {
	switch s {
	case hook.StateInstalled:
		return "✓"
	case hook.StateMissing, hook.StateUntested:
		return "·"
	}
	return "✗"
}

func untestedText(s hook.State) string {
	if s == hook.StateUntested {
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

// hookChecks are the doctor checks of the shell files and the harnesses.
func (a *app) hookChecks(cmd *cli.Command) []toolbed.Check {
	ed := a.editor(cmd, false)
	checks := []toolbed.Check{{Area: "shell", Run: func(ctx context.Context) ([]toolbed.Finding, error) {
		return a.shellFindings(ctx, cmd, ed)
	}}}
	checks = append(checks, a.policyChecks()...)
	if t := a.userPathTarget(cmd, false); t != nil {
		checks = append(checks, toolbed.Check{Area: "path", Run: func(ctx context.Context) ([]toolbed.Finding, error) {
			return a.userPathFindings(ctx, t)
		}})
	}
	for _, h := range harnesses() {
		t, dir := a.harnessTarget(cmd, h, ed)
		checks = append(checks, toolbed.Check{Area: h, Run: func(ctx context.Context) ([]toolbed.Finding, error) {
			if _, err := os.Stat(dir); err != nil {
				return nil, nil //nolint:nilerr // a harness that is not on this machine has nothing to check
			}
			return a.harnessFindings(ctx, h, t)
		}})
	}
	return checks
}

// shellFindings checks each shell file that has a block, and the file of
// $SHELL.
func (a *app) shellFindings(ctx context.Context, cmd *cli.Command, ed *shell.Editor) ([]toolbed.Finding, error) {
	mine, _ := a.defaultShell()
	var out []toolbed.Finding
	for _, sh := range shell.All() {
		for _, t := range a.shellTargets(cmd, sh, ed) {
			f, err := a.shellFinding(ctx, sh, mine, t)
			if err != nil {
				return nil, err
			}
			out = append(out, f...)
		}
	}
	return out, nil
}

// shellFinding checks one shell file.
func (a *app) shellFinding(ctx context.Context, sh, mine shell.Shell, t hook.Target) ([]toolbed.Finding, error) {
	st, err := t.Status(ctx)
	if err != nil {
		return nil, err
	}
	f := toolbed.Finding{Subject: a.tilde(st.File), Level: toolbed.LevelProblem}
	add := func(ctx context.Context) error { _, err := t.Add(ctx); return err }
	var out []toolbed.Finding
	switch st.State {
	case hook.StateMissing:
		if sh != mine {
			return nil, nil
		}
		f.Level, f.Text, f.Fix = toolbed.LevelNote, "no agent-toolbed block: the tools folder is not on the PATH of your shell", a.opts.Name+" hook add"
	case hook.StateInstalled:
		f.Level, f.Text = toolbed.LevelOK, "one block"
		out = a.profileFindings(sh)
	case hook.StateBroken:
		f.Text, f.Fix = "a block has no end marker", "fix the file by hand"
	case hook.StateDuplicate:
		f.Text, f.Fix = st.Note, a.opts.Name+" hook add --shell "+string(sh)
		f = f.WithFix(add)
	default:
		f.Text, f.Fix = "the block runs another program", a.opts.Name+" hook add --shell "+string(sh)
		f = f.WithFix(add)
	}
	return append(out, f), nil
}

// userPathFindings checks that the tools folder is the last entry of the
// user PATH.
func (a *app) userPathFindings(ctx context.Context, t hook.Target) ([]toolbed.Finding, error) {
	st, err := t.Status(ctx)
	if err != nil {
		return nil, err
	}
	f := toolbed.Finding{Subject: st.File, Level: toolbed.LevelOK, Text: "the tools folder is the last entry"}
	if st.State != hook.StateInstalled {
		f.Level, f.Text, f.Fix = toolbed.LevelProblem, "the tools folder is not the last entry of the user PATH", a.opts.Name+" hook add"
		f = f.WithFix(func(ctx context.Context) error {
			if _, err := t.Remove(ctx); err != nil {
				return err
			}
			_, err := t.Add(ctx)
			return err
		})
	}
	return []toolbed.Finding{f}, nil
}

// profileFindings gives a note when a login bash reads ~/.bash_profile,
// and that file does not read ~/.bashrc.
func (a *app) profileFindings(sh shell.Shell) []toolbed.Finding {
	if sh != shell.Bash {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(a.userHome(), ".bash_profile"))
	if err != nil || strings.Contains(string(data), ".bashrc") {
		return nil
	}
	return []toolbed.Finding{{Subject: "~/.bash_profile", Level: toolbed.LevelNote,
		Text: "it does not read ~/.bashrc, so a login shell does not get the block", Fix: "add to ~/.bash_profile: . ~/.bashrc"}}
}

// harnessFindings checks the hook of one harness.
func (a *app) harnessFindings(ctx context.Context, name string, t hook.Target) ([]toolbed.Finding, error) {
	st, err := t.Status(ctx)
	if err != nil {
		return nil, err
	}
	f := toolbed.Finding{Level: toolbed.LevelProblem, Fix: a.opts.Name + " hook add --harness " + name}
	add := func(ctx context.Context) error { _, err := t.Add(ctx); return err }
	switch {
	case st.State == hook.StateInstalled:
		f.Level, f.Text, f.Fix = toolbed.LevelOK, "hook present", ""
	case st.State == hook.StateUntested:
		f.Level, f.Text, f.Fix = toolbed.LevelNote, "hook present; not tested in a live session yet", ""
	case st.State == hook.StateMissing && !a.tested(name):
		f.Level, f.Text, f.Fix = toolbed.LevelNote, "no hook; the hook is not tested yet", a.opts.Name+" exec -- "+name
	case st.State == hook.StateMissing:
		f.Text = "no hook"
		f = f.WithFix(add)
	default:
		f.Text = string(st.State) + noteText(st.Note)
		f = f.WithFix(add)
	}
	return []toolbed.Finding{f}, nil
}
