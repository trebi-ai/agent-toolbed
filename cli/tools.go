package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/urfave/cli/v3"

	toolbed "github.com/trebi-ai/agent-toolbed"
	"github.com/trebi-ai/agent-toolbed/manager"
)

// changeView is the JSON of add and remove.
type changeView struct {
	toolbed.Change
	DryRun bool   `json:"dry_run"`
	Diff   string `json:"diff,omitempty"`
}

// answerError is an ErrNeedsAnswer with its own text.
type answerError struct{ msg string }

func (e answerError) Error() string        { return e.msg }
func (e answerError) Is(target error) bool { return target == ErrNeedsAnswer }

func (a *app) addCommand() *cli.Command {
	return &cli.Command{
		Name:      "add",
		Usage:     "Add a tool. Lock the copy of this machine when there is one",
		ArgsUsage: "<tool>",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "from", Usage: "the source, when no source is found (for example cargo:rbw)"},
			&cli.StringFlag{Name: "state", Usage: "the folder that holds the state of the tool"},
			&cli.StringFlag{Name: "skills", Usage: "the skills source: setup, own, github:<owner>/<repo>[/<path>][@<ref>], or local:<path>"},
			&cli.BoolFlag{Name: "no-skills", Usage: "do not probe the command for the skill standard"},
			&cli.BoolFlag{Name: "project-file", Usage: "add it to " + toolbed.RepoFileName + " of this repository"},
			&cli.StringFlag{Name: "name", Usage: "the name of the set, to keep both copies"},
			&cli.BoolFlag{Name: "dry-run", Usage: "show the change and write nothing"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := args(cmd, 1, "one tool"); err != nil {
				return err
			}
			if err := a.writer(cmd); err != nil {
				return err
			}
			name := cmd.Args().First()
			o := toolbed.AddOptions{ProjectFile: cmd.Bool("project-file")}
			if s := cmd.String("from"); s != "" {
				src, err := toolbed.ParseSource(s)
				if err != nil {
					return usageError{err}
				}
				o.From = src
			}
			if s := cmd.String("state"); s != "" {
				o.State = &toolbed.StateSpec{Path: s}
			}
			if cmd.IsSet("skills") {
				if cmd.Bool("no-skills") {
					return usageError{errors.New("add: use --skills or --no-skills, not both")}
				}
				spec, err := addSkillSpec(name, cmd.String("skills"))
				if err != nil {
					return usageError{err}
				}
				o.Skills = spec
			}
			o.NoSkills = cmd.Bool("no-skills")
			b, err := a.open(ctx, cmd, cmd.Bool("dry-run"))
			if err != nil {
				return err
			}
			if isSetArg(name) {
				return a.addSet(ctx, cmd, b, name)
			}
			ch, err := b.Add(ctx, name, o)
			if err != nil {
				if errors.Is(err, toolbed.ErrNeedsAnswer) {
					return answerError{fmt.Sprintf("two copies of %s; run with --yes to use the first on PATH", name)}
				}
				return err
			}
			return a.printChange(cmd, b, "added", "to", name, ch)
		},
	}
}

func (a *app) removeCommand() *cli.Command {
	return &cli.Command{
		Name:      "remove",
		Usage:     "Remove a tool from the config. Never uninstall a copy",
		ArgsUsage: "<tool>",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "project-file", Usage: "remove it from " + toolbed.RepoFileName + " of this repository"},
			&cli.BoolFlag{Name: "skills", Usage: "remove only the skills part and keep the commands"},
			&cli.BoolFlag{Name: "mcp", Usage: "remove only the mcp part and keep the commands"},
			&cli.BoolFlag{Name: "dry-run", Usage: "show the change and write nothing"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := args(cmd, 1, "one tool"); err != nil {
				return err
			}
			if err := a.writer(cmd); err != nil {
				return err
			}
			b, err := a.open(ctx, cmd, cmd.Bool("dry-run"))
			if err != nil {
				return err
			}
			name := cmd.Args().First()
			if set, ok := strings.CutPrefix(name, "set:"); ok {
				ch, err := b.RemoveSet(ctx, set, toolbed.RemoveSetOptions{DryRun: cmd.Bool("dry-run")})
				if err != nil {
					return err
				}
				return a.printChange(cmd, b, "removed", "from", name, ch)
			}
			ch, err := b.Remove(ctx, name, toolbed.RemoveOptions{ProjectFile: cmd.Bool("project-file"), Skills: cmd.Bool("skills"), MCP: cmd.Bool("mcp")})
			if err != nil {
				return err
			}
			return a.printChange(cmd, b, "removed", "from", name, ch)
		},
	}
}

func (a *app) lsCommand() *cli.Command {
	return &cli.Command{
		Name:      "ls",
		Usage:     "List the tools: version, installed by, source and state",
		ArgsUsage: "[tool...]",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "needs", Usage: "list only the tools of this needs file"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			b, err := a.open(ctx, cmd, false, cmd.String("needs"))
			if err != nil {
				return err
			}
			rows, err := b.List(ctx, toolbed.ListOptions{Needs: cmd.String("needs"), Tools: cmd.Args().Slice()})
			if err != nil {
				return err
			}
			skills, err := b.SkillList(ctx, toolbed.SkillListOptions{Project: true})
			if err != nil {
				return err
			}
			counts := map[string]int{}
			for _, s := range skills {
				counts[s.Tool]++
			}
			p := a.out(cmd)
			if p.json {
				return p.JSON(rows)
			}
			return a.printRows(p, b, rows, counts)
		},
	}
}

func (a *app) whichCommand() *cli.Command {
	return &cli.Command{
		Name:      "which",
		Usage:     "Tell where a command comes from and why, or where a skill or MCP server is (which skill|mcp <name>)",
		ArgsUsage: "<command>",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if argv := cmd.Args().Slice(); len(argv) == 2 && argv[0] == "skill" {
				return a.whichSkill(ctx, cmd, argv[1])
			}
			if argv := cmd.Args().Slice(); len(argv) == 2 && argv[0] == "mcp" {
				return a.whichMCP(ctx, cmd, argv[1])
			}
			if err := args(cmd, 1, "one command"); err != nil {
				return err
			}
			b, err := a.open(ctx, cmd, false)
			if err != nil {
				return err
			}
			w, err := b.Which(ctx, cmd.Args().First())
			if err != nil {
				return err
			}
			p := a.out(cmd)
			if p.json {
				return p.JSON(w)
			}
			return a.printWhich(p, b, w)
		},
	}
}

// isSetArg is true for a set file name or an https address.
func isSetArg(arg string) bool {
	return strings.HasSuffix(arg, ".toolbed.tgz") || strings.HasSuffix(arg, ".toolbed.yaml") ||
		strings.HasPrefix(arg, "https://")
}

func (a *app) addSet(ctx context.Context, cmd *cli.Command, b *toolbed.Bed, arg string) error { //nolint:gocyclo // one branch per output form
	dry := cmd.Bool("dry-run")
	src := arg
	local := !strings.Contains(arg, "://")
	if local {
		p := arg
		if rest, ok := strings.CutPrefix(p, "~/"); ok {
			p = filepath.Join(a.userHome(), filepath.FromSlash(rest))
		}
		if !filepath.IsAbs(p) {
			rp, err := a.resolvePath(p)
			if err != nil {
				return err
			}
			p = rp
		}
		src = p
	}
	rc, origin, err := b.FetchSet(ctx, src)
	if err != nil {
		return err
	}
	defer rc.Close() //nolint:errcheck // read only
	name := cmd.String("name")
	if name == "" && local && strings.HasSuffix(arg, ".toolbed.yaml") {
		name = b.ExportName(arg)
	}
	o := toolbed.AddSetOptions{Name: name, Origin: origin, DryRun: dry}
	rep, err := b.AddSet(ctx, rc, o)
	if err != nil {
		if errors.Is(err, toolbed.ErrNeedsAnswer) {
			return answerError{"run with --yes to allow the set"}
		}
		return err
	}
	p := a.out(cmd)
	if p.json {
		if dry {
			return p.JSON(rep.Plan)
		}
		return p.JSON(rep)
	}
	if err := a.printSetPlan(p, rep.Plan); err != nil {
		return err
	}
	if dry {
		return p.Line("dry run: nothing written")
	}
	if rep.Change.File == "" {
		return nil
	}
	if err := p.Line("✓ unpacked to %s/", a.tilde(b.Home().SetDir(rep.Plan.Name))); err != nil {
		return err
	}
	if err := p.Line("✓ %s: include: [set:%s]", filepath.Base(rep.Change.File), rep.Plan.Name); err != nil {
		return err
	}
	if rep.Sync == nil {
		return nil
	}
	if err := p.Line("✓ sync: %s", setSyncSummary(*rep.Sync)); err != nil {
		return err
	}
	if err := a.printSync(p, b, *rep.Sync, false); err != nil {
		return err
	}
	return syncExit(*rep.Sync, false)
}

func setSyncSummary(rep toolbed.SyncReport) string {
	installed := 0
	for _, r := range rep.Results {
		if r.Err != nil {
			continue
		}
		switch r.Step.Action {
		case toolbed.ActionInstall, toolbed.ActionSystem, toolbed.ActionNeedsRoot:
			installed++
		}
	}
	skills := 0
	for _, s := range rep.Skills {
		if s.Action != toolbed.SkillFailed && s.Action != toolbed.SkillSkipped && s.Err == nil {
			skills++
		}
	}
	var parts []string
	if installed > 0 {
		parts = append(parts, fmt.Sprintf("%d installed", installed))
	}
	if skills > 0 {
		parts = append(parts, fmt.Sprintf("%d skills placed", skills))
	}
	if len(parts) == 0 {
		return fmt.Sprintf("%d tools", len(rep.Results))
	}
	return strings.Join(parts, " · ")
}

func (a *app) printSetPlan(p printer, plan toolbed.SetPlan) error {
	lines := []string{fmt.Sprintf("set %s · from %s · sha256 %s", plan.Name, plan.Origin, setDigestText(plan.SHA256))}
	var have []string
	for _, t := range plan.Tools {
		if t.Have {
			have = append(have, t.Name)
		}
	}
	if len(have) > 0 {
		lines = append(lines, "tools   "+strings.Join(have, ", ")+": you have them")
	}
	for _, t := range plan.Tools {
		if !t.Have {
			lines = append(lines, "tools   "+t.Name+setToolText(t))
		}
	}
	for _, s := range plan.Skills {
		lines = append(lines, "skills  "+setSkillText(s))
	}
	if len(plan.MCP) > 0 {
		lines = append(lines, "mcp     "+strings.Join(plan.MCP, ", "))
	}
	if len(plan.Logins) > 0 {
		lines = append(lines, "logins  "+strings.Join(plan.Logins, ", "))
	}
	for _, l := range lines {
		if err := p.Line("%s", l); err != nil {
			return err
		}
	}
	return nil
}

func setDigestText(sum string) string {
	if i := strings.Index(sum, ":"); i >= 0 {
		sum = sum[i+1:]
	}
	if len(sum) > 12 {
		sum = sum[:12] + "…"
	}
	return sum
}

func setToolText(t toolbed.SetTool) string {
	head := ""
	if t.Version != "" {
		head = " " + t.Version
	}
	switch t.Action {
	case toolbed.ActionInstall:
		return head + ": " + t.Source.Backend() + ", installs"
	case toolbed.ActionSystem, toolbed.ActionNeedsRoot:
		return head + ": system, installs"
	case toolbed.ActionNoSource:
		return ": no source"
	case toolbed.ActionNone, "":
		return head
	}
	return head + ": " + string(t.Action)
}

func setSkillText(s toolbed.ExportedSkill) string {
	text := s.Name
	switch s.Travel {
	case toolbed.TravelCopy:
		if s.Copy != nil {
			return text + fmt.Sprintf(": in the set, %d files", s.Copy.Files)
		}
		return text + ": in the set"
	case toolbed.TravelGit:
		return text + ": from git"
	case toolbed.TravelCommand:
		return text + ": from the binary"
	case toolbed.TravelLeft:
		return text + ": " + s.Note
	}
	return text + ": " + string(s.Travel)
}

func (a *app) printChange(cmd *cli.Command, b *toolbed.Bed, verb, prep, name string, ch toolbed.Change) error { //nolint:gocyclo // one branch per change part
	p := a.out(cmd)
	file := filepath.Base(ch.File)
	dry := cmd.Bool("dry-run")
	if p.json {
		v := changeView{Change: ch, DryRun: dry}
		if dry {
			v.Diff = unifiedDiff(file, ch.Before, ch.After)
		}
		return p.JSON(v)
	}
	var lock []string
	for _, l := range ch.Lock {
		lock = append(lock, lockText(b, l))
	}
	if dry {
		if err := p.Line("%s", strings.TrimSuffix(unifiedDiff(file, ch.Before, ch.After), "\n")); err != nil {
			return err
		}
		for _, l := range lock {
			if err := p.Line("lock: %s", l); err != nil {
				return err
			}
		}
		return p.Line("dry run: nothing written")
	}
	line := fmt.Sprintf("%s %s %s %s", verb, name, prep, file)
	if !ch.Changed {
		line = fmt.Sprintf("%s is already in %s", name, file)
	}
	if len(lock) > 0 {
		line += "; lock: " + strings.Join(lock, ", ")
	}
	if err := p.Line("%s", line); err != nil {
		return err
	}
	for _, n := range ch.Notes {
		if err := p.Line("  %s", n); err != nil {
			return err
		}
	}
	if ch.Sync == nil {
		if len(ch.Skills) > 0 {
			return printSkillReport(p, ch.Skills, nil)
		}
		return nil
	}
	if err := a.printSync(p, b, *ch.Sync, false); err != nil {
		return err
	}
	return syncExit(*ch.Sync, false)
}

func (a *app) printRows(p printer, b *toolbed.Bed, rows []toolbed.Row, skills map[string]int) error {
	if len(rows) == 0 {
		return p.Line("no tools yet: %s add <tool>", a.opts.Name)
	}
	header := []string{"TOOL", "VERSION", "INSTALLED BY", "SOURCE", "STATE", "SKILLS", "MCP", "LOGIN"}
	mismatch := slices.ContainsFunc(rows, func(r toolbed.Row) bool { return r.Mismatch != nil })
	if mismatch {
		header = append(header, "NOTE")
	}
	t := p.Table(header...)
	here, noSource, pins := 0, []string{}, []string{}
	for _, r := range rows {
		present := r.Status == toolbed.StatusPresent || r.Mismatch != nil
		if present {
			here++
		}
		src := string(r.Source)
		if src == "" {
			src = "?"
			noSource = append(noSource, fmt.Sprintf("%s has no source for other machines: %s add %s --from <source>", r.Name, a.opts.Name, r.Name))
		}
		cells := []string{r.Name, r.Version, installedBy(b, r, present), src, stateText(r.State), strconv.Itoa(skills[r.Name]), string(r.MCP), loginCell(r.Login)}
		if mismatch {
			cells = append(cells, mismatchText(r))
		}
		if r.Status == toolbed.StatusMismatch {
			pins = append(pins, fmt.Sprintf("%s: run %s pin %s to follow this machine, or pin %s --keep", r.Name, a.opts.Name, r.Name, r.Name))
		}
		t.Row(cells...)
	}
	if err := t.Flush(); err != nil {
		return err
	}
	count := fmt.Sprintf("%d tools · %d on this machine", len(rows), here)
	if here == len(rows) {
		count = fmt.Sprintf("%d tools · all on this machine", len(rows))
	}
	for _, l := range slices.Concat([]string{"\n" + count}, noSource, pins) {
		if err := p.Line("%s", l); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) printWhich(p printer, b *toolbed.Bed, w toolbed.Which) error {
	var lines []string
	if w.Path == "" {
		lines = append(lines, fmt.Sprintf("%s: not on PATH", w.Command))
	} else {
		which := "the one copy"
		if len(w.Copies) > 1 {
			which = fmt.Sprintf("first of %d copies", len(w.Copies))
		}
		lines = append(lines, strings.Join(strings.Fields(fmt.Sprintf("%s → %s %s (%s, %s)",
			w.Command, w.Path, w.Version, copyText(b, w.Copies[0]), which)), " "))
		for _, c := range w.Copies[1:] {
			lines = append(lines, fmt.Sprintf("  also %s %s (%s)", c.Path, c.Version, copyText(b, c)))
		}
	}
	if w.Link != "" {
		lines = append(lines, "  linked from "+w.Link)
	}
	switch {
	case w.Declared:
		src := "no source"
		if w.Source != "" {
			src = "source " + string(w.Source)
		}
		label := b.Set().Label(w.Layer)
		lines = append(lines, fmt.Sprintf("  declared as %s in %s (%s) · %s", w.Tool, label, w.Layer, src))
		if w.Status == toolbed.StatusMissing {
			lines = append(lines, fmt.Sprintf("  not on this machine: run %s sync", a.opts.Name))
		}
	default:
		tool := w.Command
		if w.Manager != "" && w.Package != "" {
			tool = w.Package
		}
		lines = append(lines, "  not declared: it runs in your shell, not in a strict run",
			fmt.Sprintf("  to add it: %s add %s", a.opts.Name, tool))
	}
	for _, l := range lines {
		if err := p.Line("%s", l); err != nil {
			return err
		}
	}
	return nil
}

func copyText(b *toolbed.Bed, c manager.Package) string {
	if c.Manager == "" {
		return "no manager"
	}
	return b.ManagerLabel(c.Manager) + " " + c.Name
}

func lockText(b *toolbed.Bed, l toolbed.LockChange) string {
	by := ""
	if l.Manager != "" {
		by = " (" + b.ManagerLabel(l.Manager) + ")"
	}
	switch {
	case l.To == "":
		return l.Tool + " removed"
	case l.From == "":
		return l.Tool + " " + l.To + by
	}
	return fmt.Sprintf("%s %s → %s%s", l.Tool, l.From, l.To, by)
}

// installedBy is the INSTALLED BY cell of ls.
func installedBy(b *toolbed.Bed, r toolbed.Row, present bool) string {
	switch {
	case present && r.InstalledBy == "":
		return "no manager"
	case present:
		return b.ManagerLabel(r.InstalledBy)
	case r.Status == toolbed.StatusNotDeclared:
		return "not declared"
	}
	return "not on this machine"
}

// mismatchText is the note of ls for a mismatch.
func mismatchText(r toolbed.Row) string {
	switch {
	case r.Mismatch == nil:
		return ""
	case r.Mismatch.Kept:
		return "two copies: " + r.Mismatch.Locked + " for strict runs"
	}
	return "! lock says " + r.Mismatch.Locked
}

// loginCell is the LOGIN cell of ls.
func loginCell(r *toolbed.LoginResult) string {
	if r == nil {
		return ""
	}
	switch r.State {
	case toolbed.LoginOK:
		switch r.Kind {
		case toolbed.LoginOAuth:
			if t, err := time.Parse(time.RFC3339, r.Detail); err == nil {
				if d := time.Until(t); d > 0 {
					return "✓ renews in " + shortDuration(d)
				}
			}
			return "✓ logged in"
		case toolbed.LoginEnv:
			return "✓ env token"
		default:
			if r.Detail != "" {
				return "✓ " + r.Detail
			}
			return "✓ logged in"
		}
	case toolbed.LoginEnded:
		return "✗ ended"
	case toolbed.LoginNeeded:
		return "✗ needed"
	case toolbed.LoginFailed:
		return "✗ failed"
	case toolbed.LoginSkipped:
		return "-"
	}
	return ""
}

// shortDuration writes 52 m, 3 h, or 2 d.
func shortDuration(d time.Duration) string {
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%d d", int(d/(24*time.Hour)))
	case d >= time.Hour:
		return fmt.Sprintf("%d h", int(d/time.Hour))
	default:
		return fmt.Sprintf("%d m", int(d/time.Minute))
	}
}

func stateText(s *toolbed.StateSpec) string {
	if s == nil {
		return ""
	}
	if len(s.Skip) == 0 {
		return s.Path
	}
	return fmt.Sprintf("%s (skip %s)", s.Path, strings.Join(s.Skip, ", "))
}

// addSkillSpec reads the --skills value of add.
func addSkillSpec(name, value string) (*toolbed.SkillSpec, error) {
	if value == "" {
		return nil, errors.New("add: --skills needs a source")
	}
	if value == "setup" {
		return &toolbed.SkillSpec{Command: []string{name, "skills", "--setup", "{dir}"}}, nil
	}
	src, err := toolbed.ParseSkillSource(value)
	if err != nil {
		return nil, err
	}
	return &toolbed.SkillSpec{From: src}, nil
}
