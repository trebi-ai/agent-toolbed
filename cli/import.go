package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/huh"
	"github.com/urfave/cli/v3"

	toolbed "github.com/trebi-ai/agent-toolbed"
	"github.com/trebi-ai/agent-toolbed/sessionlog"
)

// picker is the interactive list of an import.
type picker struct {
	in  io.Reader
	out io.Writer
}

// errCanceled means that the user left the picker.
var errCanceled = errors.New("canceled: nothing written")

var sinceDays = regexp.MustCompile(`^([0-9]+)([dw])$`)

func (a *app) importCommand() *cli.Command {
	return &cli.Command{
		Name:  "import",
		Usage: "Find the tools that agent sessions ran and add the ones that repeat. Never install",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "from", Usage: "the managers to read, for example brew,go,cargo (default: each manager of this machine)"},
			&cli.StringFlag{Name: "used-since", Aliases: []string{"since"}, Value: "30d", Usage: "the time window: 30d, 2w, 36h, or a date such as 2026-11-01"},
			&cli.StringFlag{Name: "used-by", Usage: "the session logs to read, for example claude,codex,shell (default: all except shell)"},
			&cli.IntFlag{Name: "min-sessions", Value: 3, Usage: "the fewest sessions for a tool, and for a project of a tool"},
			&cli.BoolFlag{Name: "project-file", Usage: "write the project tools to " + toolbed.RepoFileName + " of each repository"},
			&cli.StringFlag{Name: "select", Usage: "the tools to import: package or command names, for example gh,jq"},
			&cli.StringSliceFlag{Name: "log-root", Usage: "one more log folder or history file: LABEL=KIND:PATH (KIND is claude, codex, bash, zsh or fish)"},
			&cli.BoolFlag{Name: "dry-run", Usage: "show the change and write nothing"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := args(cmd, 0, "no arguments"); err != nil {
				return err
			}
			spec, err := a.importSpec(cmd, time.Now())
			if err != nil {
				return usageError{err}
			}
			b, err := a.open(ctx, cmd, cmd.Bool("dry-run"))
			if err != nil {
				return err
			}
			im := toolbed.NewImporter(toolbed.ImporterDeps{Owners: b, Sources: b, Adder: b, Declared: b,
				Projects: toolbed.NewProjectResolver(a.userHome(), a.tempDirs()), UserHome: a.userHome()})
			plan, err := im.Plan(ctx, spec)
			if errors.Is(err, toolbed.ErrUnknownLabel) || errors.Is(err, toolbed.ErrUnknownManager) {
				return usageError{err}
			}
			if err != nil {
				return err
			}
			plan.Next = a.importNext(cmd, plan.Defaults().Names)
			return a.runImport(ctx, cmd, im, plan)
		},
	}
}

// runImport prints the plan, or picks the names and applies them.
func (a *app) runImport(ctx context.Context, cmd *cli.Command, im *toolbed.Importer, plan *toolbed.ImportPlan) error {
	p := a.out(cmd)
	yes := cmd.Bool("yes")
	if p.json && !yes {
		return p.JSON(plan)
	}
	var sel toolbed.Selection
	switch {
	case cmd.String("select") != "":
		var err error
		if sel, err = plan.Select(splitList([]string{cmd.String("select")})); err != nil {
			return usageError{err}
		}
		if !yes {
			ok, err := a.ask(cmd, fmt.Sprintf("Import %s?", strings.Join(sel.Names, ", ")))
			if err != nil {
				return answerError{fmt.Sprintf("no terminal: run again with --select %s --yes", cmd.String("select"))}
			}
			if !ok {
				return errCanceled
			}
		}
	case yes:
		sel = plan.Defaults()
	default:
		if _, tty := a.terminal(); !tty {
			if err := a.printPlan(p, plan); err != nil {
				return err
			}
			return answerError{"no terminal: run again with --select <names> --yes"}
		}
		var err error
		if sel, err = a.pick(cmd, plan); err != nil {
			return err
		}
	}
	if err := a.writer(cmd); err != nil {
		return err
	}
	res, err := im.Apply(ctx, plan, sel, cmd.Bool("dry-run"))
	if err != nil {
		return err
	}
	if p.json {
		return p.JSON(res)
	}
	return a.printImport(p, res)
}

// pick runs the picker, then asks once for the base tools.
func (a *app) pick(cmd *cli.Command, plan *toolbed.ImportPlan) (toolbed.Selection, error) {
	fmt.Fprintln(a.opts.Stderr, scanLine(plan))
	sel, err := picker{in: a.opts.Stdin, out: a.opts.Stderr}.Choose(plan)
	if err != nil {
		return sel, err
	}
	var base []string
	for _, c := range plan.Candidates {
		if c.Group == toolbed.GroupBase {
			base = append(base, c.Name)
		}
	}
	if len(base) == 0 {
		return sel, nil
	}
	ok, err := a.ask(cmd, fmt.Sprintf("Add the base tools %s?", strings.Join(base, ", ")))
	if err != nil || !ok {
		return sel, err
	}
	sel.Names = append(sel.Names, base...)
	return sel, nil
}

// importSpec reads the flags.
func (a *app) importSpec(cmd *cli.Command, now time.Time) (toolbed.ImportSpec, error) {
	since, err := parseSince(cmd.String("used-since"), now)
	if err != nil {
		return toolbed.ImportSpec{}, err
	}
	if cmd.Int("min-sessions") < 1 {
		return toolbed.ImportSpec{}, fmt.Errorf("--min-sessions: want 1 or more")
	}
	roots := sessionlog.DefaultRoots(a.userHome(), sessionlog.Env{ClaudeConfigDir: a.opts.Getenv("CLAUDE_CONFIG_DIR"),
		CodexHome: a.opts.Getenv("CODEX_HOME"), HistFile: a.opts.Getenv("HISTFILE")})
	for _, s := range cmd.StringSlice("log-root") {
		r, err := parseLogRoot(s)
		if err != nil {
			return toolbed.ImportSpec{}, err
		}
		roots = append(roots, r)
	}
	return toolbed.ImportSpec{Since: since, UsedBy: splitList([]string{cmd.String("used-by")}), From: splitList([]string{cmd.String("from")}),
		MinSessions: cmd.Int("min-sessions"), ProjectFile: cmd.Bool("project-file"), Roots: roots}, nil
}

// importNext is the command that imports names with the same scan flags.
func (a *app) importNext(cmd *cli.Command, names []string) string {
	if len(names) == 0 {
		return ""
	}
	parts := []string{a.opts.Name, "import"}
	for _, f := range []string{"from", "used-since", "used-by"} {
		if cmd.IsSet(f) {
			parts = append(parts, "--"+f, cmd.String(f))
		}
	}
	if cmd.IsSet("min-sessions") {
		parts = append(parts, "--min-sessions", strconv.Itoa(cmd.Int("min-sessions")))
	}
	for _, r := range cmd.StringSlice("log-root") {
		parts = append(parts, "--log-root", r)
	}
	if cmd.Bool("project-file") {
		parts = append(parts, "--project-file")
	}
	return strings.Join(append(parts, "--select", strings.Join(names, ","), "--yes"), " ")
}

// tempDirs are the folders whose work has no project.
func (a *app) tempDirs() []string {
	dirs := []string{a.opts.Getenv("TMPDIR"), a.opts.Getenv("TEMP"), "/tmp", "/private/tmp"}
	if runtime.GOOS == "darwin" {
		dirs = append(dirs, "/var/folders", "/private/var/folders")
	}
	return dirs
}

// printPlan writes the plan as text: the scan line, one table for each
// group, and the next command.
func (a *app) printPlan(p printer, plan *toolbed.ImportPlan) error {
	if err := p.Line("%s", scanLine(plan)); err != nil {
		return err
	}
	heads := map[toolbed.Group]string{
		toolbed.GroupYours:   fmt.Sprintf("yours: %d or more projects → tools:", plan.MinProjects),
		toolbed.GroupProject: "project: 1 or 2 projects → tools:, or the repository file with --project-file",
		toolbed.GroupBase:    "base: most machines have them; not added by default",
		toolbed.GroupAdHoc:   fmt.Sprintf("ad-hoc: under %d sessions, or no project with %d; not added by default", plan.MinSessions, plan.MinSessions),
	}
	for _, g := range []toolbed.Group{toolbed.GroupYours, toolbed.GroupProject, toolbed.GroupBase, toolbed.GroupAdHoc} {
		var t *table
		for _, c := range plan.Candidates {
			if c.Group != g {
				continue
			}
			if t == nil {
				if err := p.Line("\n%s", heads[g]); err != nil {
					return err
				}
				t = p.Table()
			}
			t.Row(candidateCells(c)...)
		}
		if t != nil {
			if err := t.Flush(); err != nil {
				return err
			}
		}
	}
	for _, g := range []toolbed.Group{toolbed.GroupDeclared, toolbed.GroupNoise} {
		if names := groupNames(plan, g); len(names) > 0 {
			if err := p.Line("\n%s: %s", g, strings.Join(names, ", ")); err != nil {
				return err
			}
		}
	}
	if plan.Next == "" {
		return p.Line("\nnothing to add by default")
	}
	return p.Line("\nnext: %s", plan.Next)
}

func (a *app) printImport(p printer, res *toolbed.ImportResult) error {
	var lines []string
	if len(res.Tools) > 0 {
		lines = append(lines, "added to toolbed.yaml: "+strings.Join(res.Tools, ", "))
	}
	for _, f := range res.ProjectFiles {
		lines = append(lines, fmt.Sprintf("added to %s: %s", a.tilde(f.Path), strings.Join(f.Added, ", ")))
	}
	if len(res.Locked) > 0 {
		lines = append(lines, "locked: "+strings.Join(res.Locked, ", "))
	}
	for _, s := range res.Skipped {
		lines = append(lines, fmt.Sprintf("skipped %s: %s", s.Name, s.Reason))
	}
	if len(lines) == 0 {
		lines = append(lines, "nothing to import")
	}
	if len(res.ProjectFiles) > 0 && !res.DryRun {
		lines = append(lines, "commit the repository files with git, so that they travel with a clone")
	}
	if res.DryRun {
		lines = append(lines, "dry run: nothing written")
	}
	for _, l := range lines {
		if err := p.Line("%s", l); err != nil {
			return err
		}
	}
	return nil
}

// Choose shows a multi-select list. Yours and project are selected. Ad-hoc
// is in the list and not selected. Base, declared and noise are not in it.
func (pk picker) Choose(plan *toolbed.ImportPlan) (toolbed.Selection, error) {
	var opts []huh.Option[string]
	for _, g := range []toolbed.Group{toolbed.GroupYours, toolbed.GroupProject, toolbed.GroupAdHoc} {
		for _, c := range plan.Candidates {
			if c.Group == g {
				label := fmt.Sprintf("%-8s %s", g, strings.Join(slices.DeleteFunc(candidateCells(c), func(s string) bool { return s == "" }), "  "))
				opts = append(opts, huh.NewOption(label, c.Name).Selected(c.Selected))
			}
		}
	}
	for _, g := range []toolbed.Group{toolbed.GroupDeclared, toolbed.GroupNoise} {
		if names := groupNames(plan, g); len(names) > 0 {
			fmt.Fprintf(pk.out, "%s: %s\n", g, strings.Join(names, ", "))
		}
	}
	sel := toolbed.Selection{Names: []string{}}
	if len(opts) == 0 {
		return sel, nil
	}
	ms := huh.NewMultiSelect[string]().Title("Space to select, Enter to import").Options(opts...).Value(&sel.Names)
	err := huh.NewForm(huh.NewGroup(ms)).WithInput(pk.in).WithOutput(pk.out).Run()
	if errors.Is(err, huh.ErrUserAborted) {
		return sel, errCanceled
	}
	return sel, err
}

// parseSince gives the start of a time window: Nd, Nw, a Go duration such
// as 36h, or a date such as 2026-11-01 (midnight, local time).
func parseSince(s string, now time.Time) (time.Time, error) {
	if m := sinceDays.FindStringSubmatch(s); m != nil {
		n, err := strconv.Atoi(m[1])
		if err == nil {
			if m[2] == "w" {
				n *= 7
			}
			return now.AddDate(0, 0, -n), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return now.Add(-d), nil
	}
	if t, err := time.ParseInLocation(time.DateOnly, s, now.Location()); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("--used-since %q: want 30d, 2w, 36h, or a date such as 2026-11-01", s)
}

// parseLogRoot reads LABEL=KIND:PATH.
func parseLogRoot(s string) (sessionlog.Root, error) {
	label, rest, ok := strings.Cut(s, "=")
	kind, path, ok2 := strings.Cut(rest, ":")
	k := sessionlog.Kind(kind)
	if !ok || !ok2 || label == "" || path == "" ||
		!slices.Contains([]sessionlog.Kind{sessionlog.KindClaude, sessionlog.KindCodex, sessionlog.KindBash, sessionlog.KindZsh, sessionlog.KindFish}, k) {
		return sessionlog.Root{}, fmt.Errorf("--log-root %q: want LABEL=KIND:PATH, KIND claude, codex, bash, zsh or fish", s)
	}
	return sessionlog.Root{Label: label, Kind: k, Path: path}, nil
}

// scanLine is the first line of a plan.
func scanLine(plan *toolbed.ImportPlan) string {
	s := plan.Scan
	line := fmt.Sprintf("%d sessions (%s) · %d files · %d packages · grouped by repository root",
		s.Sessions, strings.Join(s.UsedBy, ", "), s.Files, len(plan.Candidates))
	if len(s.NoTime) > 0 {
		line += fmt.Sprintf("\n%d history files have no time: --used-since does not apply to them", len(s.NoTime))
	}
	return line
}

// candidateCells are the cells of one candidate: name, version, sessions,
// projects, source and warnings.
func candidateCells(c toolbed.Candidate) []string {
	var projects []string
	for _, p := range c.Projects {
		projects = append(projects, fmt.Sprintf("%s %d", p.Name, p.Sessions))
	}
	if len(projects) > 3 {
		projects = append(projects[:3], fmt.Sprintf("+%d", len(projects)-3))
	}
	proj := strings.Join(projects, ", ")
	if c.OutsideSessions > 0 {
		proj = strings.TrimPrefix(proj+fmt.Sprintf(", %d outside", c.OutsideSessions), ", ")
	}
	src := c.Source
	if src == "" {
		src = "no source"
	}
	var warns []string
	for _, w := range c.Warnings {
		warns = append(warns, string(w.Code))
	}
	return []string{c.Name, c.Version, plural(c.Sessions, "session"), proj, src, strings.Join(warns, ",")}
}

func groupNames(plan *toolbed.ImportPlan, g toolbed.Group) []string {
	var names []string
	for _, c := range plan.Candidates {
		if c.Group == g {
			names = append(names, c.Name)
		}
	}
	return names
}

// plural gives "1 session" or "2 sessions".
func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}
