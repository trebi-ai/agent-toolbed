package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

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
			&cli.BoolFlag{Name: "project-file", Usage: "add it to " + toolbed.RepoFileName + " of this repository"},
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
			b, err := a.open(ctx, cmd, cmd.Bool("dry-run"))
			if err != nil {
				return err
			}
			if o.Copy, err = a.pickCopy(ctx, cmd, b, name); err != nil {
				return err
			}
			ch, err := b.Add(ctx, name, o)
			if err != nil {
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
			ch, err := b.Remove(ctx, name, toolbed.RemoveOptions{ProjectFile: cmd.Bool("project-file")})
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
			p := a.out(cmd)
			if p.json {
				return p.JSON(rows)
			}
			return a.printRows(p, b, rows)
		},
	}
}

func (a *app) whichCommand() *cli.Command {
	return &cli.Command{
		Name:      "which",
		Usage:     "Tell where a command comes from and why",
		ArgsUsage: "<command>",
		Action: func(ctx context.Context, cmd *cli.Command) error {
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

// pickCopy asks which copy to lock when two managers or two versions give
// the tool. Empty is the first copy on PATH.
func (a *app) pickCopy(ctx context.Context, cmd *cli.Command, b *toolbed.Bed, name string) (string, error) {
	w, err := b.Which(ctx, name)
	if err != nil || !twoCopies(w.Copies) {
		return "", err
	}
	q := fmt.Sprintf("two copies of %s: %s and %s. Lock the first on PATH?",
		name, copyText(b, w.Copies[0]), copyText(b, w.Copies[1]))
	ok, err := a.ask(cmd, q)
	if err != nil {
		return "", answerError{fmt.Sprintf("two copies of %s; run with --yes to use the first on PATH", name)}
	}
	if !ok {
		return "", fmt.Errorf("two copies of %s: nothing changed; put the copy that you want first on PATH", name)
	}
	return w.Copies[0].Path, nil
}

func (a *app) printChange(cmd *cli.Command, b *toolbed.Bed, verb, prep, name string, ch toolbed.Change) error {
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
		return nil
	}
	if err := a.printSync(p, b, *ch.Sync, false); err != nil {
		return err
	}
	return syncExit(*ch.Sync, false)
}

func (a *app) printRows(p printer, b *toolbed.Bed, rows []toolbed.Row) error {
	if len(rows) == 0 {
		return p.Line("no tools yet: %s add <tool>", a.opts.Name)
	}
	header := []string{"TOOL", "VERSION", "INSTALLED BY", "SOURCE", "STATE"}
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
		cells := []string{r.Name, r.Version, installedBy(b, r, present), src, stateText(r.State)}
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

// twoCopies is true when the copies come from two managers or have two
// versions.
func twoCopies(cs []manager.Package) bool {
	for _, c := range cs[min(1, len(cs)):] {
		if c.Manager != cs[0].Manager || c.Version != cs[0].Version {
			return true
		}
	}
	return false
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

func stateText(s *toolbed.StateSpec) string {
	if s == nil {
		return ""
	}
	if len(s.Skip) == 0 {
		return s.Path
	}
	return fmt.Sprintf("%s (skip %s)", s.Path, strings.Join(s.Skip, ", "))
}
