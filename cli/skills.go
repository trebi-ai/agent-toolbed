package cli

import (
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

func (a *app) skillsLsCommand() *cli.Command {
	return &cli.Command{
		Name:      "ls",
		Usage:     "List each skill, its source, its harnesses and its status",
		ArgsUsage: "[--harness ID] [--project]",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "harness", Usage: "show the skills of one harness"},
			&cli.BoolFlag{Name: "project", Usage: "add the skills of the repository of the work folder"},
			&cli.BoolFlag{Name: "all", Usage: "also show the skill entries that toolbed does not manage"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := args(cmd, 0, "no arguments"); err != nil {
				return err
			}
			var id harness.ID
			if s := cmd.String("harness"); s != "" {
				var err error
				id, err = harness.ParseID(s)
				if err != nil {
					return usageError{err}
				}
			}
			b, err := a.open(ctx, cmd, false)
			if err != nil {
				return err
			}
			rows, err := b.SkillList(ctx, toolbed.SkillListOptions{Harness: id, Project: cmd.Bool("project")})
			if err != nil {
				return err
			}
			if cmd.Bool("all") {
				rows, err = a.allSkillRows(ctx, b, rows, cmd.Bool("project"))
				if err != nil {
					return err
				}
			}
			p := a.out(cmd)
			if p.json {
				return p.JSON(rows)
			}
			return a.printSkillRows(ctx, b, p, rows)
		},
	}
}

func (a *app) skillsScanCommand() *cli.Command {
	return &cli.Command{
		Name:      "scan",
		Usage:     "Group the skills that the harness folders hold; change nothing",
		ArgsUsage: "[--project]",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "project", Usage: "add the skills of the repository of the work folder"},
			&cli.BoolFlag{Name: "record", Usage: "record the entry kinds in the machine state"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := args(cmd, 0, "no arguments"); err != nil {
				return err
			}
			if cmd.Bool("record") {
				if err := a.writer(cmd); err != nil {
					return err
				}
			}
			b, err := a.open(ctx, cmd, false)
			if err != nil {
				return err
			}
			scan, err := b.ScanSkills(ctx, toolbed.ScanOptions{Project: cmd.Bool("project"), Record: cmd.Bool("record")})
			if err != nil {
				return err
			}
			p := a.out(cmd)
			if p.json {
				return p.JSON(scan)
			}
			return a.printSkillScan(p, scan)
		},
	}
}

func (a *app) skillsUndoList(ctx context.Context, cmd *cli.Command) error {
	b, err := a.open(ctx, cmd, false)
	if err != nil {
		return err
	}
	backups, err := b.SkillBackups(ctx)
	if err != nil {
		return err
	}
	p := a.out(cmd)
	if p.json {
		if err := p.JSON(backups); err != nil {
			return err
		}
	} else {
		for _, bk := range backups {
			if err := p.Line("%s  %s", bk.Stamp, bk.At.Format(time.RFC3339)); err != nil {
				return err
			}
		}
	}
	return usageError{errors.New("name a stamp")}
}

func (a *app) skillsUndoCommand() *cli.Command { //nolint:gocyclo // one branch per flag and result
	return &cli.Command{
		Name:      "undo",
		Usage:     "Put back the skill folders before an import",
		ArgsUsage: "<stamp>",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "dry-run", Usage: "show what would change and write nothing"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.Args().Len() > 1 {
				return usageError{errors.New("undo: want at most one stamp")}
			}
			if cmd.Args().Len() == 0 {
				return a.skillsUndoList(ctx, cmd)
			}
			if err := a.writer(cmd); err != nil {
				return err
			}
			dry := cmd.Bool("dry-run")
			b, err := a.open(ctx, cmd, dry)
			if err != nil {
				return err
			}
			rep, err := b.UndoSkills(ctx, cmd.Args().First(), toolbed.UndoOptions{DryRun: dry})
			if err != nil {
				return err
			}
			p := a.out(cmd)
			if p.json {
				return p.JSON(rep)
			}
			if err := p.Line("✓ %d links removed · %d folders put back from the backup",
				len(rep.Removed), len(rep.Restored)); err != nil {
				return err
			}
			for _, s := range rep.Skipped {
				if err := p.Line("skipped %s", s); err != nil {
					return err
				}
			}
			if rep.Config {
				if err := p.Line("restored config"); err != nil {
					return err
				}
			}
			if dry {
				return p.Line("dry run: nothing written")
			}
			return nil
		},
	}
}

// printSkillScan writes one line for each group kind, then the hint.
func (a *app) printSkillScan(p printer, scan toolbed.SkillScan) error {
	importable := false
	for _, kind := range toolbed.SkillGroupKinds() {
		n := scan.Counts[kind]
		if n == 0 {
			continue
		}
		if kind != toolbed.GroupVendor && kind != toolbed.GroupManaged {
			importable = true
		}
		names := firstGroupNames(scan.Groups, kind, 4)
		if err := p.Line("%-11s %3d  %s", kind, n, strings.Join(names, ", ")); err != nil {
			return err
		}
	}
	if importable {
		return p.Line("Run: %s import --from harnesses", a.opts.Name)
	}
	return nil
}

// firstGroupNames gives up to n names of groups of kind, else a count.
func firstGroupNames(groups []toolbed.SkillGroup, kind toolbed.SkillGroupKind, n int) []string {
	var names []string
	for _, g := range groups {
		if g.Kind == kind && len(names) < n {
			names = append(names, g.Name)
		}
	}
	var count int
	for _, g := range groups {
		if g.Kind == kind {
			count++
		}
	}
	if count > len(names) {
		names = append(names, fmt.Sprintf("and %d more", count-len(names)))
	}
	return names
}

// allSkillRows adds the scan groups that toolbed does not manage.
func (a *app) allSkillRows(ctx context.Context, b *toolbed.Bed, rows []toolbed.SkillRow, project bool) ([]toolbed.SkillRow, error) {
	scan, err := b.ScanSkills(ctx, toolbed.ScanOptions{Project: project})
	if err != nil {
		return nil, err
	}
	declared := map[string]bool{}
	for _, r := range rows {
		declared[r.Name] = true
	}
	for _, g := range scan.Groups {
		if g.Kind == toolbed.GroupManaged || declared[g.Name] {
			continue
		}
		row := toolbed.SkillRow{
			Name:      g.Name,
			Source:    "",
			Harnesses: slices.Clone(g.Harnesses),
			Placed:    map[harness.ID]bool{},
			Status:    toolbed.SkillStatus(g.Kind),
		}
		if len(g.Entries) > 0 {
			row.Path = g.Entries[0].Real
		}
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(x, y toolbed.SkillRow) int {
		if c := strings.Compare(x.Name, y.Name); c != 0 {
			return c
		}
		return strings.Compare(x.Tool, y.Tool)
	})
	return rows, nil
}

func (a *app) printSkillRows(ctx context.Context, b *toolbed.Bed, p printer, rows []toolbed.SkillRow) error {
	t := p.Table("skill", "tool", "source", "harnesses", "status")
	for _, r := range rows {
		var placed []string
		for _, id := range harness.IDs() {
			if r.Placed[id] {
				placed = append(placed, string(id))
			}
		}
		status := string(r.Status)
		if r.Status == toolbed.SkillYours {
			hs, err := a.skillYourHarnesses(ctx, b, r.Name)
			if err != nil {
				return err
			}
			if len(hs) > 0 {
				status = "yours in " + strings.Join(hs, " ")
			}
		}
		t.Row(r.Name, r.Tool, r.Source, strings.Join(placed, " "), status)
	}
	return t.Flush()
}

func (a *app) skillYourHarnesses(ctx context.Context, b *toolbed.Bed, name string) ([]string, error) {
	w, err := b.WhichSkill(ctx, name)
	if err != nil {
		if errors.Is(err, toolbed.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	var out []string
	for _, id := range harness.IDs() {
		for _, s := range w.Seen[id] {
			if s.Yours {
				out = append(out, string(id))
				break
			}
		}
	}
	return out, nil
}

func (a *app) diffCommand() *cli.Command {
	return &cli.Command{
		Name:      "diff",
		Usage:     "Show the text change of each skill of a tool since the lock",
		ArgsUsage: "<tool> --skill",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "skill", Usage: "compare the skills of the tool with a fresh copy"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := args(cmd, 1, "one tool"); err != nil {
				return err
			}
			if !cmd.Bool("skill") {
				return usageError{errors.New("diff: use --skill to compare the skills of a tool")}
			}
			b, err := a.open(ctx, cmd, false)
			if err != nil {
				return err
			}
			diffs, err := b.SkillDiff(ctx, cmd.Args().First())
			if err != nil {
				return err
			}
			p := a.out(cmd)
			if p.json {
				return p.JSON(diffs)
			}
			return a.printSkillDiff(p, diffs)
		},
	}
}

func (a *app) printSkillDiff(p printer, diffs []toolbed.SkillDiff) error {
	changed := false
	for _, d := range diffs {
		locked := d.Locked
		if locked == "" {
			locked = "none"
		}
		line := fmt.Sprintf("skill %s: %s (lock) → %s (%s now)", d.Skill, locked, d.Fresh, d.Tool)
		if d.NoLocal {
			line += " · no local copy"
		}
		if err := p.Line("%s", line); err != nil {
			return err
		}
		for _, f := range d.Files {
			changed = true
			name := filepath.ToSlash(d.Skill + "/" + f.Path)
			if f.Binary {
				if err := p.Line("Binary files %s differ", name); err != nil {
					return err
				}
				continue
			}
			switch f.Change {
			case toolbed.FileMode:
				if err := p.Line("mode %s changed", name); err != nil {
					return err
				}
			default:
				diff := unifiedDiff(name, f.Before, f.After)
				if err := p.Line("%s", strings.TrimSuffix(diff, "\n")); err != nil {
					return err
				}
			}
		}
	}
	if changed && len(diffs) > 0 {
		return p.Line("Run: %s pin %s", a.opts.Name, diffs[0].Tool)
	}
	if !changed {
		return p.Line("no skill changed")
	}
	return nil
}

func (a *app) trustCommand() *cli.Command {
	return &cli.Command{
		Name:      "trust",
		Usage:     "Trust the skills and the tool sources of the repository of the work folder, or of dir",
		ArgsUsage: "[dir]",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "revoke", Usage: "revoke the trust of the repository"},
			&cli.BoolFlag{Name: "dry-run", Usage: "show the trust state and write nothing"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.Args().Len() > 1 {
				return usageError{errors.New("trust: want at most one folder")}
			}
			if err := a.writer(cmd); err != nil {
				return err
			}
			dry := cmd.Bool("dry-run")
			b, err := a.open(ctx, cmd, dry)
			if err != nil {
				return err
			}
			res, err := b.TrustRepo(ctx, cmd.Args().First(), toolbed.TrustOptions{
				Revoke: cmd.Bool("revoke"), DryRun: dry})
			if err != nil {
				return err
			}
			p := a.out(cmd)
			if p.json {
				return p.JSON(res)
			}
			if res.Revoked {
				if err := p.Line("revoked trust for %s", res.Root); err != nil {
					return err
				}
			}
			for _, s := range res.Skills {
				if err := p.Line("%s  %s  %s", s.Skill, s.Source, trustState(s.Trusted)); err != nil {
					return err
				}
			}
			for _, t := range res.Tools {
				if err := p.Line("tool %s  %s  %s", t.Tool, t.Source, trustState(t.Trusted)); err != nil {
					return err
				}
			}
			if dry {
				return p.Line("dry run: nothing written")
			}
			return nil
		},
	}
}

func trustState(trusted bool) string {
	if trusted {
		return "trusted"
	}
	return "not trusted"
}

func (a *app) whichSkill(ctx context.Context, cmd *cli.Command, name string) error {
	b, err := a.open(ctx, cmd, false)
	if err != nil {
		return err
	}
	w, err := b.WhichSkill(ctx, name)
	if err != nil {
		return err
	}
	p := a.out(cmd)
	if p.json {
		return p.JSON(w)
	}
	return a.printWhichSkill(p, w)
}

func (a *app) printWhichSkill(p printer, w toolbed.WhichSkill) error {
	var lines []string
	if w.Tool != "" {
		lines = append(lines, fmt.Sprintf("%s: skill of %s in %s (%s) · %s · %s",
			w.Name, w.Tool, w.Source, w.Layer, w.Path, w.Status))
	} else {
		lines = append(lines, fmt.Sprintf("%s: not declared", w.Name))
	}
	for _, id := range harness.IDs() {
		for _, s := range w.Seen[id] {
			from := "yours"
			if !s.Yours {
				from = "toolbed"
			}
			lines = append(lines, fmt.Sprintf("  %s %s (%s)", id, s.Path, from))
		}
	}
	for _, l := range lines {
		if err := p.Line("%s", l); err != nil {
			return err
		}
	}
	return nil
}

func printSkillReport(p printer, results []toolbed.SkillResult, notes []harness.SkillNote) error {
	if len(results) == 0 && len(notes) == 0 {
		return nil
	}
	folders := map[string]bool{}
	for _, r := range results {
		var seen []string
		for _, l := range r.Links {
			dir := filepath.Dir(l.Link)
			folders[dir] = true
			if !slices.Contains(seen, dir) {
				seen = append(seen, dir)
			}
		}
		if len(seen) > 0 {
			if err := p.Line("skill %s → %s", r.Skill, strings.Join(seen, ", ")); err != nil {
				return err
			}
		}
	}
	for _, n := range notes {
		if err := p.Line("! %s", n.Text); err != nil {
			return err
		}
	}
	return p.Line("skills: %d skills in %d folders", len(results), len(folders))
}
